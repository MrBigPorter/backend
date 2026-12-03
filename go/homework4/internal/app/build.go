package app

import (
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"

	"blog/config"
	"blog/db"
	"blog/handlers"
	"blog/repository"
	"blog/router"
	"blog/service"

	"gorm.io/gorm"
)

// deps 是启动后要一直持有的东西：Run 用它起服务、关库。
type deps struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	handler http.Handler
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

	d := &deps{db: dbConn, sqlDB: sqlDB}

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
	postSvc := service.NewPostService(postRepo)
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
	)

	return d, nil
}

// close 只关底层连接池；GORM 句柄共用同一个池，不用单独关。
func (d *deps) close(log *slog.Logger) {
	if d == nil || d.sqlDB == nil {
		return
	}
	if err := d.sqlDB.Close(); err != nil {
		log.Warn("关闭数据库连接池失败", "err", err)
	}
}
