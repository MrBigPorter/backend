package workerobs

import (
	"context"
	"log/slog"
	"time"
)

const (
	// HeartbeatInterval 更新心跳时间戳的周期。
	HeartbeatInterval = 15 * time.Second
	// HeartbeatLogInterval 输出 heartbeat Info 日志的周期。
	HeartbeatLogInterval = 5 * time.Minute
)

// Heartbeat 定期更新 worker_heartbeat_timestamp_seconds 并输出心跳日志。
type Heartbeat struct {
	Metrics        *Metrics
	Log            *slog.Logger
	UpdateInterval time.Duration
	LogInterval    time.Duration
	Start          time.Time
	Now            func() time.Time
}

// NewHeartbeat 创建共享心跳循环；间隔 <= 0 时使用默认值。
func NewHeartbeat(m *Metrics, log *slog.Logger, updateEvery, logEvery time.Duration) *Heartbeat {
	if updateEvery <= 0 {
		updateEvery = HeartbeatInterval
	}
	if logEvery <= 0 {
		logEvery = HeartbeatLogInterval
	}
	if log == nil {
		log = slog.Default()
	}
	return &Heartbeat{
		Metrics:        m,
		Log:            log,
		UpdateInterval: updateEvery,
		LogInterval:    logEvery,
		Now:            time.Now,
	}
}

// Run 持续到 ctx 取消；启动时立即写入一次心跳时间戳。
func (h *Heartbeat) Run(ctx context.Context) {
	if h == nil || h.Metrics == nil {
		return
	}
	now := h.Now
	if now == nil {
		now = time.Now
	}
	if h.Start.IsZero() {
		h.Start = now()
	}
	updateTicker := time.NewTicker(h.UpdateInterval)
	defer updateTicker.Stop()
	logTicker := time.NewTicker(h.LogInterval)
	defer logTicker.Stop()

	h.Metrics.SetHeartbeat(now().Unix())
	for {
		select {
		case <-ctx.Done():
			return
		case <-updateTicker.C:
			h.Metrics.SetHeartbeat(now().Unix())
		case <-logTicker.C:
			h.Log.Info("heartbeat", "uptime", now().Sub(h.Start))
		}
	}
}
