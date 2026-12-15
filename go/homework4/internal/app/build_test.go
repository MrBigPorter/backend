package app

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"blog/config"

	"go.uber.org/goleak"
)

func TestBuildWiresDependencies(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		Env:            "prod", // 用 release 模式，避免 gin debug 输出
		DatabaseURL:    dsn,
		JWTSecret:      "test-secret",
		RequestTimeout: 3 * time.Second, // 零值会立刻超时，正常配置由 config.Load 兜底
	}

	d, err := build(cfg, log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	defer d.close(log)

	if d.db == nil || d.sqlDB == nil || d.handler == nil {
		t.Fatalf("build() returned incomplete deps: %+v", d)
	}
	// postSvc 必须装配进 deps：Run 用同一个实例起定时落库 goroutine，
	// 并在关停时调用 FlushAllViews。漏装配时 nil 接收者会直接 panic。
	if d.postSvc == nil {
		t.Fatal("build() 没有把 postSvc 放进 deps：Run 的定时落库和停机 FlushAllViews 会 nil pointer panic")
	}
	if d.likeSvc == nil {
		t.Fatal("build() 没有把 likeSvc 放进 deps：Run 的点赞定时落库和停机 FlushAllLikes 会 nil pointer panic")
	}
	if d.metrics == nil {
		t.Fatal("build() 没有把 metrics 放进 deps：Run 无法启动指标 server")
	}
	if d.eventQueue == nil {
		t.Fatal("build() 没有把 eventQueue 放进 deps：关闭时无法排空事件队列")
	}

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	d.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", rec.Code)
	}
}

// 重复关闭必须幂等：日志队列只排空一次，limiter/cache 各自可重复 Close，
// sqlDB.Close 第二次也不应 panic。关闭顺序里的 drainLogs 会先被 Run 调一次。
func TestDepsCloseTwiceNoPanic(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		Env:                  "prod",
		DatabaseURL:          dsn,
		JWTSecret:            "test-secret",
		RequestTimeout:       3 * time.Second,
		LogQueueSize:         8,
		RateLimitEnabled:     true,
		RateLimitRPS:         1,
		RateLimitBurst:       1,
		RateLimitIdleSeconds: 60,
		RateLimitMaxEntries:  10000,
	}

	d, err := build(cfg, log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}

	// 模拟 Run 的收尾：先显式排空，再由 close 收尾；第二次 close 仍应安全。
	d.drainLogs(log)
	d.close(log)
	d.close(log)
}

// 关闭后后台 goroutine 必须退出：限流器的 cleanupLoop、日志队列 worker、
// 数据库连接池的维护 goroutine 都应在 close 返回后结束。
// 没有引入 goleak，用粗粒度 goroutine 计数 + 轮询等待做等价验证。
func TestDepsCloseStopsBackgroundGoroutines(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		Env:                  "prod",
		DatabaseURL:          dsn,
		JWTSecret:            "test-secret",
		RequestTimeout:       3 * time.Second,
		LogQueueSize:         8,
		RateLimitEnabled:     true,
		RateLimitRPS:         1,
		RateLimitBurst:       1,
		RateLimitIdleSeconds: 60,
		RateLimitMaxEntries:  10000,
	}

	baseline := runtime.NumGoroutine()
	d, err := build(cfg, log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	if got := runtime.NumGoroutine(); got <= baseline {
		t.Fatalf("build 后 goroutine 数未增加：baseline=%d now=%d，测试失去意义", baseline, got)
	}

	d.drainLogs(log)
	d.close(log)

	deadline := time.Now().Add(3 * time.Second)
	for {
		if got := runtime.NumGoroutine(); got <= baseline {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("close 后 goroutine 未退出：baseline=%d now=%d", baseline, runtime.NumGoroutine())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestDepsCloseNoGoroutineLeak 用 goleak 验证关闭后不残留应用后台 goroutine。
// 覆盖限流器 cleanupLoop、日志队列 worker 与数据库连接池维护 goroutine。
func TestDepsCloseNoGoroutineLeak(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		Env:                  "prod",
		DatabaseURL:          dsn,
		JWTSecret:            "test-secret",
		RequestTimeout:       3 * time.Second,
		LogQueueSize:         8,
		RateLimitEnabled:     true,
		RateLimitRPS:         1,
		RateLimitBurst:       1,
		RateLimitIdleSeconds: 60,
		RateLimitMaxEntries:  10000,
	}

	baseline := runtime.NumGoroutine()
	d, err := build(cfg, log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	if got := runtime.NumGoroutine(); got <= baseline {
		t.Fatalf("build 后 goroutine 数未增加：baseline=%d now=%d，测试失去意义", baseline, got)
	}

	d.drainLogs(log)
	d.close(log)

	goleak.VerifyNone(t)
}

func TestBuildFailsWhenSchemaMissing(t *testing.T) {
	dsn := testDSNWithSchema(t, false) // 空 schema
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		Env:         "prod",
		DatabaseURL: dsn,
		JWTSecret:   "test-secret",
	}

	d, err := build(cfg, log, slog.LevelInfo)
	if err == nil {
		if d != nil {
			d.close(log)
		}
		t.Fatal("build() = nil error, want errSchemaNotMigrated")
	}
	if !errors.Is(err, errSchemaNotMigrated) {
		t.Fatalf("build() error = %v, want errSchemaNotMigrated", err)
	}
}
