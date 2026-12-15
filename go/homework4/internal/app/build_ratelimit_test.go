package app

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"blog/config"
)

func rateLimitTestConfig(dsn string, enabled bool) *config.Config {
	return &config.Config{
		Env:                  "prod",
		DatabaseURL:          dsn,
		JWTSecret:            "test-secret",
		RequestTimeout:       3 * time.Second,
		RateLimitEnabled:     enabled,
		RateLimitRPS:         0.001, // 令牌几乎不恢复，便于稳定复现 429
		RateLimitBurst:       1,
		RateLimitIdleSeconds: 60,
		RateLimitMaxEntries:  10000,
	}
}

func doGet(handler http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	// 固定同一个 IP，确保命中同一个令牌桶。
	req.RemoteAddr = "10.9.9.9:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// 开关打开：装配 limiter，公开接口第二个请求 429。
func TestBuildRateLimitEnabled(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(testWriter{}, nil))

	d, err := build(rateLimitTestConfig(dsn, true), log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	defer d.close(log)

	if d.rateLimiter == nil {
		t.Fatal("RateLimitEnabled=true 时 rateLimiter 不应为 nil")
	}

	if rec := doGet(d.handler, "/api/v1/posts"); rec.Code != http.StatusOK {
		t.Fatalf("第一个请求 = %d，期望 200", rec.Code)
	}
	if rec := doGet(d.handler, "/api/v1/posts"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("第二个请求 = %d，期望 429", rec.Code)
	}
}

// 开关关闭：不装配 limiter，连续请求不出现 429。
func TestBuildRateLimitDisabled(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(testWriter{}, nil))

	d, err := build(rateLimitTestConfig(dsn, false), log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	defer d.close(log)

	if d.rateLimiter != nil {
		t.Fatal("RateLimitEnabled=false 时 rateLimiter 应为 nil")
	}

	for i := 0; i < 5; i++ {
		rec := doGet(d.handler, "/api/v1/posts")
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("开关关闭后第 %d 个请求仍被限流", i+1)
		}
	}
}

// testWriter 丢弃日志，避免测试输出噪音。
type testWriter struct{}

func (testWriter) Write(p []byte) (int, error) { return len(p), nil }
