package app

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"blog/config"
	"blog/db"
	"blog/handlers"
	"blog/internal/metrics"
	"blog/middleware"
	"blog/pkg/bloom"
	"blog/pkg/cache"
	"blog/pkg/counter"
	"blog/pkg/eventqueue"
	"blog/pkg/logqueue"
	"blog/pkg/storage"
	"blog/repository"
	"blog/router"
	"blog/service"

	"gorm.io/gorm"
)

// deps 是启动后要一直持有的东西：Run 用它起服务、关库。
type deps struct {
	db                *gorm.DB
	sqlDB             *sql.DB
	handler           http.Handler
	logQueue          *logqueue.Queue   // 访问日志异步队列；nil 表示同步写
	eventQueue        *eventqueue.Queue // 审核审计等异步事件队列
	postSvc           *service.PostService
	likeSvc           *service.LikeService
	cacheStore        cache.Store
	rateLimiter       *middleware.RateLimiter // 公开 IP 限流；nil 表示限流关闭
	uploadRateLimiter *middleware.RateLimiter // 上传按用户限流；nil 表示未启用
	janitor           *service.FileJanitor    // 过期 pending 清理；nil 表示上传未启用
	metrics           *metrics.Metrics        // Prometheus 指标集合
	drainOnce         sync.Once               // 访问日志只排空一次
}

// build 从配置开始完成连库、结构检查和全部装配。
// 任何一步失败都返回 error，由 Run 决定怎么处理。
func build(cfg *config.Config, log *slog.Logger, level slog.Level) (*deps, error) {
	dbConn, err := db.New(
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
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}

	sqlDB, err := dbConn.DB()
	if err != nil {
		return nil, fmt.Errorf("获取底层 sql.DB 失败: %w", err)
	}

	// 访问日志队列：容量来自配置；手工构造的 Config 没设时退化为同步写（nil）。
	// logqueue.New 内部做两件事：建带缓冲的 channel，并 `go worker()` 启动
	// 唯一的消费者 goroutine——New 返回时它已经在 channel 上等任务了。
	var logQueue *logqueue.Queue
	if cfg.LogQueueSize > 0 {
		logQueue = logqueue.New(cfg.LogQueueSize)
	}

	// 异步事件队列：生产配置已校验大于 0；手工构造 Config 的测试回退默认值。
	eventQueueSize := cfg.EventQueueSize
	if eventQueueSize <= 0 {
		eventQueueSize = 256
	}
	eventQueueWorkers := cfg.EventQueueWorkers
	if eventQueueWorkers <= 0 {
		eventQueueWorkers = 4
	}
	eventQueue := eventqueue.New(
		eventQueueSize,
		eventQueueWorkers,
		service.NewModerationAuditHandler(log),
		log,
	)

	// 指标集合：连接池快照来自底层 sql.DB，丢弃数来自访问日志队列，
	// 事件队列计数来自队列 Stats 快照。
	var dropped func() int64
	if logQueue != nil {
		dropped = logQueue.Dropped
	}
	m := metrics.New(func() sql.DBStats { return sqlDB.Stats() }, dropped, eventQueue.Stats)

	// 队列同时交给 router（请求侧入队）和 deps（关闭时排空），
	// 两边持有的是同一个实例，所以 Close 一定能等到所有已入队闭包执行完。
	d := &deps{
		db:         dbConn,
		sqlDB:      sqlDB,
		logQueue:   logQueue,
		eventQueue: eventQueue,
		metrics:    m,
	}

	// 结构不对就快速失败；先把刚打开的连接池关掉，旧代码是直接 os.Exit 走人。
	if err := checkSchema(dbConn); err != nil {
		d.close(log)
		return nil, err
	}

	// 1. 默认空实现：没配 Redis 时缓存自动禁用
	var cacheStore cache.Store = cache.Noop{}
	// 2. 配了地址才尝试连接
	if cfg.RedisAddr != "" {
		r := cache.NewRedis(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
		pingCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		err := r.Ping(pingCtx)
		cancel()

		if err != nil {
			log.Warn("Redis 连接失败，详情缓存已禁用", "err", err)
			_ = r.Close()
		} else {
			cacheStore = r
		}
	}
	// 交给 deps 统一关闭；Noop 的 Close 也是 nil。
	d.cacheStore = cacheStore

	// 限流器只依赖配置，先于 repository/service 装配；
	// 后面交给 router 挂到公开路由组。
	if cfg.RateLimitEnabled {
		d.rateLimiter = middleware.NewRateLimiter(
			cfg.RateLimitRPS,
			cfg.RateLimitBurst,
			time.Duration(cfg.RateLimitIdleSeconds)*time.Second,
			cfg.RateLimitMaxEntries,
		)
	}
	// 上传按用户限流使用独立实例，与公开 IP 限流的桶互不影响。
	if cfg.UploadEnabled {
		d.uploadRateLimiter = middleware.NewRateLimiter(
			cfg.UploadRateRPS,
			cfg.UploadRateBurst,
			time.Duration(cfg.RateLimitIdleSeconds)*time.Second,
			cfg.RateLimitMaxEntries,
		)
	}

	healthHandler := handlers.NewHealthHandler(sqlDB)

	userRepo := repository.NewUserRepository(dbConn)
	verification := repository.NewVerificationRepository(dbConn)
	authSvc := service.NewAuthService(userRepo, cfg.JWTSecret, verification, cacheStore)
	authHandler := handlers.NewAuthHandler(authSvc)

	postRepo := repository.NewPostRepository(dbConn)
	postSvc := service.NewPostService(postRepo).
		WithCounter(counter.New()).
		WithCache(cacheStore).
		WithCacheTTL(time.Duration(cfg.CacheTTLSeconds) * time.Second).
		WithLogger(log)
	d.postSvc = postSvc
	postHandler := handlers.NewPostHandler(postSvc)

	// 点赞：独立的内存分片计数 + 定时批量落库。
	likeRepo := repository.NewLikeRepository(dbConn)
	likeSvc := service.NewLikeService(likeRepo)
	d.likeSvc = likeSvc
	likeHandler := handlers.NewLikeHandler(likeSvc)

	// 标签只读接口：数据由文章事务写入，这里只负责列表统计。
	tagRepo := repository.NewTagRepository(dbConn)
	tagSvc := service.NewTagService(tagRepo)
	tagHandler := handlers.NewTagHandler(tagSvc)

	ids, err := postRepo.ListPublishedIDs(context.Background())
	if err != nil {
		log.Warn("加载已发布文章 ID 失败，布隆过滤器降级", "error", err)
	} else {
		bf := bloom.New(uint(len(ids)), 0.01)
		for _, id := range ids {
			bf.Add(id)
		}
		postSvc.WithFilter(bf)
	}

	commentRepo := repository.NewCommentRepository(dbConn)
	commentSvc := service.NewCommentService(commentRepo, postRepo).
		WithEventSubmitter(eventQueue)
	commentHandler := handlers.NewCommentHandler(commentSvc)

	// 对象存储：upload_enabled=false 或 dev/test 未配置 R2 时注入 Disabled，
	// 上传接口据此返回 503；prod 配置缺失会在 storage.New 直接失败。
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
		d.close(log)
		return nil, fmt.Errorf("初始化对象存储失败: %w", err)
	}

	fileRepo := repository.NewFileRepository(dbConn)
	// 用户资料接口：读资料/改密共用 AuthService；改昵称+头像走 UserService。
	// 解绑头像、换头像都要删对象，所以 UserService 同样需要 store 和公共桶名；
	// logger 只用于记录旧头像清理失败（best-effort，不影响响应）。
	userSvc := service.NewUserService(userRepo, fileRepo, store, cfg.R2PublicBucket, cfg.R2PublicBaseURL).
		WithFileServiceEnabled(cfg.UploadEnabled).
		WithLogger(log)
	userHandler := handlers.NewUserHandler(authSvc, userSvc)
	fileSvc := service.NewFileService(fileRepo, store, service.FileServiceOptions{
		PrivateBucket:      cfg.R2PrivateBucket,
		PublicBucket:       cfg.R2PublicBucket,
		PublicBaseURL:      cfg.R2PublicBaseURL,
		PresignTTL:         cfg.UploadPresignTTL,
		PresignTTLVideo:    cfg.UploadPresignTTLVideo,
		PendingTTL:         cfg.UploadPendingTTL,
		FileURLTTL:         cfg.UploadFileURLTTL,
		SegmentURLTTL:      cfg.TranscodeSegmentURLTTL,
		MaxPendingPerUser:  cfg.UploadMaxPendingPerUser,
		UserQuotaBytes:     cfg.UploadUserQuotaBytes,
		AvatarMaxBytes:     cfg.UploadAvatarMaxBytes,
		ImageMaxBytes:      cfg.UploadImageMaxBytes,
		VideoMaxBytes:      cfg.UploadVideoMaxBytes,
		DocumentMaxBytes:   cfg.UploadDocumentMaxBytes,
		AvatarMaxDimension: cfg.UploadAvatarMaxDimension,
		ImageMaxDimension:  cfg.UploadImageMaxDimension,
	})
	uploadHandler := handlers.NewUploadHandler(fileSvc)

	// 上传关闭时没有 pending 行，也没有桶可删，不启动 janitor。
	if cfg.UploadEnabled {
		d.janitor = service.NewFileJanitor(fileRepo, store, cfg.R2PrivateBucket, log, 100)
	}

	routerOpts := []router.Option{
		router.WithLogger(log),
		router.WithEnv(cfg.Env),
		router.WithRequestTimeout(cfg.RequestTimeout),
		router.WithUploadTimeout(cfg.UploadRequestTimeout),
		// 队列经 router 传给 AccessLog：2xx/4xx 入队异步写，
		// 5xx（含 panic 转 500）仍由请求线程同步写，不经过队列。
		router.WithLogQueue(logQueue),
		router.WithTrustedProxies(cfg.TrustedProxyList()),
		router.WithSwagger(cfg.SwaggerEnabled),
		router.WithCORS(cfg.CORSAllowedOriginList()),
		router.WithMetrics(m),
	}
	// 限流只挂在公开读接口与登录/注册；受保护写接口不受影响。
	if d.rateLimiter != nil {
		routerOpts = append(routerOpts, router.WithRateLimiter(d.rateLimiter))
	}
	// 上传组按 user:<id> 限流，使用独立实例。
	if d.uploadRateLimiter != nil {
		routerOpts = append(routerOpts, router.WithUploadRateLimiter(d.uploadRateLimiter))
	}

	d.handler = router.New(
		router.Handlers{
			Auth:    authHandler,
			Post:    postHandler,
			Comment: commentHandler,
			Upload:  uploadHandler,
			Health:  healthHandler,
			User:    userHandler,
			Tag:     tagHandler,
			Like:    likeHandler,
		},
		dbConn,
		cfg.JWTSecret,
		routerOpts...,
	)

	return d, nil
}

// drainLogs 排空访问日志队列，可重复调用。
// 关闭顺序里它要排在浏览量 FlushAll 之前，所以从 close 里独立出来，
// 由 Run 在 HTTP Shutdown 之后、FlushAll 之前显式调用一次；close 里再调是幂等的。
func (d *deps) drainLogs(log *slog.Logger) {
	if d == nil || d.logQueue == nil {
		return
	}
	// Close 先 close(ch)，worker 把剩余闭包全部执行完才返回。
	// 必须在 HTTP Shutdown 之后调用：那时不再有新请求 Enqueue，
	// 既不会 send on closed channel，也不会丢掉最后一批日志。
	d.drainOnce.Do(func() {
		logDrainTimeout := 5 * time.Second
		if !d.logQueue.CloseTimeout(logDrainTimeout) {
			log.Warn("访问日志排空超时，剩余日志已丢弃", "dropped", d.logQueue.Dropped())
		}
	})
}

// closeEventQueue 关闭事件队列并最多等待 10 秒排空；超时取消 handler 并记录放弃数。
func (d *deps) closeEventQueue(log *slog.Logger) {
	if d == nil || d.eventQueue == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.eventQueue.Close(ctx); err != nil {
		log.Warn("事件队列关闭超时，未处理事件已放弃",
			"err", err, "abandoned", d.eventQueue.Stats().Abandoned)
	}
}

// close 的关闭顺序：先排空访问日志与事件队列，再关限流器、缓存，最后关底层连接池。
// GORM 句柄共用同一个池，不用单独关。
// 队列必须在 HTTP server 停止收新请求之后才关，否则会丢最后一批日志。
func (d *deps) close(log *slog.Logger) {
	if d == nil {
		return
	}
	d.drainLogs(log)
	d.closeEventQueue(log)
	if d.rateLimiter != nil {
		d.rateLimiter.Close()
	}
	if d.uploadRateLimiter != nil {
		d.uploadRateLimiter.Close()
	}
	if d.cacheStore != nil {
		if err := d.cacheStore.Close(); err != nil {
			log.Warn("关闭缓存失败", "err", err)
		}
	}
	if d.sqlDB == nil {
		return
	}
	if err := d.sqlDB.Close(); err != nil {
		log.Warn("关闭数据库连接池失败", "err", err)
	}
}
