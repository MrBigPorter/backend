package router_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"blog/pkg/logger"
	"blog/pkg/response"
	"blog/router"

	"github.com/gin-gonic/gin"
)

type stubAuth struct{}

func (stubAuth) AuthRoutes(rg *gin.RouterGroup) {
	rg.POST("/register", func(c *gin.Context) { response.Ok(c, nil) })
	rg.POST("/panic", func(c *gin.Context) { panic("router boom") })
}

type stubPost struct{}

func (stubPost) PostRoutes(_, _ *gin.RouterGroup) {}

type stubComment struct{}

func (stubComment) CommentRoutes(_, _ *gin.RouterGroup) {}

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
