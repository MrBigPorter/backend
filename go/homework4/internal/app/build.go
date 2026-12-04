package app

import (
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"blog/config"
	"blog/db"
	"blog/handlers"
	"blog/pkg/counter"
	"blog/pkg/logqueue"
	"blog/repository"
	"blog/router"
	"blog/service"

	"gorm.io/gorm"
)

// deps 是启动后要一直持有的东西：Run 用它起服务、关库。
type deps struct {
	db       *gorm.DB
	sqlDB    *sql.DB
	handler  http.Handler
	logQueue *logqueue.Queue // 访问日志异步队列；nil 表示同步写
	postSvc  *service.PostService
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

	// 队列同时交给 router（请求侧入队）和 deps（关闭时排空），
	// 两边持有的是同一个实例，所以 Close 一定能等到所有已入队闭包执行完。
	d := &deps{db: dbConn, sqlDB: sqlDB, logQueue: logQueue}

	// 结构不对就快速失败；先把刚打开的连接池关掉，旧代码是直接 os.Exit 走人。
	if err := checkSchema(dbConn); err != nil {
		d.close(log)
		return nil, err
	}

	healthHandler := handlers.NewHealthHandler(sqlDB)

	userRepo := repository.NewUserRepository(dbConn)
	authSvc := service.NewAuthService(userRepo, cfg.JWTSecret)
	authHandler := handlers.NewAuthHandler(authSvc)

	postRepo := repository.NewPostRepository(dbConn)
	postSvc := service.NewPostService(postRepo).WithCounter(counter.New())
	d.postSvc = postSvc
	postHandler := handlers.NewPostHandler(postSvc)

	commentRepo := repository.NewCommentRepository(dbConn)
	commentSvc := service.NewCommentService(commentRepo, postRepo)
	commentHandler := handlers.NewCommentHandler(commentSvc)

	d.handler = router.New(
		router.Handlers{
			Auth:    authHandler,
			Post:    postHandler,
			Comment: commentHandler,
			Health:  healthHandler,
		},
		dbConn,
		cfg.JWTSecret,
		router.WithLogger(log),
		router.WithEnv(cfg.Env),
		router.WithRequestTimeout(cfg.RequestTimeout),
		// 队列经 router 传给 AccessLog：2xx/4xx 入队异步写，
		// 5xx（含 panic 转 500）仍由请求线程同步写，不经过队列。
		router.WithLogQueue(logQueue),
	)

	return d, nil
}

// close 先排空访问日志队列，再关底层连接池；GORM 句柄共用同一个池，不用单独关。
// 队列必须在 HTTP server 停止收新请求之后才关，否则会丢最后一批日志。
func (d *deps) close(log *slog.Logger) {
	if d == nil {
		return
	}
	if d.logQueue != nil {
		// Close 先 close(ch)，worker 把剩余闭包全部执行完才返回。
		// 必须在 HTTP Shutdown 之后调用：那时不再有新请求 Enqueue，
		// 既不会 send on closed channel，也不会丢掉最后一批日志。
		logDrainTimeout := 5 * time.Second
		if !d.logQueue.CloseTimeout(logDrainTimeout) {
			log.Warn("访问日志排空超时，剩余日志已丢弃", "dropped", d.logQueue.Dropped())
		}
	}
	if d.sqlDB == nil {
		return
	}
	if err := d.sqlDB.Close(); err != nil {
		log.Warn("关闭数据库连接池失败", "err", err)
	}
}
