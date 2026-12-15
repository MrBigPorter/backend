package router_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"blog/middleware"
	"blog/pkg/logger"
	"blog/pkg/response"
	"blog/router"

	"github.com/gin-gonic/gin"
)

type stubAuth struct{}

func (stubAuth) AuthRoutes(rg *gin.RouterGroup) {
	rg.POST("/register", func(c *gin.Context) { response.Ok(c, nil) })
	rg.POST("/panic", func(c *gin.Context) { panic("router boom") })
	// 回显 ClientIP，用于验证代理头是否被信任。
	rg.GET("/client-ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
}

type stubPost struct{}

func (stubPost) PostRoutes(public, protected *gin.RouterGroup) {
	public.GET("/posts", func(c *gin.Context) { response.Ok(c, nil) })
	protected.POST("/posts", func(c *gin.Context) { response.Ok(c, nil) })
}

type stubComment struct{}

func (stubComment) CommentRoutes(_, _, _ *gin.RouterGroup) {}

// stubUser 只注册资料路由，用来断言 router 把 User 契约挂到了 protected 组。
type stubUser struct{}

func (stubUser) UserRoutes(rg *gin.RouterGroup) {
	rg.GET("/users/me", func(c *gin.Context) { response.Ok(c, nil) })
	rg.PUT("/users/me", func(c *gin.Context) { response.Ok(c, nil) })
	rg.PUT("/users/me/password", func(c *gin.Context) { response.Ok(c, nil) })
}

type stubHealth struct{}

func (stubHealth) HealthRoutes(r *gin.Engine) {
	r.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })
}

func newTestEngine(t *testing.T) *gin.Engine {
	t.Helper()

	// 路由测试不关心日志输出，避免 panic 日志刷屏。
	old := slog.Default()
	slog.SetDefault(logger.Discard())
	t.Cleanup(func() { slog.SetDefault(old) })

	gin.SetMode(gin.TestMode)
	return router.New(router.Handlers{
		Auth:    stubAuth{},
		Post:    stubPost{},
		Comment: stubComment{},
		User:    stubUser{},
		Health:  stubHealth{},
	}, nil, "test-secret")
}

func doRequest(t *testing.T, engine *gin.Engine, method, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Request-ID", "trace-router")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %v，body=%s", err, rec.Body.String())
	}
	return body
}

func TestRouterNoRoute(t *testing.T) {
	rec := doRequest(t, newTestEngine(t), http.MethodGet, "/api/v1/nope")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("状态码 = %d，想要 404", rec.Code)
	}
	body := decodeBody(t, rec)
	if body["code"] != float64(40400) {
		t.Fatalf("业务码 = %v，想要 40400", body["code"])
	}
	if body["request_id"] != "trace-router" {
		t.Fatalf("request_id = %v", body["request_id"])
	}
}

func TestRouterMethodNotAllowed(t *testing.T) {
	rec := doRequest(t, newTestEngine(t), http.MethodGet, "/api/v1/register")

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("状态码 = %d，想要 405", rec.Code)
	}
	body := decodeBody(t, rec)
	if body["code"] != float64(40500) {
		t.Fatalf("业务码 = %v，想要 40500", body["code"])
	}
}

func TestRouterUserRoutes(t *testing.T) {
	engine := newTestEngine(t)
	cases := []struct {
		name   string
		method string
		path   string
	}{
		{"读取资料", http.MethodGet, "/api/v1/users/me"},
		{"更新资料", http.MethodPut, "/api/v1/users/me"},
		{"修改密码", http.MethodPut, "/api/v1/users/me/password"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 不带 token：鉴权中间件返回 401，说明路由已注册；
			// 若路由不存在会是 404。
			rec := doRequest(t, engine, tc.method, tc.path)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("状态码 = %d，想要 401（路由未注册或未挂到 protected）", rec.Code)
			}
		})
	}
}

func TestRouterPanicIsUnifiedJSON(t *testing.T) {
	rec := doRequest(t, newTestEngine(t), http.MethodPost, "/api/v1/panic")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，想要 500", rec.Code)
	}
	body := decodeBody(t, rec)
	if body["code"] != float64(50000) {
		t.Fatalf("业务码 = %v，想要 50000", body["code"])
	}
}

// TestRouterClientIPIgnoresForwardedHeaders 对抗两类输入：
// 正常请求应直接使用 TCP 对端地址；伪造 X-Forwarded-For / X-Real-IP 不能改变结果。
func TestRouterClientIPIgnoresForwardedHeaders(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		want       string
	}{
		{
			name:       "没有代理头时使用 RemoteAddr",
			remoteAddr: "192.0.2.1:1234",
			want:       "192.0.2.1",
		},
		{
			name:       "伪造 X-Forwarded-For 被忽略",
			remoteAddr: "192.0.2.1:1234",
			headers:    map[string]string{"X-Forwarded-For": "1.2.3.4"},
			want:       "192.0.2.1",
		},
		{
			name:       "多级 X-Forwarded-For 也被忽略",
			remoteAddr: "192.0.2.1:1234",
			headers:    map[string]string{"X-Forwarded-For": "1.2.3.4, 10.0.0.1"},
			want:       "192.0.2.1",
		},
		{
			name:       "伪造 X-Real-IP 被忽略",
			remoteAddr: "192.0.2.1:1234",
			headers:    map[string]string{"X-Real-IP": "1.2.3.4"},
			want:       "192.0.2.1",
		},
		{
			name:       "IPv6 RemoteAddr 正常返回",
			remoteAddr: "[2001:db8::1]:5678",
			headers:    map[string]string{"X-Forwarded-For": "1.2.3.4"},
			want:       "2001:db8::1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/client-ip", nil)
			req.RemoteAddr = tc.remoteAddr
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()

			newTestEngine(t).ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("状态码 = %d，想要 200，body=%s", rec.Code, rec.Body.String())
			}
			if got := rec.Body.String(); got != tc.want {
				t.Fatalf("ClientIP = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// newTestEngineWithOpts 允许额外传入 router.Option，用于验证可信代理等可配置行为。
func newTestEngineWithOpts(t *testing.T, opts ...router.Option) *gin.Engine {
	t.Helper()

	old := slog.Default()
	slog.SetDefault(logger.Discard())
	t.Cleanup(func() { slog.SetDefault(old) })

	gin.SetMode(gin.TestMode)
	return router.New(router.Handlers{
		Auth:    stubAuth{},
		Post:    stubPost{},
		Comment: stubComment{},
		User:    stubUser{},
		Health:  stubHealth{},
	}, nil, "test-secret", opts...)
}

// doClientIPRequest 发请求到 /api/v1/client-ip，返回响应的 ClientIP。
func doClientIPRequest(t *testing.T, engine *gin.Engine, remoteAddr string, headers map[string]string) string {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/client-ip", nil)
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，想要 200，body=%s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// TestRouterTrustedProxiesDefaultIgnoresForwardedFor 验证未配置或空配置时
// 不信任任何代理，伪造的转发头不改变 ClientIP；非法代理列表也会回退不信任。
func TestRouterTrustedProxiesDefaultIgnoresForwardedFor(t *testing.T) {
	cases := []struct {
		name string
		opts []router.Option
	}{
		{name: "未传选项"},
		{name: "显式传空列表", opts: []router.Option{router.WithTrustedProxies(nil)}},
		{name: "非法代理列表回退不信任", opts: []router.Option{router.WithTrustedProxies([]string{"not-an-ip"})}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := newTestEngineWithOpts(t, tc.opts...)
			got := doClientIPRequest(t, engine, "192.0.2.1:1234", map[string]string{
				"X-Forwarded-For": "1.2.3.4",
				"X-Real-IP":       "1.2.3.4",
			})
			if got != "192.0.2.1" {
				t.Fatalf("ClientIP = %q，期望 %q", got, "192.0.2.1")
			}
		})
	}
}

// TestRouterTrustedProxiesConfiguredUsesForwardedFor 验证来源在可信名单内时
// 采信 X-Forwarded-For；多级代理时取最右侧的非可信 IP。
func TestRouterTrustedProxiesConfiguredUsesForwardedFor(t *testing.T) {
	cases := []struct {
		name       string
		proxies    []string
		remoteAddr string
		headers    map[string]string
		want       string
	}{
		{
			name:       "回环 CIDR 采信单跳 XFF",
			proxies:    []string{"127.0.0.1/32"},
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string]string{"X-Forwarded-For": "203.0.113.7"},
			want:       "203.0.113.7",
		},
		{
			name:       "单个 IP 也视为可信",
			proxies:    []string{"127.0.0.1"},
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string]string{"X-Forwarded-For": "203.0.113.7"},
			want:       "203.0.113.7",
		},
		{
			name:       "多级 XFF 取最右侧非可信 IP",
			proxies:    []string{"127.0.0.1/32"},
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string]string{"X-Forwarded-For": "6.6.6.6, 203.0.113.7"},
			want:       "203.0.113.7",
		},
		{
			name:       "X-Real-IP 也可作为来源",
			proxies:    []string{"127.0.0.1/32"},
			remoteAddr: "127.0.0.1:1234",
			headers:    map[string]string{"X-Real-IP": "203.0.113.7"},
			want:       "203.0.113.7",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := newTestEngineWithOpts(t, router.WithTrustedProxies(tc.proxies))
			if got := doClientIPRequest(t, engine, tc.remoteAddr, tc.headers); got != tc.want {
				t.Fatalf("ClientIP = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// TestRouterTrustedProxiesRejectsUntrustedSource 验证来源不在可信名单内时
// 即使带了 X-Forwarded-For 也忽略，仍返回 TCP 对端地址。
func TestRouterTrustedProxiesRejectsUntrustedSource(t *testing.T) {
	engine := newTestEngineWithOpts(t, router.WithTrustedProxies([]string{"127.0.0.1/32"}))
	got := doClientIPRequest(t, engine, "192.0.2.1:1234", map[string]string{
		"X-Forwarded-For": "1.2.3.4",
		"X-Real-IP":       "1.2.3.4",
	})
	if got != "192.0.2.1" {
		t.Fatalf("ClientIP = %q，期望 %q", got, "192.0.2.1")
	}
}

// doRequestFromIP 指定 RemoteAddr，确保不同用例使用不同的限流桶。
func doRequestFromIP(engine *gin.Engine, method, path, ip string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = ip + ":12345"
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

// 限流只覆盖公开读接口与登录/注册；受保护写、OPTIONS、healthz 不受影响。
func TestRouterRateLimitOnlyPublic(t *testing.T) {
	old := slog.Default()
	slog.SetDefault(logger.Discard())
	t.Cleanup(func() { slog.SetDefault(old) })

	gin.SetMode(gin.TestMode)
	rl := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	t.Cleanup(rl.Close)

	engine := router.New(router.Handlers{
		Auth:    stubAuth{},
		Post:    stubPost{},
		Comment: stubComment{},
		Health:  stubHealth{},
	}, nil, "test-secret", router.WithRateLimiter(rl))

	// 公开读：同一 IP 第一个 200，第二个 429。
	if rec := doRequestFromIP(engine, http.MethodGet, "/api/v1/posts", "10.1.0.1"); rec.Code != http.StatusOK {
		t.Fatalf("公开读第一个请求 = %d，期望 200", rec.Code)
	}
	if rec := doRequestFromIP(engine, http.MethodGet, "/api/v1/posts", "10.1.0.1"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("公开读第二个请求 = %d，期望 429", rec.Code)
	}

	// 注册同样受限。
	if rec := doRequestFromIP(engine, http.MethodPost, "/api/v1/register", "10.1.0.2"); rec.Code != http.StatusOK {
		t.Fatalf("注册第一个请求 = %d，期望 200", rec.Code)
	}
	if rec := doRequestFromIP(engine, http.MethodPost, "/api/v1/register", "10.1.0.2"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("注册第二个请求 = %d，期望 429", rec.Code)
	}

	// 受保护写接口不挂限流：没有 token 时始终 401，不会变成 429。
	for i := 0; i < 5; i++ {
		rec := doRequestFromIP(engine, http.MethodPost, "/api/v1/posts", "10.1.0.3")
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("受保护写接口第 %d 次被限流，期望不是 429", i+1)
		}
	}

	// OPTIONS 预检不消耗令牌。
	for i := 0; i < 5; i++ {
		rec := doRequestFromIP(engine, http.MethodOptions, "/api/v1/posts", "10.1.0.4")
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("OPTIONS 第 %d 次被限流", i+1)
		}
	}

	// healthz 不限流。
	for i := 0; i < 5; i++ {
		rec := doRequestFromIP(engine, http.MethodGet, "/healthz", "10.1.0.5")
		if rec.Code != http.StatusOK {
			t.Fatalf("healthz 第 %d 次 = %d，期望 200", i+1, rec.Code)
		}
	}
}

// 不传 WithRateLimiter（开关关闭）时，同一 IP 连续请求不会出现 429。
func TestRouterRateLimitDisabled(t *testing.T) {
	old := slog.Default()
	slog.SetDefault(logger.Discard())
	t.Cleanup(func() { slog.SetDefault(old) })

	gin.SetMode(gin.TestMode)
	engine := router.New(router.Handlers{
		Auth:    stubAuth{},
		Post:    stubPost{},
		Comment: stubComment{},
		Health:  stubHealth{},
	}, nil, "test-secret")

	for i := 0; i < 5; i++ {
		rec := doRequestFromIP(engine, http.MethodGet, "/api/v1/posts", "10.4.0.1")
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("限流关闭时第 %d 次仍返回 429", i+1)
		}
	}
}
