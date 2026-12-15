package middleware_test

import (
	"blog/middleware"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// 第 7 组（7.2）按 key 限流（测试先写）
//
// middleware.RateLimiter 需要新增：
//   MiddlewareWithKey(keyFunc func(*gin.Context) string) gin.HandlerFunc
//
// 规则：
//   - 桶按 keyFunc 返回的字符串划分，不按 IP
//   - 同一个 key 从不同 IP 来，共用同一个桶
//   - 不同 key 即使用同一个 IP，也互不影响
//   - 超限仍然 429/42900 + Retry-After（与 Middleware 一致）
//   - 两个 RateLimiter 实例互不共享桶（公开 IP 限流与上传按用户限流互不影响）

// keyFromHeader 取请求头 X-User 作为 key，模拟 auth 中间件写入的 user 标识。
func keyFromHeader(ctx *gin.Context) string {
	return "user:" + ctx.GetHeader("X-User")
}

// newKeyRateLimitEngine 挂一个按 key 限流的中间件和最小测试路由。
func newKeyRateLimitEngine(rl *middleware.RateLimiter) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(rl.MiddlewareWithKey(keyFromHeader))
	engine.GET("/test", func(ctx *gin.Context) {
		ctx.Status(http.StatusOK)
	})
	return engine
}

// doAsUser 发一个请求；ip 决定 ClientIP，user 写入 X-User 请求头。
func doAsUser(engine *gin.Engine, method, path, ip, user string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = ip + ":12345"
	req.Header.Set("X-User", user)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// 同一 IP 下，用户 A 被限不影响用户 B。
func TestRateLimiterMiddlewareWithKeyUsersIndependent(t *testing.T) {
	rl := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	defer rl.Close()
	engine := newKeyRateLimitEngine(rl)

	if w := doAsUser(engine, http.MethodGet, "/test", "10.9.0.1", "1"); w.Code != http.StatusOK {
		t.Fatalf("用户 A 第 1 个请求 = %d，期望 200", w.Code)
	}
	if w := doAsUser(engine, http.MethodGet, "/test", "10.9.0.1", "1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("用户 A 第 2 个请求 = %d，期望 429", w.Code)
	}
	// 用户 B 和 A 同一个 IP，但 key 不同，不应被 A 影响。
	if w := doAsUser(engine, http.MethodGet, "/test", "10.9.0.1", "2"); w.Code != http.StatusOK {
		t.Fatalf("用户 B 第 1 个请求 = %d，期望 200（不同 key 不应受影响）", w.Code)
	}
}

// 同一个 key 从不同 IP 来，共用同一个桶。
func TestRateLimiterMiddlewareWithKeySharedAcrossIPs(t *testing.T) {
	rl := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	defer rl.Close()
	engine := newKeyRateLimitEngine(rl)

	if w := doAsUser(engine, http.MethodGet, "/test", "10.9.0.2", "1"); w.Code != http.StatusOK {
		t.Fatalf("用户 1 从 IP-A 第 1 个请求 = %d，期望 200", w.Code)
	}
	if w := doAsUser(engine, http.MethodGet, "/test", "10.9.0.3", "1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("用户 1 从 IP-B 第 2 个请求 = %d，期望 429（同 key 应共用桶）", w.Code)
	}
}

// 上传按用户限流与公开 IP 限流是两个实例，互不消耗对方的令牌。
func TestRateLimiterMiddlewareWithKeyDoesNotAffectIPLimiter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	ipLimiter := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	defer ipLimiter.Close()
	uploadLimiter := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	defer uploadLimiter.Close()

	engine := gin.New()
	// 与真实路由一致：IP 限流只挂公开组，上传组用另一个限流器。
	public := engine.Group("/public", ipLimiter.Middleware())
	public.GET("", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	upload := engine.Group("/upload", uploadLimiter.MiddlewareWithKey(keyFromHeader))
	upload.GET("", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	// 同一个 IP：先用掉上传用户的 1 个令牌并被限。
	if w := doAsUser(engine, http.MethodGet, "/upload", "10.9.0.4", "1"); w.Code != http.StatusOK {
		t.Fatalf("上传第 1 个请求 = %d，期望 200", w.Code)
	}
	if w := doAsUser(engine, http.MethodGet, "/upload", "10.9.0.4", "1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("上传第 2 个请求 = %d，期望 429", w.Code)
	}

	// 公开接口的 IP 桶没有被上传请求消耗：第 1 次仍 200，第 2 次才 429。
	if w := doAsUser(engine, http.MethodGet, "/public", "10.9.0.4", "1"); w.Code != http.StatusOK {
		t.Fatalf("公开接口第 1 个请求 = %d，期望 200（不应被上传限流影响）", w.Code)
	}
	if w := doAsUser(engine, http.MethodGet, "/public", "10.9.0.4", "1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("公开接口第 2 个请求 = %d，期望 429", w.Code)
	}
}

// 前缀相同的 key 仍然是不同桶：user:1 与 user:10 互不影响。
func TestRateLimiterMiddlewareWithKeyExactMatch(t *testing.T) {
	rl := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	defer rl.Close()
	engine := newKeyRateLimitEngine(rl)

	if w := doAsUser(engine, http.MethodGet, "/test", "10.9.0.5", "1"); w.Code != http.StatusOK {
		t.Fatalf("user:1 第 1 个请求 = %d，期望 200", w.Code)
	}
	if w := doAsUser(engine, http.MethodGet, "/test", "10.9.0.5", "10"); w.Code != http.StatusOK {
		t.Fatalf("user:10 第 1 个请求 = %d，期望 200（不能和 user:1 共桶）", w.Code)
	}
}
