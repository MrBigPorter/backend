package router_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"blog/middleware"
	"blog/router"
)

const allowedOrigin = "https://app.example.com"

// TestRouterCORSPreflightBypassesAuthAndRateLimit 验证预检在真实路由上：
// 公开路径不消耗限流桶，受保护路径不触发鉴权，都直接 204。
func TestRouterCORSPreflightBypassesAuthAndRateLimit(t *testing.T) {
	rl := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	t.Cleanup(rl.Close)

	engine := newTestEngineWithOpts(t,
		router.WithCORS([]string{allowedOrigin}),
		router.WithRateLimiter(rl),
	)

	const ip = "10.10.0.9"
	preflight := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodOptions, path, nil)
		req.RemoteAddr = ip + ":12345"
		req.Header.Set("Origin", allowedOrigin)
		req.Header.Set("Access-Control-Request-Method", "GET")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}

	// 公开路径连续预检：每次 204，不能出现 429。
	for i := 0; i < 5; i++ {
		rec := preflight("/api/v1/posts")
		if rec.Code != http.StatusNoContent {
			t.Fatalf("第 %d 次公开路径预检 = %d，想要 204", i+1, rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != allowedOrigin {
			t.Fatalf("公开路径预检 Allow-Origin = %q，想要 %q", got, allowedOrigin)
		}
	}

	// 受保护路径预检：不能返回 401。
	rec := preflight("/api/v1/users/me")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("受保护路径预检 = %d，想要 204（不能触发鉴权）", rec.Code)
	}

	// 预检没有消耗限流桶：同一 IP 的普通请求仍能拿到第一个令牌。
	if rec := doRequestFromIP(engine, http.MethodGet, "/api/v1/posts", ip); rec.Code != http.StatusOK {
		t.Fatalf("预检后的普通请求 = %d，想要 200（预检不应消耗限流）", rec.Code)
	}
	if rec := doRequestFromIP(engine, http.MethodGet, "/api/v1/posts", ip); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("第二个普通请求 = %d，想要 429", rec.Code)
	}
}
