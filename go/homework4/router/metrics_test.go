package router_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"blog/internal/metrics"
	"blog/pkg/logger"
	"blog/router"

	"github.com/gin-gonic/gin"
)

// TestRouterMetricsNotExposedOnMainPort 验证主端口没有 /metrics 路由，返回 404，
// 且响应不是 Prometheus 指标文本；业务路由仍正常，并可被指标中间件计数。
func TestRouterMetricsNotExposedOnMainPort(t *testing.T) {
	old := slog.Default()
	slog.SetDefault(logger.Discard())
	t.Cleanup(func() { slog.SetDefault(old) })

	gin.SetMode(gin.TestMode)
	m := metrics.New(nil, nil)
	engine := router.New(router.Handlers{
		Auth:    stubAuth{},
		Post:    stubPost{},
		Comment: stubComment{},
		User:    stubUser{},
		Health:  stubHealth{},
	}, nil, "test-secret", router.WithMetrics(m))

	rec := doRequest(t, engine, http.MethodGet, "/metrics")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("主端口 GET /metrics 状态码 = %d，期望 404", rec.Code)
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"http_requests_total", "go_goroutines", "process_cpu_seconds_total"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("主端口 /metrics 响应不应包含指标 %q，实际: %s", forbidden, body)
		}
	}

	// 正常业务路由仍可用，并进入指标中间件。
	health := doRequest(t, engine, http.MethodGet, "/healthz")
	if health.Code != http.StatusOK {
		t.Fatalf("GET /healthz 状态码 = %d，期望 200", health.Code)
	}

	scrapeReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	scrapeRec := httptest.NewRecorder()
	m.Handler().ServeHTTP(scrapeRec, scrapeReq)
	if scrapeRec.Code != http.StatusOK {
		t.Fatalf("指标端口 GET /metrics 状态码 = %d，期望 200", scrapeRec.Code)
	}
	if !strings.Contains(scrapeRec.Body.String(), `route="/healthz"`) {
		t.Fatalf("指标输出缺少 /healthz 的请求计数\n%s", scrapeRec.Body.String())
	}
}
