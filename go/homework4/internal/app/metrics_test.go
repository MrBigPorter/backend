package app

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"blog/config"
	"blog/internal/metrics"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// freeTCPAddr 借一个临时端口并立刻释放，返回 127.0.0.1:port。
func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("获取临时端口失败: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestStartMetricsServer(t *testing.T) {
	addr := freeTCPAddr(t)
	log := discardLogger()
	cfg := &config.Config{MetricsEnabled: true, MetricsBind: addr}

	m := metrics.New(nil, nil)
	m.ObserveRequest("GET", "/healthz", "200", 0.01)
	ms, err := startMetricsIfEnabled(cfg, m, log)
	if err != nil {
		t.Fatalf("启动指标服务失败: %v", err)
	}
	defer ms.Shutdown(time.Second, log)

	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatalf("请求 /metrics 失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics 状态码 = %d，期望 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("Content-Type = %q，期望包含 text/plain", ct)
	}

	buf := new(strings.Builder)
	if _, err := io.Copy(buf, resp.Body); err != nil {
		t.Fatalf("读取 /metrics 响应失败: %v", err)
	}
	for _, want := range []string{"http_requests_total", "go_goroutines"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("/metrics 响应缺少 %q", want)
		}
	}
}

// 端口被占用时启动必须返回错误，不能静默跳过。
func TestStartMetricsServerPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("占用端口失败: %v", err)
	}
	defer ln.Close()

	cfg := &config.Config{MetricsEnabled: true, MetricsBind: ln.Addr().String()}
	ms, err := startMetricsIfEnabled(cfg, metrics.New(nil, nil), discardLogger())
	if err == nil {
		if ms != nil {
			ms.Shutdown(time.Second, discardLogger())
		}
		t.Fatal("端口被占用时启动应返回错误")
	}
	if ms != nil {
		t.Fatalf("启动失败时 metricsServer 应为 nil，实际 %+v", ms)
	}
	if !strings.Contains(err.Error(), "监听指标地址") {
		t.Fatalf("错误应包含监听地址信息，实际: %v", err)
	}
}

// Shutdown 后端口释放、Serve 返回 ErrServerClosed，再次监听同一地址成功。
func TestMetricsServerShutdown(t *testing.T) {
	addr := freeTCPAddr(t)
	log := discardLogger()
	cfg := &config.Config{MetricsEnabled: true, MetricsBind: addr}

	ms, err := startMetricsServer(cfg, metrics.New(nil, nil), log)
	if err != nil {
		t.Fatalf("启动指标服务失败: %v", err)
	}

	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatalf("关闭前请求 /metrics 失败: %v", err)
	}
	_ = resp.Body.Close()

	ms.Shutdown(time.Second, log)

	if !errors.Is(ms.ServeErr(), http.ErrServerClosed) {
		t.Fatalf("Serve 返回 err = %v，期望 http.ErrServerClosed", ms.ServeErr())
	}

	// 端口已释放：能重新监听同一地址。
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("Shutdown 后端口 %s 未释放: %v", addr, err)
	}
	_ = ln.Close()

	// 再次 Shutdown 仍安全（nil 接收者也安全）。
	ms.Shutdown(time.Second, log)
	var nilServer *metricsServer
	nilServer.Shutdown(time.Second, log)
}

// metrics_enabled=false 时完全不监听，配置里的地址仍可被其他进程绑定。
func TestMetricsDisabledNoListener(t *testing.T) {
	addr := freeTCPAddr(t)
	cfg := &config.Config{MetricsEnabled: false, MetricsBind: addr}

	ms, err := startMetricsIfEnabled(cfg, metrics.New(nil, nil), discardLogger())
	if err != nil {
		t.Fatalf("关闭指标时不应返回错误: %v", err)
	}
	if ms != nil {
		t.Fatal("关闭指标时不应启动 metricsServer")
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("关闭指标后地址 %s 应空闲可监听: %v", addr, err)
	}
	_ = ln.Close()
}

// 心跳按周期输出 msg=heartbeat 与 uptime，停止信号后退出且不再输出。
func TestHeartbeat(t *testing.T) {
	buf := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(buf, nil))

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		runHeartbeat(stop, 10*time.Millisecond, log)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "msg=heartbeat") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	out := buf.String()
	for _, want := range []string{"msg=heartbeat", "level=INFO", "uptime="} {
		if !strings.Contains(out, want) {
			t.Fatalf("心跳日志缺少 %q: %s", want, out)
		}
	}

	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("停止信号后心跳循环未退出")
	}

	after := strings.Count(buf.String(), "msg=heartbeat")
	time.Sleep(30 * time.Millisecond)
	if got := strings.Count(buf.String(), "msg=heartbeat"); got != after {
		t.Fatalf("退出后又输出了 %d 条心跳", got-after)
	}
}
