package app

import (
	"blog/config"
	"blog/pkg/logger"
	"context"
	"fmt"
	"log/slog"
	"net"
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

	srv := newServer(fmt.Sprintf(":%d", cfg.Port), d.handler)

	// 先打日志再监听：端口被占用时也能看到这条。
	appLog.Info("服务器启动", "addr", srv.Addr)
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", srv.Addr, err)
	}

	if err := serve(ctx, srv, ln, appLog, defaultShutdownTimeout); err != nil {
		return err
	}

	// 未来的收尾区：迭代 2 的日志 drain、浏览量 FlushAll，
	// 迭代 3 的 cache/limiter 关闭，都插在这里、d.close 之前。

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
