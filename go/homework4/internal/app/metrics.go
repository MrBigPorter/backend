package app

import (
	"log/slog"
	"time"

	"blog/config"
	"blog/internal/metrics"
)

// metricsServer 保留给 app 包内测试与调用方使用；实现来自共享包 internal/metrics。
type metricsServer = metrics.Server

// startMetricsIfEnabled 是指标服务的总开关：关闭时直接返回 nil，不监听任何端口。
func startMetricsIfEnabled(cfg *config.Config, m *metrics.Metrics, log *slog.Logger) (*metricsServer, error) {
	return metrics.StartServerIfEnabled(cfg.MetricsEnabled, cfg.MetricsBind, m.Handler(), log)
}

// startMetricsServer 监听 cfg.MetricsBind 并在后台 Serve。
// 监听失败直接返回 error，由 Run 让进程启动失败，不静默降级。
func startMetricsServer(cfg *config.Config, m *metrics.Metrics, log *slog.Logger) (*metricsServer, error) {
	return metrics.StartServer(cfg.MetricsBind, m.Handler(), log)
}

// 编译期兜底：确保共享 Server 满足 app 的关闭语义。
var _ = func(s *metricsServer, timeout time.Duration, log *slog.Logger) { s.Shutdown(timeout, log) }
