package db

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"blog/pkg/logger"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// Option 配置数据库连接。
type Option func(*options)

// PoolConfig 是底层 database/sql 连接池参数。
type PoolConfig struct {
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
}
type options struct {
	slogLogger *slog.Logger
	logLevel   gormlogger.LogLevel
	pool       *PoolConfig
}

// ctxLogger 是 GORM logger.Interface 的一层包装，只为一件事：
// 让 SQL 日志能在「每个请求」用上带 request_id 的 logger。
//
// 为什么必须包装：gormlogger.NewSlogLogger(全局logger, cfg) 在 gorm.Open 时
// 只创建一次，logger 从此焊死；而 request_id 每个请求都不同，只能从 ctx 里取。
// GORM 每执行一条 SQL 都会调用 Logger.Trace(ctx, ...)，ctx 是唯一随请求变化的
// 入口，所以我们在这层收下 ctx，再决定用哪个 logger。
//
// 一条 SQL 的调用链：
//
//	repository: db.WithContext(ctx).First(...)   // ctx 记进 stmt.Context
//	GORM callbacks.go: db.Logger.Trace(stmt.Context, ...)
//	ctxLogger.Trace                              // 本文件
//	→ NewSlogLogger(请求logger).Trace 或 base.Trace
//
// 方法分工：Interface 要求的 5 个方法都必须实现，但只有 Trace 是新逻辑，
// 其余原样转发；ParamsFilter 是另一个可选接口，见下面的注释。
type ctxLogger struct {
	// base 是兜底实现，一般是 NewSlogLogger 返回的 *slogLogger，
	// 也就是改造前 GORM 直接用的那个全局 logger。
	base gormlogger.Interface
	// cfg 用于「按请求 logger 重建 SlogLogger」：base 不暴露自己的 Config，
	// 所以构造时存一份，保证重建后的慢查询阈值、日志级别和原来一致。
	cfg gormlogger.Config
}

// LogMode 在 GORM 调整日志级别时被调用（Silent/Error/Warn/Info）。
// 注意返回值必须是新的 ctxLogger：如果直接 return l.base，包装就被丢掉，
// 之后的 Trace 不再从 ctx 取 logger，request_id 也没了。
// 值接收者让这里改的是副本，不会影响其它请求正在用的那份。
func (l ctxLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	l.base = l.base.LogMode(level)
	l.cfg.LogLevel = level
	return l
}

// Info/Warn/Error 只有业务代码手动调用 GORM logger 时才会触发；
// SQL 日志全部走 Trace，不经过这里。转发给 base 即可，行为与改造前一致。
func (l ctxLogger) Info(ctx context.Context, msg string, data ...any) { l.base.Info(ctx, msg, data...) }
func (l ctxLogger) Warn(ctx context.Context, msg string, data ...any) { l.base.Warn(ctx, msg, data...) }
func (l ctxLogger) Error(ctx context.Context, msg string, data ...any) {
	l.base.Error(ctx, msg, data...)
}

// ParamsFilter 不在 gormlogger.Interface 里，而是 gorm.ParamsFilter 这个可选接口。
// GORM 在 callbacks.go 用类型断言找它：
//   - 找到 → 保留 $1 占位符，日志只有 SQL 模板；
//   - 找不到 → 用 Dialector.Explain 把真实参数值拼进 SQL，日志就泄露了参数。
//
// 所以包装层必须转发；base（*slogLogger）的配置里 ParameterizedQueries=true，
// 它返回 (sql, nil)，即「参数不要给我」。
func (l ctxLogger) ParamsFilter(ctx context.Context, sql string, params ...any) (string, []any) {
	if f, ok := l.base.(gorm.ParamsFilter); ok {
		return f.ParamsFilter(ctx, sql, params...)
	}
	return sql, params
}

// Trace 由 GORM 在每条 SQL 执行完后调用，参数含义：
//
//	ctx   —— stmt.Context，即调用方 db.WithContext(ctx) 存进去的请求 context
//	begin —— SQL 开始执行的时间，用来算耗时
//	fc    —— 惰性获取 SQL 文本和影响行数；日志级别不够时不会被调用
//	err   —— 执行结果，nil 表示成功
//
// 分两种情况：
//  1. ctx 里有请求 logger（AccessLog 中间件放进去的）→ 用它重建一个 SlogLogger，
//     日志自动带 request_id；
//  2. 没有（后台任务、测试、或者调用方忘了 WithContext）→ 回退 base，
//     走全局 logger，和改造前完全一样。
//
// emailPattern 匹配 SQL 日志里出现的邮箱。
var emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// bcryptPattern 匹配 bcrypt 哈希（$2a$/$2b$/$2y$ + cost + 53 位）。
var bcryptPattern = regexp.MustCompile(`\$2[aby]\$\d{2}\$[./A-Za-z0-9]{53}`)

// redactSQL 只处理日志文本，不碰真正执行的 SQL：
//   - 邮箱本地部分换成「首字符 + ***」，域名保留；
//   - bcrypt 哈希保留算法和 cost 前缀，其余掩掉。
//
// 背景：GORM 的 Row() 路径（Raw(...).Scan）会把拼好参数的 SQL 直接交给
// Trace，绕过 ParamsFilter，所以密码哈希、收件邮箱会出现在日志里。
func redactSQL(sql string) string {
	sql = emailPattern.ReplaceAllStringFunc(sql, func(email string) string {
		at := strings.IndexByte(email, '@')
		if at <= 0 {
			return "***"
		}
		return email[:1] + "***" + email[at:]
	})
	return bcryptPattern.ReplaceAllStringFunc(sql, func(hash string) string {
		// 前 7 位是 $2a$10$ 这类算法+cost 前缀，保留便于排障。
		return hash[:7] + "***"
	})
}

func (l ctxLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	// Row() 路径的 fc 返回的是已拼好参数的 SQL；两个分支都走这一份脱敏。
	redacted := func() (string, int64) {
		sql, rows := fc()
		return redactSQL(sql), rows
	}

	if req := logger.FromContextIfPresent(ctx); req != nil {
		gormlogger.NewSlogLogger(req.With("component", "gorm"), l.cfg).
			Trace(ctx, begin, redacted, err) // 带 request_id 的那份
		return
	}
	l.base.Trace(ctx, begin, redacted, err) // 没有请求上下文，走兜底
}

// 编译期检查：只要签名和 gormlogger.Interface 对不上，这里就报错，
// 不用等到 gorm.Open 才发现。
var _ gormlogger.Interface = ctxLogger{}

// WithSlogLogger 让 GORM 的 SQL 日志走应用统一的 slog。
// 不传时 GORM 日志静默，测试不会输出 SQL 噪音。
func WithSlogLogger(l *slog.Logger, level slog.Level) Option {
	return func(o *options) {
		o.slogLogger = l
		o.logLevel = toGormLevel(level)
	}
}

// WithPool 设置连接池上限；不传则保持 database/sql 默认值。
func WithPool(p PoolConfig) Option {
	return func(o *options) { o.pool = &p }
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

	// 只有 main 显式传入 logger 才输出 SQL；否则默认静默（测试不会有 SQL 噪音）。
	//
	// cfg 只建一份，base 和 ctxLogger 共用：
	//   base      = GORM 官方 slog 实现，负责真正的格式化（耗时、SQL、行数、慢查询判断）
	//   ctxLogger = 包装层，Trace 时把 logger 换成「当前请求的那份」
	cfg := gormlogger.Config{
		SlowThreshold:             200 * time.Millisecond, // 超过 200ms 记慢查询
		LogLevel:                  o.logLevel,
		IgnoreRecordNotFoundError: true, // First 查不到是正常流程，不算错误
		ParameterizedQueries:      true, // 只打 $1，不打真实参数值
	}

	var gormLog gormlogger.Interface = gormlogger.Discard
	if o.slogLogger != nil {
		base := gormlogger.NewSlogLogger(o.slogLogger.With("component", "gorm"), cfg)
		gormLog = ctxLogger{base: base, cfg: cfg}
	}

	conn, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{Logger: gormLog})
	if err != nil {
		//fmt.Errorf 按格式拼字符串，然后包装成 error 返回
		return nil, fmt.Errorf("connect db: %w", err)
	}
	if o.pool != nil {
		sqlDB, err := conn.DB()
		if err != nil {
			return nil, fmt.Errorf("get sql db: %w", err)
		}
		sqlDB.SetMaxOpenConns(o.pool.MaxOpenConns)
		sqlDB.SetMaxIdleConns(o.pool.MaxIdleConns)
		sqlDB.SetConnMaxLifetime(o.pool.ConnMaxLifetime)
		sqlDB.SetConnMaxIdleTime(o.pool.ConnMaxIdleTime)
	}
	return conn, nil
}
