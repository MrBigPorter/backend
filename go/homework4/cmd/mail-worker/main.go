package main

// mail-worker 负责消费 notification.email：领取投递 → 渲染 → SMTP 发送
// → 成功/重试/DLQ。API 进程只在业务事务里写 outbox，不直接发信。
//
// 启动顺序：配置 → 日志 → DB → SMTP → consumer → worker + janitor。
// 关闭顺序：停止拉取 → 宽限等在途邮件 → 取消发送 → 等待 janitor → 关 consumer/DB。

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"blog/config"
	"blog/db"
	"blog/internal/workerobs"
	"blog/pkg/kafka"
	"blog/pkg/logger"
	"blog/pkg/mailer"
	"blog/repository"
)

const (
	// 发信是短任务，rebalance 不需要转码那么长的宽限。
	mailRebalanceTimeout = 30 * time.Second

	// stale 回收一分钟扫一次；清理一小时一次，每批 1000 条。
	mailStaleCheckInterval = time.Minute
	mailStaleBatch         = 100
	mailCleanupInterval    = time.Hour
	mailCleanupBatch       = 1000

	// 状态写回超时：与 worker 的默认值一致。
	mailPersistTimeout = 10 * time.Second
)

func main() {
	os.Exit(run())
}

// run 单独一层，保证 signal.NotifyContext 的 defer stop() 会执行；
// os.Exit 只在 main 里调用。
func run() int {
	// SIGINT（Ctrl+C）/ SIGTERM（docker stop）时 ctx 被取消。
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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

	// 关闭邮件链路时 worker 无事可做：不连 DB、不连 SMTP、不建 consumer。
	if !cfg.MailEnabled {
		log.Info("mail_enabled=false，mail worker 退出")
		return 0
	}

	backoff, err := cfg.MailRetrySchedule()
	if err != nil {
		log.Error("解析 mail_retry_backoff 失败", "err", err)
		return 1
	}

	// 连接池只服务 N 个 worker 与 janitor，不需要 API 那么大。
	conn, err := db.New(
		cfg.DatabaseURL,
		db.WithSlogLogger(log, level),
		db.WithPool(db.PoolConfig{
			MaxOpenConns:    cfg.MailWorkers + 2,
			MaxIdleConns:    cfg.MailWorkers + 2,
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
	defer sqlDB.Close()

	obsRuntime, err := workerobs.StartRuntime(workerobs.RuntimeOptions{
		Enabled:   cfg.MetricsEnabled,
		Bind:      cfg.MetricsBind,
		Log:       log,
		PoolStats: sqlDB.Stats,
		NewSampler: func(m *workerobs.Metrics) (*workerobs.BacklogSampler, error) {
			return workerobs.NewMailSampler(m, sqlDB, cfg.MailStaleLock)
		},
	})
	if err != nil {
		log.Error("启动 worker 观测失败", "err", err)
		return 1
	}
	defer obsRuntime.Shutdown()

	smtp, err := mailer.NewSMTP(mailer.SMTPOptions{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		Username: cfg.SMTPUsername,
		Password: cfg.SMTPPassword,
		From:     cfg.SMTPFrom,
		FromName: cfg.SMTPFromName,
		TLSMode:  cfg.SMTPTLSMode,
		Timeout:  cfg.MailSendTimeout,
	})
	if err != nil {
		// 错误里不含密码；NewSMTP 只校验参数。
		log.Error("初始化 SMTP 失败", "err", err)
		return 1
	}

	// 先建好所有 consumer，任何一个失败都不启动 worker。
	consumers := make([]kafka.Consumer, 0, cfg.MailWorkers)
	for i := 0; i < cfg.MailWorkers; i++ {
		consumer, err := kafka.NewConsumer(
			cfg.KafkaBrokerList(),
			cfg.KafkaMailConsumerGroup,
			[]string{cfg.KafkaMailTopic},
			mailRebalanceTimeout,
		)
		if err != nil {
			log.Error("创建 Kafka consumer 失败", "index", i, "err", err)
			for _, c := range consumers {
				c.Close()
			}
			return 1
		}
		consumers = append(consumers, consumer)
	}

	notifications := repository.NewNotificationRepository(conn, cfg.KafkaMailTopic, cfg.KafkaMailDLQTopic)
	verification := repository.NewVerificationRepository(conn)

	// 配置校验已保证非空且带 scheme；这里只去掉尾部斜杠，
	// 避免拼出 https://host//api/v1/... 这种双斜杠链接。
	verifyBaseURL := strings.TrimRight(cfg.MailVerifyBaseURL, "/")

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "mail-worker"
	}

	// pollCtx 控制「还拉不拉新消息」；shutdownCtx 控制「手上的邮件还能不能发完」。
	pollCtx, cancelPoll := context.WithCancel(context.Background())
	defer cancelPoll()
	shutdownCtx, cancelShutdown := context.WithCancel(context.Background())
	defer cancelShutdown()

	workers := make([]*worker, 0, len(consumers))
	for i, consumer := range consumers {
		workers = append(workers, &worker{
			repo:           notifications,
			verifier:       verification,
			mailer:         smtp,
			consumer:       consumer,
			log:            log,
			workerID:       fmt.Sprintf("%s-%d-%d", hostname, os.Getpid(), i),
			verifyBaseURL:  verifyBaseURL,
			sendTimeout:    cfg.MailSendTimeout,
			persistTimeout: mailPersistTimeout,
			retryBackoff:   backoff,
			shutdownCtx:    shutdownCtx,
			obs:            obsRuntime.Metrics,
		})
	}

	log.Info("mail worker 进程启动",
		"workers", len(workers),
		"group", cfg.KafkaMailConsumerGroup,
		"topic", cfg.KafkaMailTopic,
		"dlq", cfg.KafkaMailDLQTopic,
		"stale_lock", cfg.MailStaleLock,
		"shutdown_timeout", cfg.MailShutdownTimeout,
	)

	// janitor：stale 回收 + 终态清理，与发送 worker 共用同一个仓库。
	janitorDone := make(chan struct{})
	go func() {
		defer close(janitorDone)
		runJanitor(pollCtx, notifications, log, cfg.MailStaleLock, cfg.MailRetention, obsRuntime.Metrics)
	}()

	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(w *worker) {
			defer wg.Done()
			w.run(pollCtx)
		}(w)
	}

	<-sigCtx.Done()
	log.Info("收到退出信号，停止拉取新消息", "grace", cfg.MailShutdownTimeout)
	cancelPoll()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Info("所有 worker 已退出")
	case <-time.After(cfg.MailShutdownTimeout):
		// 宽限到期：取消正在发送的邮件。投递行仍是 processing，
		// 由 stale 回收重新排队；不会消耗额外的 attempts。
		log.Warn("停机宽限到期，取消正在发送的邮件")
		cancelShutdown()
		<-done
	}

	// pollCtx 已取消，janitor 收到信号后退出；等它结束再关连接池。
	<-janitorDone

	for _, c := range consumers {
		c.Close()
	}
	return 0
}
