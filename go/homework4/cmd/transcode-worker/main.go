package main

// cmd/transcode-worker 是独立的转码进程：
//
//	Kafka(video.transcode.jobs) → 领取任务 → 下载原视频 → ffprobe/ffmpeg
//	→ 上传 HLS 到 R2 → 写回 video_transcodes
//
// 它不和 API 一起跑：ffmpeg 是长任务，会占 CPU/内存/临时盘，
// 必须隔离；API 只负责把任务写进 outbox。

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"blog/config"
	"blog/db"
	"blog/internal/workerobs"
	"blog/pkg/kafka"
	"blog/pkg/logger"
	"blog/pkg/storage"
	"blog/repository"
)

func main() {
	os.Exit(run())
}

func run() int {
	// SIGINT/SIGTERM：先停止拉新消息，再给在跑任务留一段宽限。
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

	// 转码开关关闭时 worker 无事可做，正常退出（docker 里不会反复重启）。
	if !cfg.TranscodeEnabled {
		log.Info("transcode_enabled=false，转码 worker 退出")
		return 0
	}

	// ffmpeg/ffprobe 缺失时启动就失败，而不是等第一条任务才发现。
	if path, err := exec.LookPath(cfg.TranscodeFFmpegPath); err != nil {
		log.Error("找不到 ffmpeg", "path", cfg.TranscodeFFmpegPath, "err", err)
		return 1
	} else {
		log.Info("ffmpeg 可用", "path", path)
	}
	if path, err := exec.LookPath(cfg.TranscodeFFprobePath); err != nil {
		log.Error("找不到 ffprobe", "path", cfg.TranscodeFFprobePath, "err", err)
		return 1
	} else {
		log.Info("ffprobe 可用", "path", path)
	}

	retryBackoff, err := cfg.TranscodeRetrySchedule()
	if err != nil {
		log.Error("解析 transcode_retry_backoff 失败", "err", err)
		return 1
	}

	// 连接池只服务 N 个 worker 的状态写回，不需要 API 那么大。
	conn, err := db.New(
		cfg.DatabaseURL,
		db.WithSlogLogger(log, level),
		db.WithPool(db.PoolConfig{
			MaxOpenConns:    cfg.TranscodeWorkers + 2,
			MaxIdleConns:    cfg.TranscodeWorkers + 2,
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
			return workerobs.NewTranscodeSampler(m, sqlDB, cfg.TranscodeStaleLock)
		},
	})
	if err != nil {
		log.Error("启动 worker 观测失败", "err", err)
		return 1
	}
	defer obsRuntime.Shutdown()

	// worker 必须能写对象存储；Disabled（未配置 R2）时直接退出。
	store, err := storage.New(storage.Options{
		Env:             cfg.Env,
		Enabled:         cfg.UploadEnabled,
		AccountID:       cfg.R2AccountID,
		Endpoint:        cfg.R2Endpoint,
		Region:          cfg.R2Region,
		AccessKeyID:     cfg.R2AccessKeyID,
		SecretAccessKey: cfg.R2SecretAccessKey,
		PrivateBucket:   cfg.R2PrivateBucket,
		PublicBucket:    cfg.R2PublicBucket,
		PublicBaseURL:   cfg.R2PublicBaseURL,
	})
	if err != nil {
		log.Error("初始化对象存储失败", "err", err)
		return 1
	}
	if _, disabled := store.(storage.Disabled); disabled {
		log.Error("对象存储未配置，转码 worker 无法上传 HLS；请配置 R2 或关闭 transcode_enabled")
		return 1
	}

	media := &ffmpegMedia{
		ffmpegPath:     cfg.TranscodeFFmpegPath,
		ffprobePath:    cfg.TranscodeFFprobePath,
		maxHeight:      cfg.TranscodeMaxHeight,
		segmentSeconds: cfg.TranscodeSegmentSeconds,
		threads:        cfg.TranscodeFFmpegThreads,
	}

	// 先建好所有 consumer，任何一个失败都不启动 worker。
	consumers := make([]kafka.Consumer, 0, cfg.TranscodeWorkers)
	for i := 0; i < cfg.TranscodeWorkers; i++ {
		consumer, err := kafka.NewConsumer(
			cfg.KafkaBrokerList(),
			cfg.KafkaConsumerGroup,
			[]string{cfg.KafkaTranscodeTopic},
			cfg.KafkaMaxPollInterval,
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

	transcodes := repository.NewTranscodeRepository(conn, cfg.KafkaTranscodeTopic, cfg.KafkaTranscodeDLQTopic)

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "worker"
	}

	// pollCtx 控制「还拉不拉新消息」；shutdownCtx 控制「在跑的任务还能不能继续」。
	// 收到信号先取消 pollCtx，宽限到期再取消 shutdownCtx（ffmpeg 一起被杀）。
	pollCtx, cancelPoll := context.WithCancel(context.Background())
	defer cancelPoll()
	shutdownCtx, cancelShutdown := context.WithCancel(context.Background())
	defer cancelShutdown()

	workers := make([]*worker, 0, len(consumers))
	for i, consumer := range consumers {
		workers = append(workers, &worker{
			repo:           transcodes,
			store:          store,
			media:          media,
			consumer:       consumer,
			log:            log,
			workerID:       fmt.Sprintf("%s-%d-%d", hostname, os.Getpid(), i),
			jobTimeout:     cfg.TranscodeJobTimeout,
			maxDuration:    cfg.TranscodeMaxDuration,
			maxHeight:      cfg.TranscodeMaxHeight,
			retryBackoff:   retryBackoff,
			persistTimeout: 10 * time.Second,
			shutdownCtx:    shutdownCtx,
			obs:            obsRuntime.Metrics,
		})
	}

	log.Info("转码 worker 进程启动",
		"workers", len(workers),
		"group", cfg.KafkaConsumerGroup,
		"topic", cfg.KafkaTranscodeTopic,
		"job_timeout", cfg.TranscodeJobTimeout,
		"shutdown_timeout", cfg.TranscodeShutdownTimeout,
	)

	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(w *worker) {
			defer wg.Done()
			w.run(pollCtx)
		}(w)
	}

	<-sigCtx.Done()
	log.Info("收到退出信号，停止拉取新任务", "grace", cfg.TranscodeShutdownTimeout)
	cancelPoll()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Info("所有 worker 已退出")
	case <-time.After(cfg.TranscodeShutdownTimeout):
		// 宽限到期：取消正在跑的任务，ffmpeg 会被 CommandContext 杀掉。
		// 任务行仍是 processing，35 分钟后由 relay 的 stale 回收重新排队。
		log.Warn("停机宽限到期，取消正在执行的任务")
		cancelShutdown()
		<-done
	}

	for _, c := range consumers {
		c.Close()
	}
	return 0
}
