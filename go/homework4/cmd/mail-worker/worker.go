package main

// 本文件是发信 worker 的核心：拉消息 → 解析 delivery_id → 条件领取
// → 渲染模板 → SMTP 发送 → 写回状态。失败按「可重试/终态」分流；
// 停机导致的中断不写失败状态，留给 stale 回收。
//
// 一条消息的完整流程：
//
//	1. Poll 拿到 Kafka 消息，解析出 delivery_id
//	2. Claim：条件 UPDATE 抢占投递行，attempts+1；抢不到说明重复/退避未到/已耗尽
//	3. Render：按 event_type 渲染主题与正文
//	4. Send：带 deadline 调 SMTP
//	5. 成功 MarkSent；失败按 1m/5m/15m 重试，耗尽或永久错误进 DLQ
//
// 写库一律用 persistCtx（Background + 超时），不用 runCtx：
// SIGTERM 后 runCtx 已取消，继续处理手上的邮件仍然要能落状态。

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"blog/internal/workerobs"
	"blog/models"
	"blog/pkg/kafka"
	"blog/pkg/mailer"
	"blog/pkg/token"
	"blog/repository"
)

// mailMessage 是 relay 发出的消息体，只带投递 id。
// 收件邮箱、事件类型、重试次数都以数据库为准，消息里不重复。
type mailMessage struct {
	DeliveryID uint `json:"delivery_id"`
}

// worker 是单个 consumer 的处理循环。一个进程起 N 个 worker，
// 同组消费，Kafka 自动把分区分给它们。
type worker struct {
	repo repository.NotificationRepository
	// 邮箱验证 token 签发
	verifier repository.VerificationRepository
	mailer   mailer.Mailer
	consumer kafka.Consumer
	log      *slog.Logger
	workerID string
	// 验证链接前缀，来自配置 mail_verify_base_url
	verifyBaseURL string

	sendTimeout    time.Duration   // 单封邮件发送超时
	persistTimeout time.Duration   // 写状态独立超时
	retryBackoff   []time.Duration // [1m, 5m, 15m]
	shutdownCtx    context.Context // 停机宽限期，send 用这个 ctx

	// obs 可为空（单测直接构造 worker 时）；非空时记录标准 worker 指标。
	obs *workerobs.Metrics
}

func (w *worker) recordOutcome(outcome string) {
	if w.obs != nil {
		w.obs.RecordOutcome(outcome)
	}
}

func (w *worker) recordLoopError(stage string) {
	if w.obs != nil {
		w.obs.RecordLoopError(stage)
	}
}

func (w *worker) startAttempt() func() {
	if w.obs == nil {
		return func() {}
	}
	start := time.Now()
	w.obs.InflightInc()
	return func() {
		w.obs.InflightDec()
		w.obs.ObserveProcessing(time.Since(start).Seconds())
	}
}

var (
	mailLogEmailPattern  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	mailLogTokenPattern  = regexp.MustCompile(`(?i)\b(token|password|passwd|pwd)=([^\s&"']+)`)
	mailLogBearerPattern = regexp.MustCompile(`(?i)(\bauthorization\s*:\s*bearer\s+|\bbearer\s+)[A-Za-z0-9._~+/\-]+=*`)
)

// sanitizeLogReason 只处理日志文本：邮箱按首字符+***+域名脱敏，
// token/password 值与 Bearer 凭据替换为 ***，避免 SMTP 错误文本泄漏敏感数据。
func sanitizeLogReason(s string) string {
	s = mailLogEmailPattern.ReplaceAllStringFunc(s, func(email string) string {
		at := strings.IndexByte(email, '@')
		if at <= 0 {
			return "***"
		}
		return email[:1] + "***" + email[at:]
	})
	s = mailLogTokenPattern.ReplaceAllString(s, `${1}=***`)
	s = mailLogBearerPattern.ReplaceAllString(s, `${1}***`)
	return s
}

// run 是消费循环：拉一批 → 逐条处理并提交 → 继续。
func (w *worker) run(runCtx context.Context) {
	w.log.Info("发送通知 worker 启动", "worker_id", w.workerID)

	for {
		records, err := w.consumer.Poll(runCtx)
		if err != nil {
			if runCtx.Err() != nil {
				return
			}
			// 出错 → continue → 又立刻 Poll → 又立刻出错，一秒能空转几千圈。
			// 所以睡 1 秒再试。
			w.recordLoopError(workerobs.StagePoll)
			w.log.Error("拉取消息失败",
				"event", "poll_failed",
				"stage", workerobs.StagePoll,
				"worker_id", w.workerID,
				"err", err,
			)
			sleepCtx(runCtx, time.Second)
			continue
		}

		if len(records) == 0 {
			// 真实 consumer 的 Poll 会阻塞；fake 不会，睡一下避免空转。
			sleepCtx(runCtx, 100*time.Millisecond)
			continue
		}

		for _, rec := range records {
			if err := w.handle(runCtx, rec); err != nil {
				if runCtx.Err() != nil {
					return
				}
				// 不提交：这条消息下次还会投递。本批剩余记录留给下一轮。
				w.log.Error("处理消息失败，稍后重投",
					"event", "message_failed",
					"worker_id", w.workerID,
					"err", err,
				)
				sleepCtx(runCtx, time.Second)
				break
			}
			// 单条提交：处理完一条推进一条 offset，崩溃只会重放未完成的部分。
			if err := w.consumer.Commit(runCtx, []kafka.Record{rec}); err != nil {
				if runCtx.Err() != nil {
					return
				}
				w.recordLoopError(workerobs.StageCommit)
				w.log.Error("提交 offset 失败",
					"event", "commit_failed",
					"stage", workerobs.StageCommit,
					"worker_id", w.workerID,
					"err", err,
				)
				sleepCtx(runCtx, time.Second)
				break
			}
		}
	}
}

// sleepCtx 是可被取消的等待，停机能立刻退出。
func sleepCtx(ctx context.Context, d time.Duration) {
	// 开一个一次性定时器，到点往 timer.C 发一个值。
	timer := time.NewTimer(d)
	defer timer.Stop()

	// 两个 channel 都不可读时就挂在这里；
	// ctx 取消或定时器到点，谁先来走谁。
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// handle 处理一条消息。返回 nil 表示「可以提交 offset」：
// 包括重复消息、退避未到、毒消息（解析失败）这些「处理了但无需做事」的情况。
func (w *worker) handle(ctx context.Context, rec kafka.Record) error {
	done := w.startAttempt()
	defer done()

	var msg mailMessage
	// 把 JSON 字节变成 Go 结构体。
	if err := json.Unmarshal(rec.Value, &msg); err != nil {
		// 消息体不是我们写的格式：重试也没用，记日志后跳过。
		w.recordOutcome(workerobs.OutcomeSkipped)
		w.recordLoopError(workerobs.StageParse)
		w.log.Error("通知消息解析失败，跳过",
			"event", "message_parse_failed",
			"outcome", workerobs.OutcomeSkipped,
			"stage", workerobs.StageParse,
			"worker_id", w.workerID,
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
			"err", err,
		)
		return nil
	}
	if msg.DeliveryID == 0 {
		w.recordOutcome(workerobs.OutcomeSkipped)
		w.recordLoopError(workerobs.StageParse)
		w.log.Error("通知消息缺少 delivery_id，跳过",
			"event", "message_invalid",
			"outcome", workerobs.OutcomeSkipped,
			"stage", workerobs.StageParse,
			"worker_id", w.workerID,
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
		)
		return nil
	}

	delivery, err := w.repo.Claim(ctx, msg.DeliveryID, w.workerID)
	if err != nil {
		w.recordLoopError(workerobs.StageClaim)
		w.log.Error("领取通知投递失败",
			"event", "claim_failed",
			"stage", workerobs.StageClaim,
			"worker_id", w.workerID,
			"delivery_id", msg.DeliveryID,
			"err", err,
		)
		return err
	}
	if delivery == nil {
		// 重复消息、退避未到或次数耗尽：不用处理，直接提交。
		w.recordOutcome(workerobs.OutcomeDuplicate)
		w.log.Info("通知投递无需处理，跳过",
			"event", "mail_claim_skipped",
			"outcome", workerobs.OutcomeDuplicate,
			"worker_id", w.workerID,
			"delivery_id", msg.DeliveryID,
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
		)
		return nil
	}
	return w.process(ctx, delivery)
}

// process 处理一条已领到的投递。
//
// 核心流程（正常路径只有 4 步）：
//
//	解析 template_data → Render 成邮件 → Send → MarkSent
//
// 失败时再按下面的判断分流：
//   - 模板数据坏 / 渲染失败：永久错误，直接 Fail 进 DLQ
//   - 发送失败：按 mailer.IsRetryable 分类，可重试则退避，次数耗尽进 DLQ
//   - 停机中断：不调 Fail、不消耗 attempts，返回错误交给 stale 回收
//   - 写库：用 persistCtx，不用可能已被取消的 runCtx
func (w *worker) process(ctx context.Context, delivery *models.NotificationDelivery) error {
	log := w.log.With(
		"worker_id", w.workerID,
		"delivery_id", delivery.ID,
		"event_type", delivery.EventType,
		"attempt", delivery.Attempts,
	)

	// 1. template_data 是 jsonb 字节，解成模板用的键值。
	var data mailer.TemplateData
	if err := json.Unmarshal(delivery.TemplateData, &data); err != nil {
		// 这些数据是我们自己写进去的，坏了说明代码有 bug，重试没用。
		w.recordLoopError(workerobs.StageParse)
		return w.fail(delivery, fmt.Sprintf("解析模板数据: %v", err), false)
	}

	// 1.5 注册验证邮件：每次发送（包括每次重试）都签发新 token。
	// 明文只进这封邮件的链接，哈希交给仓库存库并作废旧 token；
	// Message-ID 随 token 变化，避免重试邮件被收件端当作重复丢弃。
	messageID := mailer.MessageIDFor(delivery.ID)
	if delivery.EventType == models.NotificationEventRegisterVerify {
		plain, hash, err := token.New()
		if err != nil {
			return w.fail(delivery, fmt.Sprintf("生成邮箱验证 token: %v", err), true)
		}
		expiresAt := time.Now().Add(24 * time.Hour)
		if err := w.verifier.CreateToken(delivery.UserID, hash, expiresAt); err != nil {
			w.recordLoopError(workerobs.StageDB)
			return w.fail(delivery, fmt.Sprintf("保存邮箱验证 token: %v", err), true)
		}
		data["verify_url"] = w.verifyBaseURL + "/api/v1/auth/verify-email?token=" + plain
		messageID = mailer.MessageIDForVerify(delivery.ID, hash)
		// 注意：plain 只放进 data，绝不进日志
	}

	// 2. 按事件类型渲染主题与正文。
	msg, err := mailer.Render(
		delivery.EventType,
		data,
		delivery.RecipientEmail,
		messageID,
	)
	if err != nil {
		// 未知事件类型、缺少字段、非法状态值都是永久错误。
		w.recordLoopError(workerobs.StageProcess)
		return w.fail(delivery, fmt.Sprintf("渲染邮件: %v", err), false)
	}

	// 3. 发送。用 shutdownCtx 而不是 runCtx：
	// SIGTERM 后不再拉新消息，但手上的邮件允许在宽限期内发完。
	sendBase := w.shutdownCtx
	if sendBase == nil {
		sendBase = ctx
	}
	sendTimeout := w.sendTimeout
	if sendTimeout <= 0 {
		sendTimeout = 10 * time.Second
	}
	sendCtx, cancelSend := context.WithTimeout(sendBase, sendTimeout)
	err = w.mailer.Send(sendCtx, msg)
	cancelSend()

	// 4. 成功：标记 sent。
	if err == nil {
		pctx, pcancel := w.persistCtx()
		defer pcancel()
		if err := w.repo.MarkSent(pctx, delivery.ID, w.workerID); err != nil {
			// 邮件已经发出去了，但状态没写回：不提交 offset。
			// 行仍是 processing，由 stale 回收；可能重复发一封，但不会丢。
			w.recordLoopError(workerobs.StageMark)
			log.Error("写回已发送状态失败",
				"event", "mail_sent_persist_failed",
				"stage", workerobs.StageMark,
				"err", err,
			)
			return err
		}
		w.recordOutcome(workerobs.OutcomeSuccess)
		log.Info("通知邮件已发送",
			"event", "mail_sent",
			"outcome", workerobs.OutcomeSuccess,
		)
		return nil
	}

	// 5. 失败：先看是不是停机导致的取消。
	// 这种情况不算一次发送尝试，不调 Fail，行留给 stale 回收。
	if w.shutdownCtx != nil && w.shutdownCtx.Err() != nil {
		log.Warn("停机中断邮件发送，留给 stale 回收", "event", "mail_interrupted")
		return w.shutdownCtx.Err()
	}

	// 6. 正常失败：可重试错误走 1m/5m/15m 退避；永久错误或次数耗尽进 DLQ。
	w.recordLoopError(workerobs.StageSend)
	retryable := mailer.IsRetryable(err)
	return w.fail(delivery, err.Error(), retryable)
}

// fail 把失败交给 repository 分流：回队列重试，或标 failed + 写 DLQ。
// canRetry 同时要求「错误本身可重试」和「还有剩余次数」。
func (w *worker) fail(delivery *models.NotificationDelivery, reason string, retryable bool) error {
	ctx, cancel := w.persistCtx()
	defer cancel()

	canRetry := retryable && delivery.Attempts < delivery.MaxAttempts
	backoff := w.backoffFor(delivery.Attempts)

	retried, err := w.repo.Fail(ctx, delivery.ID, w.workerID,
		truncateReason(reason), canRetry, backoff)
	if err != nil {
		w.recordLoopError(workerobs.StageMark)
		w.log.Error("记录通知投递失败状态失败",
			"event", "mail_fail_persist_failed",
			"stage", workerobs.StageMark,
			"worker_id", w.workerID,
			"delivery_id", delivery.ID,
			"attempt", delivery.Attempts,
			"err", err,
		)
		return err
	}

	safeReason := sanitizeLogReason(truncateReason(reason))
	if retried {
		w.recordOutcome(workerobs.OutcomeRetry)
		w.log.Warn("通知邮件发送失败，已安排重试",
			"event", "mail_failed",
			"outcome", workerobs.OutcomeRetry,
			"worker_id", w.workerID,
			"delivery_id", delivery.ID,
			"event_type", delivery.EventType,
			"attempt", delivery.Attempts,
			"backoff", backoff,
			"reason", safeReason,
		)
		return nil
	}

	outcome := workerobs.OutcomeFailed
	if retryable {
		outcome = workerobs.OutcomeDLQ
	}
	w.recordOutcome(outcome)
	w.log.Error("通知邮件发送失败，已进入死信",
		"event", "mail_failed",
		"outcome", outcome,
		"worker_id", w.workerID,
		"delivery_id", delivery.ID,
		"event_type", delivery.EventType,
		"attempt", delivery.Attempts,
		"reason", safeReason,
	)
	return nil
}

// persistCtx 为一次状态写回创建独立超时。
// 必须在写库前才创建：WithTimeout 从创建时刻开始计时。
func (w *worker) persistCtx() (context.Context, context.CancelFunc) {
	timeout := w.persistTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return context.WithTimeout(context.Background(), timeout)
}

// backoffFor 按已尝试次数选退避时长。
// Claim 已经把 attempts 加过 1：第 1 次失败用 1m，第 2 次 5m，第 3 次 15m。
func (w *worker) backoffFor(attempts int) time.Duration {
	if len(w.retryBackoff) == 0 {
		return time.Minute
	}
	i := attempts - 1
	if i < 0 {
		i = 0
	}
	if i >= len(w.retryBackoff) {
		i = len(w.retryBackoff) - 1
	}
	return w.retryBackoff[i]
}

// truncateReason 限制 last_error 长度，避免超长错误撑爆日志和表字段。
// 按 rune 截断，防止把中文切成半个字符（Postgres text 不接受非法 UTF-8）。
func truncateReason(s string) string {
	const max = 500
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
