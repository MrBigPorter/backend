package main

import (
	"blog/config"
	"blog/db"
	"blog/handlers"
	"blog/models"
	"blog/pkg/logger"
	"blog/repository"
	"blog/router"
	"blog/service"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// main 是整个程序的组装根（composition root）。
// 只做三件事：读配置、创建对象、按依赖顺序把它们串起来。
// 业务逻辑不写在这里，写进 service；HTTP 细节写进 handler。
func main() {
	// 1. 读配置：数据库地址、端口、JWT 密钥、日志级别与格式。
	//    logger 还没建好，配置错误只能先写 stderr。
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	// 1.1 初始化全局日志：解析失败直接退出，避免带着错误配置上线。
	level, err := logger.ParseLevel(cfg.LogLevel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析 LOG_LEVEL 失败: %v\n", err)
		os.Exit(1)
	}
	format, err := logger.ParseFormat(cfg.LogFormat)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析 LOG_FORMAT 失败: %v\n", err)
		os.Exit(1)
	}
	appLog, err := logger.New(logger.Options{Level: level, Format: format})
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化日志失败: %v\n", err)
		os.Exit(1)
	}
	slog.SetDefault(appLog)

	// 2. 连库：返回 *gorm.DB，内部带连接池，整个进程共用这一份。
	dbConn, err := db.New(cfg.DatabaseURL, db.WithSlogLogger(appLog, level))
	if err != nil {
		appLog.Error("连接数据库失败", "err", err)
		os.Exit(1)
	}

	// 3. 表结构由迁移管理，启动时只做检查：没迁移就快速失败。
	if !dbConn.Migrator().HasTable(&models.Comment{}) {
		appLog.Error("数据库未迁移：请先执行 make migrate-up")
		os.Exit(1)
	}

	// 4. 装配：db → service → handler → router。
	//    每一层都通过构造函数接收上一层的依赖，自己不负责创建。
	//    这样测试时可以传入测试库，生产传入真实连接。
	//健康检查：只需要底层唯一连接池
	sqlDB, err := dbConn.DB()
	if err != nil {
		appLog.Error("获取底层 sql.DB 失败", "err", err)
		os.Exit(1)
	}
	healthHandler := handlers.NewHealthHandler(sqlDB)

	//登陆注册模块
	userRepo := repository.NewUserRepository(dbConn)
	authSvc := service.NewAuthService(userRepo, cfg.JWTSecret)
	authHandler := handlers.NewAuthHandler(authSvc)
	//文章模块
	postRepo := repository.NewPostRepository(dbConn)
	postSvc := service.NewPostService(postRepo)
	postHandler := handlers.NewPostHandler(postSvc)

	//评论模块
	commentRepo := repository.NewCommentRepository(dbConn)
	commentSvc := service.NewCommentService(commentRepo, postRepo)
	commentHandler := handlers.NewCommentHandler(commentSvc)

	//连接handler
	r := router.New(
		router.Handlers{
			Auth:    authHandler,
			Post:    postHandler,
			Comment: commentHandler,
			Health:  healthHandler,
		},
		dbConn,
		cfg.JWTSecret,
		router.WithLogger(appLog),
		router.WithEnv(cfg.Env),
	)
	// 5. 启动 HTTP 服务：四个超时 + SIGTERM 优雅关闭。
	//
	// 用理发店打烊理解优雅关闭：
	//   没有优雅关闭 = 老板接到「马上关门」的电话，当场拉闸走人，
	//   正在剪头发的客人顶着一半头发被赶走（Broken pipe，退出码 143）。
	//   优雅关闭 = 门口挂「今日已满」（停止接新请求）→ 手上客人剪完
	//   （等在途请求）→ 最多等 10 秒（Shutdown 超时）→ 关灯关水锁门
	//   （关数据库连接池）→ 正常打烊（退出码 0）。
	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,  // 防 Slowloris：头没读完就挂着
		ReadTimeout:       10 * time.Second, // 整个请求（含 body）读完的上限
		WriteTimeout:      15 * time.Second, // 从读完请求到写完响应的上限
		IdleTimeout:       60 * time.Second, // keep-alive 空闲连接
	}
	// 收到 SIGINT（Ctrl+C）或 SIGTERM（docker stop / kill）时 ctx 被取消。
	//signal.NotifyContext：让运行时收到 SIGTERM 时不直接杀进程，改成取消 ctx
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// ListenAndServe 会阻塞，必须放 goroutine；错误通过 channel 交回主流程。
	serveErr := make(chan error, 1)
	//让服务器在后台跑，主流程空出来去 select 等通知
	go func() {
		appLog.Info("服务器启动", "addr", srv.Addr)
		// 服务员站门口接客
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err = <-serveErr:
		// 端口被占等启动失败：直接退出，没有在途请求需要等。
		if !errors.Is(err, http.ErrServerClosed) {
			appLog.Error("server 异常退出", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		appLog.Info("收到退出信号，开始优雅关闭")
	}

	// 停止接收新请求，最多等 10 秒让在途请求完成。
	// 这里必须新建 ctx：信号 ctx 已经取消了，拿它做超时会立即超时。
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		appLog.Error("优雅关闭超时，强制退出", "err", err)
	}
	// Shutdown 返回后才关连接池：在途请求此时已经结束，不会拿不到 DB。
	if err := sqlDB.Close(); err != nil {
		appLog.Warn("关闭数据库连接池失败", "err", err)
	}
	appLog.Info("server 已退出")
}
