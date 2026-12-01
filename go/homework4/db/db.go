package db

import (
	"fmt"
	"log/slog"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Option 配置数据库连接。
type Option func(*options)

type options struct {
	slogLogger *slog.Logger
	logLevel   gormlogger.LogLevel
}

// WithSlogLogger 让 GORM 的 SQL 日志走应用统一的 slog。
// 不传时 GORM 日志静默，测试不会输出 SQL 噪音。
func WithSlogLogger(l *slog.Logger, level slog.Level) Option {
	return func(o *options) {
		o.slogLogger = l
		o.logLevel = toGormLevel(level)
	}
}

// toGormLevel 把 slog 级别映射到 GORM 的级别（GORM 没有 Debug）。
func toGormLevel(level slog.Level) gormlogger.LogLevel {
	switch {
	case level >= slog.LevelError:
		return gormlogger.Error
	case level >= slog.LevelWarn:
		return gormlogger.Warn
	default:
		return gormlogger.Info
	}
}

func New(databaseURL string, opts ...Option) (*gorm.DB, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	// 默认静默；只有 main 显式传入 logger 才输出 SQL。
	gormLog := gormlogger.Discard
	if o.slogLogger != nil {
		gormLog = gormlogger.NewSlogLogger(o.slogLogger.With("component", "gorm"), gormlogger.Config{
			SlowThreshold:             200 * time.Millisecond, // 超过 200ms 记慢查询
			LogLevel:                  o.logLevel,
			IgnoreRecordNotFoundError: true, // First 查不到是正常流程，不算错误
			ParameterizedQueries:      true, // 只打 $1，不打真实参数值
		})
	}

	conn, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{Logger: gormLog})
	if err != nil {
		//fmt.Errorf 按格式拼字符串，然后包装成 error 返回
		return nil, fmt.Errorf("connect db: %w", err)
	}
	return conn, nil
}
