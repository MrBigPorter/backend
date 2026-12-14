package metrics

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("申请临时端口失败: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestServerOnlyExposesGetMetrics(t *testing.T) {
	addr := freeAddr(t)
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	srv, err := StartServer(addr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "metric_value 1\n")
	}), log)
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	defer srv.Shutdown(time.Second, log)

	base := "http://" + addr
	resp, err := http.Get(base + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "metric_value 1\n" {
		t.Fatalf("GET /metrics = %d %q", resp.StatusCode, string(body))
	}

	resp, err = http.Get(base + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET / = %d，期望 404", resp.StatusCode)
	}

	resp, err = http.Post(base+"/metrics", "text/plain", strings.NewReader(""))
	if err != nil {
		t.Fatalf("POST /metrics: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics = %d，期望 405", resp.StatusCode)
	}

	// Shutdown 后连接应拒绝，且 ServeErr 为 ErrServerClosed。
	srv.Shutdown(time.Second, log)
	if err := srv.ServeErr(); err != nil && !strings.Contains(err.Error(), "Server closed") {
		t.Fatalf("Shutdown 后 ServeErr = %v", err)
	}
	if _, err := http.Get(base + "/metrics"); err == nil {
		t.Fatal("Shutdown 后端口仍可访问")
	}
}

func TestServerPortInUseAndDisabled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	if srv, err := StartServer(ln.Addr().String(), http.NotFoundHandler(), log); err == nil {
		_ = srv
		t.Fatal("端口占用时 StartServer 应返回错误")
	}

	disabled, err := StartServerIfEnabled(false, "127.0.0.1:1", http.NotFoundHandler(), log)
	if err != nil || disabled != nil {
		t.Fatalf("关闭时 = (%v, %v)，期望 (nil, nil)", disabled, err)
	}
	disabled.Shutdown(time.Second, log) // nil 接收者应安全
	if disabled.ServeErr() != nil {
		t.Fatal("nil Server.ServeErr 应为 nil")
	}

	addr := freeAddr(t)
	enabled, err := StartServerIfEnabled(true, addr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok 1\n")
	}), log)
	if err != nil {
		t.Fatalf("开启时启动失败: %v", err)
	}
	defer enabled.Shutdown(time.Second, log)
	resp, err := http.Get("http://" + addr + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics = %d", resp.StatusCode)
	}
}

func TestServerShutdownIdempotent(t *testing.T) {
	addr := freeAddr(t)
	srv, err := StartServer(addr, http.NotFoundHandler(), nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.Shutdown(time.Second, nil)
	srv.Shutdown(time.Second, nil)
}
