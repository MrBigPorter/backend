package workerobs

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"blog/internal/metrics"
)

const defaultRuntimeShutdownTimeout = 5 * time.Second

// RuntimeOptions 描述 worker 启动观测栈所需的配置。
type RuntimeOptions struct {
	Enabled         bool
	Bind            string
	Log             *slog.Logger
	PoolStats       func() sql.DBStats
	HeartbeatUpdate time.Duration
	HeartbeatLog    time.Duration
	Clock           func() time.Time
	NewSampler      func(*Metrics) (*BacklogSampler, error)
	ShutdownTimeout time.Duration
}

// Runtime 组合指标 HTTP server、心跳与积压采样循环，供 worker 统一启动/关闭。
type Runtime struct {
	Metrics *Metrics

	server  *metrics.Server
	log     *slog.Logger
	timeout time.Duration

	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

// StartRuntime 启动观测栈。指标监听失败或采样器构造失败时返回错误，不留下后台 goroutine。
func StartRuntime(opts RuntimeOptions) (*Runtime, error) {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	timeout := opts.ShutdownTimeout
	if timeout <= 0 {
		timeout = defaultRuntimeShutdownTimeout
	}

	m := New(opts.PoolStats)
	server, err := metrics.StartServerIfEnabled(opts.Enabled, opts.Bind, m.Handler(), log)
	if err != nil {
		return nil, err
	}

	var sampler *BacklogSampler
	if opts.NewSampler != nil {
		sampler, err = opts.NewSampler(m)
		if err != nil {
			server.Shutdown(timeout, log)
			return nil, err
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	r := &Runtime{
		Metrics: m,
		server:  server,
		log:     log,
		timeout: timeout,
		cancel:  cancel,
	}

	hb := NewHeartbeat(m, log, opts.HeartbeatUpdate, opts.HeartbeatLog)
	if opts.Clock != nil {
		hb.Now = opts.Clock
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		hb.Run(ctx)
	}()

	if sampler != nil {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			sampler.Run(ctx)
		}()
	}
	return r, nil
}

// Shutdown 取消心跳/采样循环，等待其退出后关闭指标 server；可重复调用。
func (r *Runtime) Shutdown() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.cancel()
		r.wg.Wait()
		r.server.Shutdown(r.timeout, r.log)
	})
}
