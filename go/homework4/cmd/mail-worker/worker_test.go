package main

// 本文件验收 cmd/mail-worker 的核心行为（tasks 6.2 / 6.3 / 6.6）：
// 拉消息 → 领取 → 渲染 → 发送 → 成功/重试/DLQ 分流，以及停机与写库失败。
// 仓库、Kafka、SMTP 全部用 fake，测试不需要数据库或真实 broker。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/kafka"
	"blog/pkg/kafka/kafkatest"
	"blog/pkg/mailer"
	"blog/pkg/mailer/mailertest"
	"blog/repository"
)

// ---------------------------------------------------------------------------
// fakes
// ---------------------------------------------------------------------------

type failCall struct {
	deliveryID uint
	workerID   string
	reason     string
	retryable  bool
	backoff    time.Duration
}

// fakeRepo 实现 NotificationRepository，只记录 worker 调用了什么。
// 状态机的真实行为（outbox、next_run_at）由 repository 测试覆盖。
type fakeRepo struct {
	mu sync.Mutex

	claim      *models.NotificationDelivery
	claimErr   error
	claimCalls []uint

	markSentErr error
	markSent    []uint

	failErr error
	fails   []failCall
	retried bool
}

func (r *fakeRepo) Claim(_ context.Context, deliveryID uint, _ string) (*models.NotificationDelivery, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimCalls = append(r.claimCalls, deliveryID)
	return r.claim, r.claimErr
}

func (r *fakeRepo) MarkSent(ctx context.Context, deliveryID uint, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.markSent = append(r.markSent, deliveryID)
	return r.markSentErr
}

func (r *fakeRepo) Fail(ctx context.Context, deliveryID uint, workerID, reason string, retryable bool, backoff time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fails = append(r.fails, failCall{
		deliveryID: deliveryID,
		workerID:   workerID,
		reason:     reason,
		retryable:  retryable,
		backoff:    backoff,
	})
	return retryable, r.failErr
}

func (r *fakeRepo) RecoverStale(context.Context, time.Duration, int) (repository.NotificationStaleResult, error) {
	return repository.NotificationStaleResult{}, nil
}

func (r *fakeRepo) DeleteTerminalBefore(context.Context, time.Time, int) (int, error) {
	return 0, nil
}

func (r *fakeRepo) snapshot() (claimCalls, markSent []uint, fails []failCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uint(nil), r.claimCalls...),
		append([]uint(nil), r.markSent...),
		append([]failCall(nil), r.fails...)
}

// cancelOnSendMailer 模拟停机宽限期在发送过程中到期。
type cancelOnSendMailer struct {
	cancel context.CancelFunc
	err    error
}

func (m *cancelOnSendMailer) Send(context.Context, mailer.Message) error {
	m.cancel()
	if m.err != nil {
		return m.err
	}
	return context.Canceled
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func testDelivery(opts ...func(*models.NotificationDelivery)) *models.NotificationDelivery {
	d := &models.NotificationDelivery{
		ID:             11,
		EventID:        "register_welcome:7",
		EventType:      models.NotificationEventRegisterWelcome,
		UserID:         7,
		RecipientEmail: "alice@example.com",
		TemplateData:   []byte(`{"nickname":"alice"}`),
		Status:         models.NotificationStatusProcessing,
		Attempts:       1,
		MaxAttempts:    4,
		NextRunAt:      time.Now(),
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

func newTestWorker(t *testing.T, repo repository.NotificationRepository, m mailer.Mailer, consumer kafka.Consumer) (*worker, context.CancelFunc) {
	t.Helper()

	shutdownCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	return &worker{
		repo:           repo,
		mailer:         m,
		consumer:       consumer,
		log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		workerID:       "worker-test",
		sendTimeout:    time.Second,
		persistTimeout: time.Second,
		retryBackoff:   []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute},
		shutdownCtx:    shutdownCtx,
	}, cancel
}

func mailMessageBytes(t *testing.T, deliveryID uint) []byte {
	t.Helper()
	data, err := json.Marshal(mailMessage{DeliveryID: deliveryID})
	if err != nil {
		t.Fatalf("序列化通知消息失败: %v", err)
	}
	return data
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

// runOnce 把一条消息喂给 worker.run，等它提交后取消循环。
func runOnce(t *testing.T, w *worker, fake *kafkatest.Fake, value []byte) {
	t.Helper()

	if err := fake.Produce(context.Background(), kafka.Message{
		Topic: "notification.email",
		Key:   "7",
		Value: value,
	}); err != nil {
		t.Fatalf("写入 fake kafka 失败: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx)
	}()

	waitFor(t, "offset 被提交", func() bool { return len(fake.Committed()) == 1 })
	cancel()
	<-done
}

func committedCount(fake *kafkatest.Fake) int {
	return len(fake.Committed())
}

// ---------------------------------------------------------------------------
// 正例
// ---------------------------------------------------------------------------

func TestWorkerSendsAndMarksSent(t *testing.T) {
	repo := &fakeRepo{claim: testDelivery()}
	fakeMailer := mailertest.New()
	fakeKafka := kafkatest.New()
	w, _ := newTestWorker(t, repo, fakeMailer, fakeKafka)

	runOnce(t, w, fakeKafka, mailMessageBytes(t, 11))

	claimCalls, markSent, fails := repo.snapshot()
	if len(claimCalls) != 1 || claimCalls[0] != 11 {
		t.Fatalf("Claim 调用 = %v，期望 [11]", claimCalls)
	}
	if len(markSent) != 1 || markSent[0] != 11 {
		t.Fatalf("MarkSent 调用 = %v，期望 [11]", markSent)
	}
	if len(fails) != 0 {
		t.Fatalf("成功路径不应调用 Fail: %+v", fails)
	}
	if committedCount(fakeKafka) != 1 {
		t.Fatalf("offset 提交 %d 次，期望 1", committedCount(fakeKafka))
	}

	sent := fakeMailer.Sent()
	if len(sent) != 1 {
		t.Fatalf("发送 %d 封邮件，期望 1", len(sent))
	}
	if sent[0].To != "alice@example.com" {
		t.Fatalf("收件人 = %q", sent[0].To)
	}
	if sent[0].Subject != "欢迎加入博客" {
		t.Fatalf("主题 = %q", sent[0].Subject)
	}
	if sent[0].MessageID != "<notification-11@blog.local>" {
		t.Fatalf("Message-ID = %q", sent[0].MessageID)
	}
}

func TestWorkerDuplicateMessageIsCommitted(t *testing.T) {
	repo := &fakeRepo{claim: nil} // 重复消息、退避未到、次数耗尽
	fakeMailer := mailertest.New()
	fakeKafka := kafkatest.New()
	w, _ := newTestWorker(t, repo, fakeMailer, fakeKafka)

	runOnce(t, w, fakeKafka, mailMessageBytes(t, 11))

	claimCalls, markSent, fails := repo.snapshot()
	if len(claimCalls) != 1 {
		t.Fatalf("Claim 调用 = %v，期望 1 次", claimCalls)
	}
	if len(markSent) != 0 || len(fails) != 0 {
		t.Fatalf("重复消息不应发送或写失败: markSent=%v fails=%+v", markSent, fails)
	}
	if len(fakeMailer.Sent()) != 0 {
		t.Fatalf("重复消息不应发信")
	}
	if committedCount(fakeKafka) != 1 {
		t.Fatalf("重复消息也要提交 offset")
	}
}

func TestWorkerMalformedMessageIsCommitted(t *testing.T) {
	cases := map[string][]byte{
		"不是 JSON":       []byte("not-json"),
		"delivery_id=0": []byte(`{"delivery_id":0}`),
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			repo := &fakeRepo{}
			fakeKafka := kafkatest.New()
			w, _ := newTestWorker(t, repo, mailertest.New(), fakeKafka)

			runOnce(t, w, fakeKafka, value)

			claimCalls, _, _ := repo.snapshot()
			if len(claimCalls) != 0 {
				t.Fatalf("坏消息不应调用 Claim: %v", claimCalls)
			}
			if committedCount(fakeKafka) != 1 {
				t.Fatalf("坏消息应直接提交，避免卡住分区")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 失败分流
// ---------------------------------------------------------------------------

func TestWorkerRetryBackoffSequence(t *testing.T) {
	cases := []struct {
		attempts int
		backoff  time.Duration
	}{
		{1, time.Minute},
		{2, 5 * time.Minute},
		{3, 15 * time.Minute},
	}
	for _, tt := range cases {
		t.Run(fmt.Sprintf("attempt=%d", tt.attempts), func(t *testing.T) {
			repo := &fakeRepo{claim: testDelivery(func(d *models.NotificationDelivery) {
				d.Attempts = tt.attempts
			})}
			fakeMailer := mailertest.New()
			fakeMailer.FailWith(errors.New("smtp 连接超时"))
			fakeKafka := kafkatest.New()
			w, _ := newTestWorker(t, repo, fakeMailer, fakeKafka)

			runOnce(t, w, fakeKafka, mailMessageBytes(t, 11))

			_, markSent, fails := repo.snapshot()
			if len(markSent) != 0 {
				t.Fatalf("失败路径不应 MarkSent: %v", markSent)
			}
			if len(fails) != 1 {
				t.Fatalf("Fail 调用 %d 次，期望 1", len(fails))
			}
			got := fails[0]
			if !got.retryable {
				t.Fatal("网络错误应标记为可重试")
			}
			if got.backoff != tt.backoff {
				t.Fatalf("attempts=%d 的退避 = %v，期望 %v", tt.attempts, got.backoff, tt.backoff)
			}
			if got.reason == "" {
				t.Fatal("失败原因不应为空")
			}
			if committedCount(fakeKafka) != 1 {
				t.Fatal("已安排重试的消息应提交 offset")
			}
		})
	}
}

func TestWorkerExhaustedAttemptsGoesToDLQ(t *testing.T) {
	repo := &fakeRepo{claim: testDelivery(func(d *models.NotificationDelivery) {
		d.Attempts = 4
		d.MaxAttempts = 4
	})}
	fakeMailer := mailertest.New()
	fakeMailer.FailWith(errors.New("smtp 连接超时"))
	fakeKafka := kafkatest.New()
	w, _ := newTestWorker(t, repo, fakeMailer, fakeKafka)

	runOnce(t, w, fakeKafka, mailMessageBytes(t, 11))

	_, _, fails := repo.snapshot()
	if len(fails) != 1 {
		t.Fatalf("Fail 调用 %d 次，期望 1", len(fails))
	}
	if fails[0].retryable {
		t.Fatal("次数耗尽时不应再安排重试")
	}
}

func TestWorkerPermanentFailureGoesToDLQ(t *testing.T) {
	repo := &fakeRepo{claim: testDelivery()}
	fakeMailer := mailertest.New()
	fakeMailer.FailWith(mailer.Permanent(errors.New("RCPT TO 550 拒绝")))
	fakeKafka := kafkatest.New()
	w, _ := newTestWorker(t, repo, fakeMailer, fakeKafka)

	runOnce(t, w, fakeKafka, mailMessageBytes(t, 11))

	_, _, fails := repo.snapshot()
	if len(fails) != 1 {
		t.Fatalf("Fail 调用 %d 次，期望 1", len(fails))
	}
	if fails[0].retryable {
		t.Fatal("永久错误不应再安排重试")
	}
}

func TestWorkerRenderErrorIsPermanent(t *testing.T) {
	repo := &fakeRepo{claim: testDelivery(func(d *models.NotificationDelivery) {
		d.EventType = "promo_blast" // 没有模板
	})}
	fakeKafka := kafkatest.New()
	w, _ := newTestWorker(t, repo, mailertest.New(), fakeKafka)

	runOnce(t, w, fakeKafka, mailMessageBytes(t, 11))

	_, markSent, fails := repo.snapshot()
	if len(markSent) != 0 {
		t.Fatalf("渲染失败不应 MarkSent: %v", markSent)
	}
	if len(fails) != 1 || fails[0].retryable {
		t.Fatalf("渲染失败应按永久错误进 DLQ: %+v", fails)
	}
	if committedCount(fakeKafka) != 1 {
		t.Fatal("永久失败处理后应提交 offset")
	}
}

// ---------------------------------------------------------------------------
// 停机与写库失败
// ---------------------------------------------------------------------------

func TestWorkerShutdownDoesNotConsumeAttempts(t *testing.T) {
	repo := &fakeRepo{}
	shutdownCtx, cancelShutdown := context.WithCancel(context.Background())
	t.Cleanup(cancelShutdown)

	w := &worker{
		repo:           repo,
		mailer:         &cancelOnSendMailer{cancel: cancelShutdown},
		log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		workerID:       "worker-test",
		sendTimeout:    time.Second,
		persistTimeout: time.Second,
		retryBackoff:   []time.Duration{time.Minute},
		shutdownCtx:    shutdownCtx,
	}

	if err := w.process(context.Background(), testDelivery()); err == nil {
		t.Fatal("停机中断应返回错误，让消息不提交")
	}

	_, markSent, fails := repo.snapshot()
	if len(fails) != 0 {
		t.Fatalf("停机中断不应调用 Fail（会消耗 attempts）: %+v", fails)
	}
	if len(markSent) != 0 {
		t.Fatalf("停机中断不应 MarkSent: %v", markSent)
	}
}

func TestWorkerClaimFailureReturnsError(t *testing.T) {
	repo := &fakeRepo{claimErr: errors.New("数据库不可用")}
	fakeKafka := kafkatest.New()
	w, _ := newTestWorker(t, repo, mailertest.New(), fakeKafka)

	err := w.handle(context.Background(), kafka.Record{Value: mailMessageBytes(t, 11)})
	if err == nil {
		t.Fatal("Claim 失败应返回错误，不能提交 offset")
	}
}

func TestWorkerMarkSentFailureReturnsError(t *testing.T) {
	repo := &fakeRepo{markSentErr: errors.New("数据库不可用")}
	w, _ := newTestWorker(t, repo, mailertest.New(), kafkatest.New())

	if err := w.process(context.Background(), testDelivery()); err == nil {
		t.Fatal("MarkSent 失败应返回错误，不能提交 offset")
	}
}

func TestWorkerFailWriteErrorReturnsError(t *testing.T) {
	repo := &fakeRepo{failErr: errors.New("数据库不可用")}
	fakeMailer := mailertest.New()
	fakeMailer.FailWith(errors.New("smtp 连接超时"))
	w, _ := newTestWorker(t, repo, fakeMailer, kafkatest.New())

	if err := w.process(context.Background(), testDelivery()); err == nil {
		t.Fatal("Fail 写库失败应返回错误，不能提交 offset")
	}
}

// ---------------------------------------------------------------------------
// 安全
// ---------------------------------------------------------------------------

func TestWorkerLogsDoNotLeakSensitiveData(t *testing.T) {
	repo := &fakeRepo{}
	fakeMailer := mailertest.New()
	fakeMailer.FailWith(errors.New("smtp 连接超时"))

	var buf bytes.Buffer
	w := &worker{
		repo:           repo,
		mailer:         fakeMailer,
		log:            slog.New(slog.NewTextHandler(&buf, nil)),
		workerID:       "worker-test",
		sendTimeout:    time.Second,
		persistTimeout: time.Second,
		retryBackoff:   []time.Duration{time.Minute},
		shutdownCtx:    context.Background(),
	}

	_ = w.process(context.Background(), testDelivery())

	logs := buf.String()
	for _, secret := range []string{"alice@example.com", `"nickname"`, "alice"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("日志不应包含 %q：%s", secret, logs)
		}
	}
}
