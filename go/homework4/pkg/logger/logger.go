// Package logger 封装标准库 log/slog，给整个项目提供同一套日志配置。
//
// 一次请求里的日志是这样串起来的：
//
//	main:    logger.New(...)                          → 全局 appLog
//	中间件:  reqLog := appLog.With("request_id", id)  → 每个请求一个 logger
//	         ctx = logger.WithContext(ctx, reqLog)    → 放进请求的 context
//	handler: logger.FromContext(c.Request.Context())  → 取回来打日志
//
// 这样同一次请求的所有日志都会自动带上同一个 request_id。
package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

// ParseFormat 把配置字符串转成 New 认识的格式，只接受 text 和 json。
// 大小写不敏感；非法值返回错误，由 main 决定是否退出。
func ParseFormat(s string) (string, error) {
	format := strings.ToLower(s)
	switch format {
	case "text", "json":
		return format, nil
	default:
		return "", fmt.Errorf("不支持的日志格式 %q", s)
	}
}

// ParseLevel 把配置字符串转成 slog 的级别。
// 级别决定哪些日志会被输出：低于该级别的日志会被直接丢弃。
// 例如设为 warn，则 info 和 debug 都不输出。
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		// 返回 Info 只是给调用方一个安全默认值；调用方应检查 error。
		return slog.LevelInfo, fmt.Errorf("不支持的日志级别 %q", s)
	}
}

// Options 是创建 logger 的配置。
type Options struct {
	Level  slog.Level
	Format string    // "text"（本地可读）或 "json"（线上采集）
	Writer io.Writer // 日志输出目标，默认 os.Stdout
}

// New 根据配置创建 logger。
//
// slog 由两部分组成：
//   - handler：负责输出格式（text/json）和级别过滤；
//   - logger：对外提供 Info/Warn/Error 等方法，内部调用 handler。
func New(opts Options) (*slog.Logger, error) {
	writer := opts.Writer
	if writer == nil {
		// 默认写 stdout：容器和日志采集器都从这里读。
		writer = os.Stdout
	}

	// Level 挂在 HandlerOptions 上，低于该级别的日志不会进 writer。
	handlerOpts := &slog.HandlerOptions{Level: opts.Level}

	switch opts.Format {
	case "text":
		return slog.New(slog.NewTextHandler(writer, handlerOpts)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(writer, handlerOpts)), nil
	default:
		return nil, fmt.Errorf("不支持的日志格式 %q", opts.Format)
	}
}

// ctxKey 是包内私有类型，避免与其它包使用同名字符串键冲突。
type ctxKey struct{}

// WithContext 把 logger 存进 context。
// context 可以理解成随请求传递的“袋子”，后续 handler 能从里面取东西。
func WithContext(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// FromContext 从 context 取 logger；取不到时回退到全局默认 logger。
// 回退是为了让没经过中间件的代码（或零散测试）也能正常打日志。
func FromContext(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// FromContextIfPresent 只在 context 里确实存了 logger 时返回，否则返回 nil。
// FromContext 的回退会掩盖「请求有没有带 logger」，需要区分时用这个。
func FromContextIfPresent(ctx context.Context) *slog.Logger {
	l, _ := ctx.Value(ctxKey{}).(*slog.Logger)
	return l
}

// Discard 返回一个什么也不输出的 logger，测试里用它避免日志刷屏。
func Discard() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
