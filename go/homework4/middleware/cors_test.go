package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"blog/middleware"

	"github.com/gin-gonic/gin"
)

const allowedOrigin = "https://app.example.com"

// newCORSEngine 挂 CORS，注册一个普通读接口；extra 用于在 CORS 之后追加中间件。
func newCORSEngine(origins []string, extra ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.CORS(origins))
	r.Use(extra...)
	r.GET("/posts", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	return r
}

func doCORSRequest(engine *gin.Engine, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func preflightHeaders(origin string) map[string]string {
	return map[string]string{
		"Origin":                         origin,
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "Authorization, Content-Type",
	}
}

// TestCORSAllowListPreflight 验证允许来源的预检直接 204，CORS 头齐全且无凭据头。
func TestCORSAllowListPreflight(t *testing.T) {
	engine := newCORSEngine([]string{allowedOrigin})
	rec := doCORSRequest(engine, http.MethodOptions, "/posts", preflightHeaders(allowedOrigin))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("预检状态码 = %d，想要 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != allowedOrigin {
		t.Fatalf("Allow-Origin = %q，想要 %q", got, allowedOrigin)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") {
		t.Fatalf("Allow-Methods = %q，缺少 POST", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "Authorization") {
		t.Fatalf("Allow-Headers = %q，缺少 Authorization", got)
	}
	if got := rec.Header().Get("Access-Control-Max-Age"); got == "" {
		t.Fatal("预检缺少 Access-Control-Max-Age")
	}
	if got := rec.Header().Values("Vary"); !containsHeader(got, "Origin") {
		t.Fatalf("Vary = %v，想要包含 Origin", got)
	}
}

// TestCORSPreflightSkipsAuth 验证预检在鉴权中间件之前就被 204 结束，不会返回 401。
func TestCORSPreflightSkipsAuth(t *testing.T) {
	auth := func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 40100})
	}
	engine := newCORSEngine([]string{allowedOrigin}, auth)

	rec := doCORSRequest(engine, http.MethodOptions, "/posts", preflightHeaders(allowedOrigin))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("预检状态码 = %d，想要 204（不能走到鉴权）", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "40100") {
		t.Fatalf("预检进入了鉴权中间件: %s", rec.Body.String())
	}

	// 对照：普通请求仍然需要鉴权。
	rec = doCORSRequest(engine, http.MethodGet, "/posts", map[string]string{"Origin": allowedOrigin})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("普通请求状态码 = %d，想要 401", rec.Code)
	}
}

// TestCORSDisallowedOriginNoHeaders 验证不在列表里的来源不发 CORS 头，普通请求照常处理。
func TestCORSDisallowedOriginNoHeaders(t *testing.T) {
	engine := newCORSEngine([]string{allowedOrigin})
	const other = "https://evil.example.net"

	rec := doCORSRequest(engine, http.MethodGet, "/posts", map[string]string{"Origin": other})
	if rec.Code != http.StatusOK {
		t.Fatalf("普通请求状态码 = %d，想要 200", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("不允许的来源收到了 Allow-Origin = %q", got)
	}

	rec = doCORSRequest(engine, http.MethodOptions, "/posts", preflightHeaders(other))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("不允许来源的预检状态码 = %d，想要 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("不允许来源的预检收到了 Allow-Origin = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "" {
		t.Fatalf("不允许来源的预检收到了 Allow-Methods = %q", got)
	}
}

// TestCORSNoCredentialsHeader 验证永远不返回 Allow-Credentials。
func TestCORSNoCredentialsHeader(t *testing.T) {
	engine := newCORSEngine([]string{allowedOrigin})

	rec := doCORSRequest(engine, http.MethodGet, "/posts", map[string]string{"Origin": allowedOrigin})
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("普通响应出现 Allow-Credentials = %q", got)
	}

	rec = doCORSRequest(engine, http.MethodOptions, "/posts", preflightHeaders(allowedOrigin))
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("预检响应出现 Allow-Credentials = %q", got)
	}
}

// TestCORSDisabledWhenEmpty 验证空/nil/全空白的允许列表等同于不启用跨域。
func TestCORSDisabledWhenEmpty(t *testing.T) {
	for name, origins := range map[string][]string{
		"nil":    nil,
		"空切片":    {},
		"只有空白字符": {"  ", ""},
	} {
		t.Run(name, func(t *testing.T) {
			engine := newCORSEngine(origins)
			rec := doCORSRequest(engine, http.MethodGet, "/posts", map[string]string{"Origin": allowedOrigin})
			if rec.Code != http.StatusOK {
				t.Fatalf("状态码 = %d，想要 200", rec.Code)
			}
			for _, h := range []string{
				"Access-Control-Allow-Origin",
				"Access-Control-Allow-Methods",
				"Access-Control-Allow-Headers",
				"Access-Control-Expose-Headers",
			} {
				if got := rec.Header().Get(h); got != "" {
					t.Fatalf("空允许列表仍返回 %s = %q", h, got)
				}
			}
		})
	}
}

// TestCORSConcurrentPreflightIsStateless 验证并发预检共享只读允许列表，无数据竞争，
// 且允许/不允许来源的结果互不串扰。
func TestCORSConcurrentPreflightIsStateless(t *testing.T) {
	engine := newCORSEngine([]string{allowedOrigin})

	const goroutines = 50
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		i := i
		go func() {
			defer wg.Done()
			origin := allowedOrigin
			want := allowedOrigin
			if i%2 == 1 {
				origin = "https://evil.example.net"
				want = ""
			}
			rec := doCORSRequest(engine, http.MethodOptions, "/posts", preflightHeaders(origin))
			if rec.Code != http.StatusNoContent {
				t.Errorf("预检状态码 = %d，想要 204", rec.Code)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != want {
				t.Errorf("Allow-Origin = %q，想要 %q", got, want)
			}
		}()
	}
	wg.Wait()
}

func containsHeader(values []string, want string) bool {
	for _, v := range values {
		if strings.Contains(v, want) {
			return true
		}
	}
	return false
}
