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
	"fmt"
	"log/slog"
	"os"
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
		},
		dbConn,
		cfg.JWTSecret,
		router.WithLogger(appLog),
		router.WithEnv(cfg.Env),
	)

	// 5. 启动 HTTP 服务（r.Run 内部阻塞）。
	//    优雅关闭尚未实现，见 tasks 8.1；当前收到 SIGTERM 会直接结束进程。
	if err := r.Run(fmt.Sprintf(":%d", cfg.Port)); err != nil {
		appLog.Error("server 退出", "err", err)
		os.Exit(1)
	}
}
