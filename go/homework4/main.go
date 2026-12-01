package main

import (
	"blog/config"
	"blog/db"
	"blog/handlers"
	"blog/models"
	"blog/router"
	"blog/service"
	"fmt"
	"log"
)

// main 是整个程序的组装根（composition root）。
// 只做三件事：读配置、创建对象、按依赖顺序把它们串起来。
// 业务逻辑不写在这里，写进 service；HTTP 细节写进 handler。
func main() {
	// 1. 读配置：数据库地址、端口、JWT 密钥。
	//    用 Fatalf 而不是 panic：启动阶段失败直接退出，日志里能看到原因。
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	// 2. 连库：返回 *gorm.DB，内部带连接池，整个进程共用这一份。
	dbConn, err := db.New(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("连接数据库失败: %v", err)
	}

	// 3. 表结构由迁移管理，启动时只做检查：没迁移就快速失败。
	if !dbConn.Migrator().HasTable(&models.Comment{}) {
		log.Fatal("数据库未迁移：请先执行 make migrate-up")
	}

	// 4. 装配：db → service → handler → router。
	//    每一层都通过构造函数接收上一层的依赖，自己不负责创建。
	//    这样测试时可以传入测试库，生产传入真实连接。
	//登陆注册模块
	authSvc := service.NewAuthService(dbConn, cfg.JWTSecret)
	authHandler := handlers.NewAuthHandler(authSvc)
	//文章模块
	postSvc := service.NewPostService(dbConn)
	postHandler := handlers.NewPostHandler(postSvc)

	//评论模块
	commentSvc := service.NewCommentService(dbConn)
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
	)

	// 5. 启动 HTTP 服务。
	//    r.Run 内部阻塞，直到进程被 Ctrl+C 或 SIGTERM 终止；
	//    优雅关闭在迭代 1 用 http.Server + Shutdown 实现。
	if err := r.Run(fmt.Sprintf(":%d", cfg.Port)); err != nil {
		log.Fatalf("server: %v", err)
	}
}
