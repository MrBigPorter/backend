package middleware_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"blog/middleware"
	"blog/pkg/logger"

	"github.com/gin-gonic/gin"
)

func newRecoveryEngine(t *testing.T, buf *bytes.Buffer) *gin.Engine {
	t.Helper()

	l, err := logger.New(logger.Options{Level: slog.LevelInfo, Format: "text", Writer: buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.AccessLog(l, nil))
	r.Use(middleware.Recovery())

	r.GET("/boom", func(c *gin.Context) {
		panic("boom")
	})
	r.GET("/boom-after-write", func(c *gin.Context) {
		c.String(http.StatusOK, "partial")
		panic("late boom")
	})
	return r
}

func doRecoveryGet(t *testing.T, engine *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Request-ID", "trace-999")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestRecoveryReturnsUnifiedJSON(t *testing.T) {
	var buf bytes.Buffer
	rec := doRecoveryGet(t, newRecoveryEngine(t, &buf), "/boom")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，想要 500", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"code":50000`, `"request_id":"trace-999"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("响应缺少 %q: %s", want, body)
		}
	}
	if got := rec.Header().Get("X-Request-Id"); got != "trace-999" {
		t.Fatalf("响应头 request id = %q", got)
	}

	logged := buf.String()
	for _, want := range []string{
		"msg=\"panic recovered\"",
		"request_id=trace-999",
		"panic=boom",
		"stack=",
		"status=500",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("日志缺少 %q: %s", want, logged)
		}
	}
}

func TestRecoveryAfterResponseWritten(t *testing.T) {
	var buf bytes.Buffer
	rec := doRecoveryGet(t, newRecoveryEngine(t, &buf), "/boom-after-write")

	// 已经写出的响应不能被第二份 JSON 污染。
	if got := rec.Body.String(); got != "partial" {
		t.Fatalf("响应体 = %q，想要 %q（不能重复写）", got, "partial")
	}
	// 状态码改不了，但访问日志要记成 500。
	if logged := buf.String(); !strings.Contains(logged, "status=500") {
		t.Fatalf("访问日志没有记成 500: %s", logged)
	}
}

func TestRecoveryAbortsFollowingHandlers(t *testing.T) {
	var called int32

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.Recovery())

	r.GET("/abort",
		func(c *gin.Context) { panic("early boom") },
		func(c *gin.Context) { atomic.AddInt32(&called, 1) },
	)

	req := httptest.NewRequest(http.MethodGet, "/abort", nil)
	r.ServeHTTP(httptest.NewRecorder(), req)

	if got := atomic.LoadInt32(&called); got != 0 {
		t.Fatalf("panic 后的 handler 执行了 %d 次，应该被 Abort 拦住", got)
	}
}
