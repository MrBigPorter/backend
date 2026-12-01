package middleware_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"blog/middleware"
	"blog/pkg/logger"
	"blog/pkg/response"

	"github.com/gin-gonic/gin"
)

func newAccessLogEngine(t *testing.T, buf *bytes.Buffer) *gin.Engine {
	t.Helper()

	l, err := logger.New(logger.Options{Level: slog.LevelInfo, Format: "text", Writer: buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.AccessLog(l))

	r.GET("/ok", func(c *gin.Context) {
		response.Ok(c, gin.H{"ok": true})
	})
	r.GET("/bad", func(c *gin.Context) {
		response.NotFound(c, "资源不存在")
	})
	r.GET("/err", func(c *gin.Context) {
		response.Internal(c, "服务器内部错误")
	})
	r.GET("/ctx", func(c *gin.Context) {
		logger.FromContext(c.Request.Context()).Info("from_handler")
		c.Status(http.StatusOK)
	})
	return r
}

func doAccessLogGet(t *testing.T, engine *gin.Engine, path string) {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Request-ID", "trace-123")
	engine.ServeHTTP(httptest.NewRecorder(), req)
}

func TestAccessLogLevels(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		wantLevel string
		wantCode  string
	}{
		{"200 记 Info", "/ok", "level=INFO", "status=200"},
		{"404 记 Warn", "/bad", "level=WARN", "status=404"},
		{"500 记 Error", "/err", "level=ERROR", "status=500"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			doAccessLogGet(t, newAccessLogEngine(t, &buf), tc.path)

			out := buf.String()
			for _, want := range []string{
				"msg=http_request",
				"request_id=trace-123",
				"method=GET",
				"path=" + tc.path,
				tc.wantLevel,
				tc.wantCode,
			} {
				if !strings.Contains(out, want) {
					t.Fatalf("日志缺少 %q: %s", want, out)
				}
			}
		})
	}
}

func TestAccessLogHandlerUsesSameLogger(t *testing.T) {
	var buf bytes.Buffer
	doAccessLogGet(t, newAccessLogEngine(t, &buf), "/ctx")

	out := buf.String()
	for _, want := range []string{"msg=from_handler", "request_id=trace-123"} {
		if !strings.Contains(out, want) {
			t.Fatalf("日志缺少 %q: %s", want, out)
		}
	}
}
