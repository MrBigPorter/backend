package app

import (
	"blog/config"
	"blog/pkg/logger"
	"blog/service"
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"
)

// Run 负责整个进程的启动顺序：配置 → 日志 → 连库/检查/装配 → 监听 → 优雅关闭。
// 所有错误都向上返回，由 main 决定退出码。
func Run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	appLog, level, err := newLogger(cfg)
	if err != nil {
		return err
	}
	slog.SetDefault(appLog)

	d, err := build(cfg, appLog, level)
	if err != nil {
		return err
	}

	// defer 保证 serve（含 Shutdown）返回后才收尾：d.close 先排空日志队列，再关连接池。
	defer d.close(appLog)

	// 定期上报访问日志丢弃数；defer 顺序保证先停上报，再关队列。
	dropStop := make(chan struct{})
	defer close(dropStop)
	go reportDroppedLogs(dropStop, d.logQueue, appLog, dropReportInterval)

	// 运行心跳：每 5 分钟一条 Info，6b-2 用日志断流告警检测进程或采集链路。
	heartbeatStop := make(chan struct{})
	defer close(heartbeatStop)
	go runHeartbeat(heartbeatStop, heartbeatInterval, appLog)

	// 浏览量落库 goroutine：每 ViewFlushInterval 调一次 FlushViews。
	// 分工：请求 goroutine 只负责 Inc 内存，这里负责定时把增量写进数据库。
	// viewStop 只用来通知它退出；viewWG 用来在关闭时确认它真的退出了。
	viewStop := make(chan struct{})
	var viewWG sync.WaitGroup
	viewWG.Add(1)
	go func() {
		// Done 在这个 goroutine 自己退出时执行，下面的 Wait 才能返回。
		defer viewWG.Done()
		runViewFlush(viewStop, d.postSvc, cfg.ViewFlushInterval, cfg.ViewFlushTimeout, cfg.ViewFlushBatchSize, appLog)
	}()

	// 点赞落库 goroutine：与浏览量相同模式，使用独立配置与计数器。
	likeStop := make(chan struct{})
	var likeWG sync.WaitGroup
	likeWG.Add(1)
	go func() {
		defer likeWG.Done()
		runLikeFlush(likeStop, d.likeSvc, cfg.LikeFlushInterval, cfg.LikeFlushTimeout, cfg.LikeFlushBatchSize, appLog)
	}()

	var janitorWG sync.WaitGroup
	if d.janitor != nil {
		// janitor：每分钟清理一批过期 pending。上传关闭时 d.janitor 为 nil，
		// 此时不启动 goroutine——避免把 nil 指针装进 interface 后调用 RunOnce。
		janitorCtx, janitorCancel := context.WithCancel(context.Background())
		janitorWG.Add(1)
		go func() {
			defer janitorWG.Done()
			runFileJanitor(janitorCtx, d.janitor, time.Minute, appLog)
		}()

		defer func() {
			// 先发停止信号再 Wait：确认它不再碰 DB，后面的 d.close 才能关连接池。
			janitorCancel()
			janitorWG.Wait()
		}()
	}

	// 关停：先停 ticker 并等它退出，再 FlushAll，最后才轮到 d.close 关库。
	// 写成 defer 有两个原因：
	//   1. serve 无论正常返回还是出错返回，这段收尾都会执行；
	//   2. defer 是 LIFO——本段比上面的 defer d.close 晚注册，所以先执行，
	//      保证 FlushAll 的时候连接池还活着。
	defer func() {
		// 先发停止信号再 Wait，顺序不能反：
		// 如果直接 FlushAll，ticker 可能同时在 TakeBatch，两边抢同一批数据。
		close(viewStop)
		viewWG.Wait()

		// ticker 已停、不再有新请求，这里把内存里剩下的增量循环写完。
		// 用独立超时兜底：数据库卡住时不能让进程一直退不出去。
		ctx, cancel := context.WithTimeout(context.Background(), cfg.ViewFlushTimeout)
		defer cancel()

		if _, err := d.postSvc.FlushAllViews(ctx, cfg.ViewFlushBatchSize); err != nil {
			appLog.Warn("关闭前浏览量落库失败", "err", err)
		}
	}()

	// 点赞的关闭顺序与浏览量一致：停 ticker → 等 goroutine 退出 → 排空内存增量。
	defer func() {
		close(likeStop)
		likeWG.Wait()

		ctx, cancel := context.WithTimeout(context.Background(), cfg.LikeFlushTimeout)
		defer cancel()

		if _, err := d.likeSvc.FlushAllLikes(ctx, cfg.LikeFlushBatchSize); err != nil {
			appLog.Warn("关闭前点赞数落库失败", "err", err)
		}
	}()

	// LIFO：它比 FlushAll 的 defer 晚注册，所以先执行——
	// HTTP Shutdown 后先排空访问日志，再落浏览量，最后 d.close 关 limiter/cache/db。
	defer d.drainLogs(appLog)

	// 指标 server：启用时在 serve 主服务前监听；端口被占用直接启动失败。
	// defer 放在 drainLogs 之后注册，LIFO 保证主服务退出后先停指标端口再收尾。
	ms, err := startMetricsIfEnabled(cfg, d.metrics, appLog)
	if err != nil {
		return err
	}
	defer ms.Shutdown(config.HTTPShutdownTimeout, appLog)

	srv := newServer(fmt.Sprintf(":%d", cfg.Port), d.handler)

	// 先打日志再监听：端口被占用时也能看到这条。
	appLog.Info("服务器启动", "addr", srv.Addr)
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", srv.Addr, err)
	}

	if err := serve(ctx, srv, ln, appLog, config.HTTPShutdownTimeout); err != nil {
		return err
	}

	// 收尾由 defer 完成，实际顺序：日志 drain → 浏览量 FlushAll →
	// 停丢弃数上报 → limiter Close → cache Close → sqlDB.Close。
	appLog.Info("server 已退出")
	return nil
}

// newLogger 把配置里的日志级别和格式变成可用的 logger。
func newLogger(cfg *config.Config) (*slog.Logger, slog.Level, error) {
	level, err := logger.ParseLevel(cfg.LogLevel)
	if err != nil {
		return nil, 0, fmt.Errorf("解析 LOG_LEVEL 失败: %w", err)
	}
	format, err := logger.ParseFormat(cfg.LogFormat)
	if err != nil {
		return nil, 0, fmt.Errorf("解析 LOG_FORMAT 失败: %w", err)
	}
	appLog, err := logger.New(logger.Options{Level: level, Format: format})
	if err != nil {
		return nil, 0, fmt.Errorf("初始化日志失败: %w", err)
	}
	return appLog, level, nil
}

// runViewFlush 是浏览量的后台落库循环：
// 每 interval 从内存取一批写进数据库，收到 stop 就退出。
// 整个进程只启动一个；关闭时由调用方 close(viewStop) 并 Wait。
func runViewFlush(
	stop <-chan struct{},
	svc *service.PostService,
	interval time.Duration,
	flushTime time.Duration,
	batchSize int,
	log *slog.Logger) {
	// Ticker 按固定间隔反复触发；Timer 只会响一次。
	ticker := time.NewTicker(interval)
	// 必须 Stop，否则底层计时器资源不会释放。
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			// 每次落库单独设超时：数据库慢时只放弃本轮，不卡死整个循环。
			ctx, cancel := context.WithTimeout(context.Background(), flushTime)
			n, err := svc.FlushViews(ctx, batchSize)
			// 这里不能用 defer cancel：defer 要等函数返回才执行，
			// 写在循环里会一直累积，直到 goroutine 退出才释放。
			cancel()
			if err != nil {
				log.Warn("浏览量落库失败", "err", err)
				continue
			}
			if n > 0 {
				log.Debug("浏览量已落库", "articles", n)
			}
		case <-stop:
			// 收到停止信号：这里不再 flush。
			// 内存里剩下的增量由 app.Run 的 defer 统一 FlushAllViews。
			return
		}
	}

}

// runLikeFlush 是点赞计数的后台落库循环：
// 每 interval 从内存取一批写进 posts.like_count，收到 stop 就退出。
// 关闭时由调用方 close(likeStop) 并 Wait，剩余增量由 Run 的 defer 统一排空。
func runLikeFlush(
	stop <-chan struct{},
	svc *service.LikeService,
	interval time.Duration,
	flushTime time.Duration,
	batchSize int,
	log *slog.Logger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), flushTime)
			n, err := svc.FlushLikes(ctx, batchSize)
			cancel()
			if err != nil {
				log.Warn("点赞数落库失败", "err", err)
				continue
			}
			if n > 0 {
				log.Debug("点赞数已落库", "articles", n)
			}
		case <-stop:
			return
		}
	}
}

// fileJanitorRunner 是后台循环需要的最小接口：
// 生产传 *service.FileJanitor，测试可以注入假实现观察启停。
type fileJanitorRunner interface {
	RunOnce(ctx context.Context, now time.Time) (int, error)
}

// runFileJanitor 每分钟清理一批过期 pending 上传。
func runFileJanitor(ctx context.Context, j fileJanitorRunner, interval time.Duration, log *slog.Logger) {
	if j == nil {
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// 一轮单独设超时：对象存储慢时只放弃本轮，不拖死退出。
			roundCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			n, err := j.RunOnce(roundCtx, time.Now())
			cancel()
			if ctx.Err() != nil { // 停机取消，不是失败
				return
			}
			if err != nil {
				log.Warn("清理过期上传失败", "err", err)
				continue
			}
			if n > 0 {
				log.Info("已清理过期上传", "rows", n)
			}
		}
	}
}
