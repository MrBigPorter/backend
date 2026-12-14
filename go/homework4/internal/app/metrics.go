package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"blog/config"
	"blog/internal/metrics"
)

// metricsServer 封装独立指标 server：只提供 GET /metrics。
type metricsServer struct {
	srv      *http.Server
	serveErr error
	done     chan struct{}
}

// startMetricsIfEnabled 是指标服务的总开关：关闭时直接返回 nil，不监听任何端口。
func startMetricsIfEnabled(cfg *config.Config, m *metrics.Metrics, log *slog.Logger) (*metricsServer, error) {
	if !cfg.MetricsEnabled {
		return nil, nil
	}
	return startMetricsServer(cfg, m, log)
}

// startMetricsServer 监听 cfg.MetricsBind 并在后台 Serve。
// 监听失败直接返回 error，由 Run 让进程启动失败，不静默降级。
func startMetricsServer(cfg *config.Config, m *metrics.Metrics, log *slog.Logger) (*metricsServer, error) {
	mux := http.NewServeMux()
	// 只暴露 GET /metrics；其它路径和方法由 ServeMux 返回 404/405。
	mux.Handle("GET /metrics", m.Handler())

	srv := newServer(cfg.MetricsBind, mux)
	ln, err := net.Listen("tcp", cfg.MetricsBind)
	if err != nil {
		return nil, fmt.Errorf("监听指标地址 %s 失败: %w", cfg.MetricsBind, err)
	}

	ms := &metricsServer{srv: srv, done: make(chan struct{})}
	log.Info("指标服务启动", "addr", ln.Addr().String())
	go func() {
		err := srv.Serve(ln)
		ms.serveErr = err
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			// 运行期异常退出只记日志，不影响主服务继续处理请求。
			log.Error("指标服务异常退出", "err", err)
		}
		close(ms.done)
	}()
	return ms, nil
}

// Shutdown 关闭指标 server 并等待 Serve goroutine 退出。
// 关闭超时只记日志并强制 Close，不阻塞进程退出。nil 接收者安全。
func (ms *metricsServer) Shutdown(timeout time.Duration, log *slog.Logger) {
	if ms == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := ms.srv.Shutdown(ctx); err != nil {
		log.Warn("指标服务优雅关闭超时", "err", err)
		_ = ms.srv.Close()
	}
	<-ms.done
}
