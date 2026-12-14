package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"blog/config"
	"blog/db"
	"blog/internal/workerobs"
	"blog/models"
	"blog/pkg/kafka"
	"blog/pkg/logger"
	"blog/repository"
)

// 单条消息发布超时：Kafka 慢或不可达时不能无限占着数据库事务，
// 超时按「发布失败」处理，记 attempts/last_error，下一轮重试。
const publishTimeout = 5 * time.Second

// 多久扫一次卡死的转码任务。比 outbox 轮询慢得多：
// stale 阈值是分钟级，扫太勤没有意义，还白占数据库。
const recoverEvery = time.Minute

// 已发布 outbox 的保留期：和 Kafka topic 的 retention 对齐，
// 更早的消息 Kafka 自己也没了，outbox 留着无法重放。
const outboxRetention = 7 * 24 * time.Hour

// 清理不用太勤，一小时一次足够；每批 1000 条，避免长事务锁表。
const (
	cleanupEvery = time.Hour
	cleanupBatch = 1000
)

func main() {
	os.Exit(run())
}

// run 单独一层，保证 signal.NotifyContext 的 defer stop() 会执行；
// os.Exit 只在 main 里调用。
func run() int {
	// SIGINT（Ctrl+C）/ SIGTERM（docker stop）时 ctx 被取消：
	// 正在跑的 ProcessPending 会回滚未提交的标记，然后循环退出。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		return 1
	}

	level, err := logger.ParseLevel(cfg.LogLevel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "日志级别无效: %v\n", err)
		return 1
	}
	format, err := logger.ParseFormat(cfg.LogFormat)
	if err != nil {
		fmt.Fprintf(os.Stderr, "日志格式无效: %v\n", err)
		return 1
	}
	log, err := logger.New(logger.Options{Level: level, Format: format})
	if err != nil {
		fmt.Fprintf(os.Stderr, "创建日志失败: %v\n", err)
		return 1
	}
	slog.SetDefault(log)

	// 数据库：relay 只需要 outbox 表，连接池比 API 小得多（默认值来自配置）。
	conn, err := db.New(
		cfg.DatabaseURL,
		db.WithSlogLogger(log, level),
		db.WithPool(db.PoolConfig{
			MaxOpenConns:    cfg.DBMaxOpenConns,
			MaxIdleConns:    cfg.DBMaxIdleConns,
			ConnMaxLifetime: cfg.DBConnMaxLifetime,
			ConnMaxIdleTime: cfg.DBConnMaxIdleTime,
		}),
	)
	if err != nil {
		log.Error("连接数据库失败", "err", err)
		return 1
	}
	sqlDB, err := conn.DB()
	if err != nil {
		log.Error("获取底层连接失败", "err", err)
		return 1
	}
	// defer 顺序（后进先出）：先关 producer，再停观测栈，最后关连接池。
	defer sqlDB.Close()

	obsRuntime, err := workerobs.StartRuntime(workerobs.RuntimeOptions{
		Enabled:   cfg.MetricsEnabled,
		Bind:      cfg.MetricsBind,
		Log:       log,
		PoolStats: sqlDB.Stats,
		NewSampler: func(m *workerobs.Metrics) (*workerobs.BacklogSampler, error) {
			return workerobs.NewOutboxSampler(m, sqlDB)
		},
	})
	if err != nil {
		log.Error("启动 worker 观测失败", "err", err)
		return 1
	}
	defer obsRuntime.Shutdown()

	// NewProducer 不会立刻连接；Kafka 暂时不可用时 relay 仍能启动，
	// 失败会在每次 Produce 时返回，记 last_error 后继续重试。
	producer, err := kafka.NewProducer(cfg.KafkaBrokerList())
	if err != nil {
		log.Error("创建 Kafka producer 失败", "err", err)
		return 1
	}
	defer producer.Close()

	relay := &relay{
		repo:       repository.NewOutboxRepository(conn),
		transcodes: repository.NewTranscodeRepository(conn, cfg.KafkaTranscodeTopic, cfg.KafkaTranscodeDLQTopic),
		producer:   producer,
		log:        log,
		batch:      cfg.KafkaOutboxBatch,
		interval:   cfg.KafkaOutboxPollInterval,
		staleAfter: cfg.TranscodeStaleLock,
		obs:        obsRuntime.Metrics,
	}
	relay.run(ctx)
	return 0
}

// relay 把 outbox 表里到点未发布的行搬到 Kafka。
type relay struct {
	repo       repository.OutboxRepository
	transcodes repository.TranscodeRepository
	producer   kafka.Producer
	log        *slog.Logger
	batch      int
	interval   time.Duration
	staleAfter time.Duration
	obs        *workerobs.Metrics
}

func (r *relay) recordLoopError(stage string) {
	if r.obs != nil {
		r.obs.RecordLoopError(stage)
	}
}

func (r *relay) recordOutcome(outcome string) {
	if r.obs != nil {
		r.obs.RecordOutcome(outcome)
	}
}

// run 是主循环：定时器驱动，收到退出信号就返回。
func (r *relay) run(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	recoverTicker := time.NewTicker(recoverEvery)
	defer recoverTicker.Stop()

	cleanupTicker := time.NewTicker(cleanupEvery)
	defer cleanupTicker.Stop()

	r.log.Info("outbox relay 启动",
		"batch", r.batch,
		"interval", r.interval,
		"stale_after", r.staleAfter,
		"recover_every", recoverEvery,
		"outbox_retention", outboxRetention,
		"cleanup_every", cleanupEvery,
	)

	for {
		select {
		case <-ctx.Done():
			r.log.Info("outbox relay 收到退出信号，停止")
			return
		case <-ticker.C:
			r.tick(ctx)
		case <-recoverTicker.C:
			r.recover(ctx)
		case <-cleanupTicker.C:
			r.cleanup(ctx)
		}
	}
}

// tick 处理一批：领行 → 逐条发布 → 回写结果，全在一个事务里。
func (r *relay) tick(ctx context.Context) {
	claimed, err := r.repo.ProcessPending(ctx, r.batch, r.publish)
	if err != nil {
		// 关闭导致的取消不是故障；行已回滚，下次启动重发。
		if ctx.Err() != nil {
			return
		}
		r.recordLoopError(workerobs.StageDB)
		r.log.Error("outbox relay 本轮失败",
			"event", "outbox_tick_failed",
			"stage", workerobs.StageDB,
			"err", err,
		)
		return
	}
	if claimed > 0 {
		r.log.Info("outbox relay 处理一批", "claimed", claimed)
	}
}

// recover 每分钟回收一次卡死的转码任务。
func (r *relay) recover(ctx context.Context) {
	result, err := r.transcodes.RecoverStale(ctx, r.staleAfter, r.batch)
	if err != nil {
		// 停机取消不是故障；事务已回滚，下次启动再扫。
		if ctx.Err() != nil {
			return
		}
		r.recordLoopError(workerobs.StageRecover)
		r.log.Error("stale 回收失败",
			"event", "stale_recover_failed",
			"stage", workerobs.StageRecover,
			"kind", workerobs.StaleTranscode,
			"err", err,
		)
		return
	}
	if result.Requeued > 0 || result.Failed > 0 {
		if r.obs != nil {
			r.obs.AddStaleRecovered(workerobs.StaleTranscode, result.Requeued+result.Failed)
		}
		r.log.Warn("回收卡死的转码任务",
			"event", "stale_recovered",
			"kind", workerobs.StaleTranscode,
			"requeued", result.Requeued,
			"failed", result.Failed,
		)
	}
}

// cleanup 删除保留期之外的已发布 outbox 行。
// 每一批单独一条语句；删满一批说明后面可能还有，继续删到不满为止。
func (r *relay) cleanup(ctx context.Context) {
	cutoff := time.Now().Add(-outboxRetention)

	total := 0
	for {
		n, err := r.repo.DeletePublishedBefore(ctx, cutoff, cleanupBatch)
		if err != nil {
			// 停机取消不是故障；下一轮再继续。
			if ctx.Err() != nil {
				return
			}
			r.recordLoopError(workerobs.StageCleanup)
			r.log.Error("清理已发布 outbox 失败",
				"event", "outbox_cleanup_failed",
				"stage", workerobs.StageCleanup,
				"err", err,
				"deleted", total,
			)
			return
		}
		total += n
		if n < cleanupBatch {
			break
		}
	}
	if total > 0 {
		r.log.Info("清理已发布 outbox", "deleted", total)
	}
}

// publish 是传给仓库的回调：把一行 outbox 转成 Kafka 消息。
// 每条约一个独立超时，避免单条卡住整批（也就卡住事务和行锁）。
func (r *relay) publish(ctx context.Context, row models.Outbox) error {
	if r.obs != nil {
		start := time.Now()
		r.obs.InflightInc()
		defer func() {
			r.obs.InflightDec()
			r.obs.ObserveProcessing(time.Since(start).Seconds())
		}()
	}

	pctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()

	err := r.producer.Produce(pctx, kafka.Message{
		Topic: row.Topic,
		Key:   row.PartitionKey, // 让同一文件进同一分区
		Value: row.Payload,
	})
	if err != nil {
		// 停机取消不是 Kafka 故障，行会回滚等下次启动重发。
		if ctx.Err() != nil {
			return err
		}
		r.recordLoopError(workerobs.StagePublish)
		r.log.Warn("outbox 发布失败，稍后重试",
			"event", "outbox_publish",
			"outcome", "retry",
			"stage", workerobs.StagePublish,
			"outbox_id", row.ID,
			"topic", row.Topic,
			"attempts", row.Attempts+1,
			"err", err,
		)
		return err
	}

	r.recordOutcome(workerobs.OutcomeSuccess)
	r.log.Info("outbox 发布成功",
		"event", "outbox_publish",
		"outcome", workerobs.OutcomeSuccess,
		"outbox_id", row.ID,
		"topic", row.Topic,
		"attempts", row.Attempts,
	)
	return nil
}
