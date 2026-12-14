package workerobs

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func freeRuntimeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestRuntimeStartsScrapeAndHeartbeatAndStops(t *testing.T) {
	addr := freeRuntimeAddr(t)
	buf := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(buf, nil))
	var samples atomic.Int64
	var unix atomic.Int64
	unix.Store(5000)

	r, err := StartRuntime(RuntimeOptions{
		Enabled:         true,
		Bind:            addr,
		Log:             log,
		HeartbeatUpdate: 10 * time.Millisecond,
		HeartbeatLog:    20 * time.Millisecond,
		Clock:           func() time.Time { return time.Unix(unix.Load(), 0) },
		NewSampler: func(m *Metrics) (*BacklogSampler, error) {
			g := m.RegisterGauge("test_due_count", "test")
			return NewBacklogSampler(m, ScopeOutbox,
				[]NamedGauge{{Name: "test_due_count", Gauge: g}},
				func(context.Context) (map[string]float64, error) {
					samples.Add(1)
					return map[string]float64{"test_due_count": 2}, nil
				},
				WithSampleInterval(10*time.Millisecond),
				WithSamplerLogger(log),
			)
		},
	})
	if err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}

	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		_ = resp
		t.Fatalf("GET /metrics: %v", err)
	}
	body := make([]byte, 0)
	b := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(b)
		body = append(body, b[:n]...)
		if readErr != nil {
			break
		}
	}
	_ = resp.Body.Close()
	text := string(body)
	for _, want := range []string{"worker_processed_total", "db_pool_open_connections", "go_goroutines"} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q", want)
		}
	}

	waitFor(t, "心跳日志", func() bool { return strings.Contains(buf.String(), "msg=heartbeat") })
	waitFor(t, "采样器执行", func() bool { return samples.Load() > 0 })

	r.Shutdown()
	r.Shutdown() // 幂等

	if _, err := http.Get("http://" + addr + "/metrics"); err == nil {
		t.Fatal("Shutdown 后指标端口仍可访问")
	}
	after := samples.Load()
	beforeLogs := buf.String()
	time.Sleep(50 * time.Millisecond)
	if samples.Load() != after {
		t.Fatal("Shutdown 后采样循环仍在运行")
	}
	if buf.String() != beforeLogs {
		t.Fatal("Shutdown 后心跳日志仍在输出")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("Shutdown 后端口未释放: %v", err)
	}
	_ = ln.Close()
}

func TestRuntimeScrapeDoesNotTriggerSampler(t *testing.T) {
	addr := freeRuntimeAddr(t)
	var samples atomic.Int64
	r, err := StartRuntime(RuntimeOptions{
		Enabled:         true,
		Bind:            addr,
		Log:             slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
		HeartbeatUpdate: time.Hour,
		HeartbeatLog:    time.Hour,
		NewSampler: func(m *Metrics) (*BacklogSampler, error) {
			g := m.RegisterGauge("test_due_count", "test")
			return NewBacklogSampler(m, ScopeOutbox,
				[]NamedGauge{{Name: "test_due_count", Gauge: g}},
				func(context.Context) (map[string]float64, error) {
					samples.Add(1)
					return map[string]float64{"test_due_count": 1}, nil
				},
				WithSampleInterval(time.Hour),
				WithSamplerLogger(slog.New(slog.NewTextHandler(&syncBuffer{}, nil))),
			)
		},
	})
	if err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}
	defer r.Shutdown()

	waitFor(t, "启动立即采样", func() bool { return samples.Load() == 1 })
	for i := 0; i < 10; i++ {
		resp, err := http.Get("http://" + addr + "/metrics")
		if err != nil {
			t.Fatalf("GET /metrics: %v", err)
		}
		_ = resp.Body.Close()
	}
	if got := samples.Load(); got != 1 {
		t.Fatalf("scrape 触发了采样查询，采样次数 = %d", got)
	}
}

func TestRuntimeDisabledDoesNotListen(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	defer ln.Close()

	// 即使 bind 被占用，关闭指标时也不应尝试监听或失败。
	r, err := StartRuntime(RuntimeOptions{
		Enabled: false,
		Bind:    addr,
		Log:     slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("关闭指标时不应报错: %v", err)
	}
	r.Shutdown()
}

func TestRuntimePortInUseFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	r, err := StartRuntime(RuntimeOptions{
		Enabled: true,
		Bind:    ln.Addr().String(),
		Log:     slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
	})
	if err == nil || r != nil {
		t.Fatalf("端口占用时 = (%v, %v)，期望 (nil, error)", r, err)
	}
	if !strings.Contains(err.Error(), "监听指标地址") {
		t.Fatalf("错误应包含监听地址信息: %v", err)
	}
}

func TestRuntimeInvalidBindFails(t *testing.T) {
	for _, bind := range []string{"bad::addr", "127.0.0.1:notaport", "127.0.0.1:99999"} {
		r, err := StartRuntime(RuntimeOptions{
			Enabled: true,
			Bind:    bind,
			Log:     slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
		})
		if err == nil || r != nil {
			t.Fatalf("非法 metrics_bind %q 应启动失败，实际 (%v, %v)", bind, r, err)
		}
	}

	// 禁用时即使 bind 非法也不应尝试解析/监听。
	r, err := StartRuntime(RuntimeOptions{
		Enabled: false,
		Bind:    "bad::addr",
		Log:     slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
	})
	if err != nil || r == nil {
		t.Fatalf("关闭指标时不应校验 bind，实际 (%v, %v)", r, err)
	}
	r.Shutdown()
}

func TestRuntimeSamplerErrorClosesServer(t *testing.T) {
	addr := freeRuntimeAddr(t)
	r, err := StartRuntime(RuntimeOptions{
		Enabled: true,
		Bind:    addr,
		Log:     slog.New(slog.NewTextHandler(&syncBuffer{}, nil)),
		NewSampler: func(*Metrics) (*BacklogSampler, error) {
			return nil, errors.New("sampler boom")
		},
	})
	if err == nil || r != nil {
		t.Fatalf("采样器构造失败应返回错误，实际 (%v, %v)", r, err)
	}
	ln, listenErr := net.Listen("tcp", addr)
	if listenErr != nil {
		t.Fatalf("采样器失败后端口应已释放: %v", listenErr)
	}
	_ = ln.Close()
}
