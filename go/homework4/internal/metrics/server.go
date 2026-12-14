package metrics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// Server 是 API 与 worker 共用的指标 HTTP server 生命周期：
// 只提供 GET /metrics，监听失败直接返回错误，Shutdown 不阻塞进程退出。
type Server struct {
	srv  *http.Server
	done chan struct{}

	mu       sync.Mutex
	serveErr error
}

// StartServer 监听 bind 并在后台 Serve /metrics。
func StartServer(bind string, handler http.Handler, log *slog.Logger) (*Server, error) {
	if log == nil {
		log = slog.Default()
	}
	mux := http.NewServeMux()
	// 只暴露 GET /metrics；其它路径和方法由 ServeMux 返回 404/405。
	mux.Handle("GET /metrics", handler)

	srv := &http.Server{
		Addr:              bind,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return nil, fmt.Errorf("监听指标地址 %s 失败: %w", bind, err)
	}

	s := &Server{srv: srv, done: make(chan struct{})}
	log.Info("指标服务启动", "addr", ln.Addr().String())
	go func() {
		err := srv.Serve(ln)
		s.mu.Lock()
		s.serveErr = err
		s.mu.Unlock()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 运行期异常退出只记日志，不影响主服务继续运行。
			log.Error("指标服务异常退出", "err", err)
		}
		close(s.done)
	}()
	return s, nil
}

// StartServerIfEnabled 是指标服务的总开关：关闭时直接返回 nil，不监听任何端口。
func StartServerIfEnabled(enabled bool, bind string, handler http.Handler, log *slog.Logger) (*Server, error) {
	if !enabled {
		return nil, nil
	}
	return StartServer(bind, handler, log)
}

// ServeErr 返回 Serve goroutine 的最终结果；应在 Shutdown 后调用。
func (s *Server) ServeErr() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.serveErr
}

// Shutdown 关闭指标 server 并等待 Serve goroutine 退出。
// 关闭超时只记日志并强制 Close，不阻塞进程退出。nil 接收者安全。
func (s *Server) Shutdown(timeout time.Duration, log *slog.Logger) {
	if s == nil {
		return
	}
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := s.srv.Shutdown(ctx); err != nil {
		log.Warn("指标服务优雅关闭超时", "err", err)
		_ = s.srv.Close()
	}
	<-s.done
}
