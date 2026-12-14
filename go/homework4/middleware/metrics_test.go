package middleware_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"blog/internal/metrics"
	"blog/middleware"
	"blog/pkg/logger"

	"github.com/gin-gonic/gin"
)

// newMetricsEngine 按生产顺序挂中间件：RequestID → Metrics → AccessLog → Recovery。
func newMetricsEngine(t *testing.T) (*gin.Engine, *metrics.Metrics) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	m := metrics.New(nil, nil)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.Metrics(m))
	r.Use(middleware.AccessLog(logger.Discard(), nil))
	r.Use(middleware.Recovery())
	r.GET("/healthz", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/boom", func(c *gin.Context) { c.Status(http.StatusInternalServerError) })
	r.GET("/api/v1/posts/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	return r, m
}

func scrapeMetricsText(t *testing.T, m *metrics.Metrics) string {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics 状态码 = %d，期望 200", rec.Code)
	}
	return rec.Body.String()
}

// TestMetricsMiddlewareRecordsRequest 验证一次 200 请求会记录请求计数、耗时和 inflight。
func TestMetricsMiddlewareRecordsRequest(t *testing.T) {
	engine, m := newMetricsEngine(t)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz 状态码 = %d，期望 200", rec.Code)
	}

	text := scrapeMetricsText(t, m)
	checks := []*regexp.Regexp{
		regexp.MustCompile(`http_requests_total\{[^}]*method="GET"[^}]*route="/healthz"[^}]*status="200"[^}]*\} 1`),
		regexp.MustCompile(`http_request_duration_seconds_count\{[^}]*method="GET"[^}]*route="/healthz"[^}]*\} 1`),
	}
	for _, re := range checks {
		if !re.MatchString(text) {
			t.Fatalf("/metrics 缺少匹配 %s 的行\n实际输出:\n%s", re, text)
		}
	}
	if !strings.Contains(text, "http_inflight_requests 0") {
		t.Fatalf("请求结束后 inflight 应回到 0，实际输出:\n%s", text)
	}

	// 500 请求单独记 status="500"，直方图样本数同步增加。
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET /boom 状态码 = %d，期望 500", rec.Code)
	}
	text = scrapeMetricsText(t, m)
	if !regexp.MustCompile(`http_requests_total\{[^}]*route="/boom"[^}]*status="500"[^}]*\} 1`).MatchString(text) {
		t.Fatalf("500 请求应记 status=\"500\"\n实际输出:\n%s", text)
	}
	if !regexp.MustCompile(`http_request_duration_seconds_count\{[^}]*route="/boom"[^}]*\} 1`).MatchString(text) {
		t.Fatalf("500 请求的耗时样本应增加\n实际输出:\n%s", text)
	}
}

// TestMetricsRouteLabelUsesTemplate 验证 route 标签始终是路由模板：
// 1000 个不同 ID 只产生一个 route 值，未匹配路由记 unmatched。
func TestMetricsRouteLabelUsesTemplate(t *testing.T) {
	engine, m := newMetricsEngine(t)

	for i := 0; i < 1000; i++ {
		rec := httptest.NewRecorder()
		path := fmt.Sprintf("/api/v1/posts/%d?token=secret", i)
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("第 %d 次请求状态码 = %d，期望 200", i, rec.Code)
		}
	}

	// 未匹配路由不产生原始路径标签。
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/no-such-path", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知路由状态码 = %d，期望 404", rec.Code)
	}

	text := scrapeMetricsText(t, m)
	if !regexp.MustCompile(`http_requests_total\{[^}]*route="/api/v1/posts/:id"[^}]*status="200"[^}]*\} 1000`).MatchString(text) {
		t.Fatalf("route=/api/v1/posts/:id 的计数应为 1000\n实际输出:\n%s", text)
	}
	if regexp.MustCompile(`route="/api/v1/posts/[0-9]`).MatchString(text) {
		t.Fatalf("route 标签泄漏了原始文章 ID\n实际输出:\n%s", text)
	}
	if !regexp.MustCompile(`http_requests_total\{[^}]*route="unmatched"[^}]*status="404"[^}]*\} 1`).MatchString(text) {
		t.Fatalf("未匹配路由应记 route=\"unmatched\" 且 status=\"404\"\n实际输出:\n%s", text)
	}
}

// TestMetricsMiddlewareConcurrentRequests 验证并发请求下计数精确、inflight 回 0。
func TestMetricsMiddlewareConcurrentRequests(t *testing.T) {
	engine, m := newMetricsEngine(t)

	const n = 100
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			if rec.Code != http.StatusOK {
				t.Errorf("并发请求状态码 = %d，期望 200", rec.Code)
			}
		}()
	}
	wg.Wait()

	text := scrapeMetricsText(t, m)
	if !regexp.MustCompile(`http_requests_total\{[^}]*route="/healthz"[^}]*status="200"[^}]*\} 100`).MatchString(text) {
		t.Fatalf("100 个并发请求后计数应精确为 100\n实际输出:\n%s", text)
	}
	if !strings.Contains(text, "http_inflight_requests 0") {
		t.Fatalf("并发请求结束后 inflight 应回到 0，实际输出:\n%s", text)
	}
}

// TestMetricsNoSensitiveLabels 验证标签不包含账号、邮箱、token、原始 URL。
func TestMetricsNoSensitiveLabels(t *testing.T) {
	engine, m := newMetricsEngine(t)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/posts/secret@example.com?token=top-secret-token&email=alice%40example.com",
		strings.NewReader(`{"email":"alice@example.com","password":"hunter2"}`),
	)
	req.Header.Set("Authorization", "Bearer bearer-secret-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("请求状态码 = %d，期望 200", rec.Code)
	}

	text := scrapeMetricsText(t, m)
	for _, leak := range []string{
		"secret@example.com",
		"alice@example.com",
		"top-secret-token",
		"bearer-secret-token",
		"hunter2",
		"token=",
	} {
		if strings.Contains(text, leak) {
			t.Fatalf("/metrics 输出泄漏了敏感内容 %q\n实际输出:\n%s", leak, text)
		}
	}
}
