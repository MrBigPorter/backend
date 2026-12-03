package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const (
	readHeaderTimeout      = 5 * time.Second  // 防 Slowloris：头没读完就挂着
	readTimeout            = 10 * time.Second // 整个请求（含 body）读完的上限
	writeTimeout           = 15 * time.Second // 从读完请求到写完响应的上限
	idleTimeout            = 60 * time.Second // keep-alive 空闲连接
	defaultShutdownTimeout = 10 * time.Second // 等在途请求的上限
)

func newServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}
}

// serve 在 ln 上跑 HTTP，直到 ctx 被取消或 Serve 自己出错。
// 它只管 HTTP 生命周期，不关数据库；关库由 Run 在 serve 返回后做。
func serve(ctx context.Context, srv *http.Server, ln net.Listener, log *slog.Logger, timeout time.Duration) error {
	serveErr := make(chan error, 1) // 容量 1：主流程不读时 goroutine 也不会卡住
	go func() {
		serveErr <- srv.Serve(ln)
	}()

	select {
	case err := <-serveErr:
		// 没收到退出信号就退出了：要么 ErrServerClosed（正常），要么真错误。
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		log.Error("server 异常退出", "err", err)
		return err
	case <-ctx.Done():
		log.Info("收到退出信号，开始优雅关闭")
	}

	// 必须新建 ctx：信号 ctx 已经取消，拿它做超时会立即超时。
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		// 保持原行为：关闭超时只记录，不改变退出码。
		log.Error("优雅关闭超时，强制退出", "err", err)
	}

	// Shutdown 关闭监听后 Serve 会返回 ErrServerClosed；取回结果给 goroutine 收尾。
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server 异常退出", "err", err)
	}
	return nil
}
