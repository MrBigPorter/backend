package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"blog/middleware"

	"github.com/gin-gonic/gin"
)

var generatedRequestIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newRequestIDEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.RequestID())
	r.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, c.GetString("request_id"))
	})
	return r
}

func doRequestIDGet(t *testing.T, engine *gin.Engine, headerValues ...string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, v := range headerValues {
		req.Header.Add("X-Request-ID", v)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestRequestIDUsesValidHeader(t *testing.T) {
	rec := doRequestIDGet(t, newRequestIDEngine(), "trace-123")

	if got := rec.Header().Get("X-Request-ID"); got != "trace-123" {
		t.Fatalf("响应头 = %q, 期望 trace-123", got)
	}
	if got := rec.Body.String(); got != "trace-123" {
		t.Fatalf("上下文中的 id = %q, 期望 trace-123", got)
	}
}

func TestRequestIDGeneratesWhenMissing(t *testing.T) {
	engine := newRequestIDEngine()

	first := doRequestIDGet(t, engine).Header().Get("X-Request-ID")
	second := doRequestIDGet(t, engine).Header().Get("X-Request-ID")

	if !generatedRequestIDPattern.MatchString(first) {
		t.Fatalf("生成的 id = %q, 期望 32 位 hex", first)
	}
	if first == second {
		t.Fatalf("两次生成的 id 相同: %q", first)
	}
}

func TestRequestIDReplacesInvalid(t *testing.T) {
	engine := newRequestIDEngine()

	cases := []struct {
		name   string
		header string
	}{
		{"含空格", "has space"},
		{"含尖括号", "<script>"},
		{"超过 64 位", strings.Repeat("a", 65)},
		{"空字符串", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := doRequestIDGet(t, engine, tc.header).Header().Get("X-Request-ID")
			if !generatedRequestIDPattern.MatchString(got) {
				t.Fatalf("非法输入 %q 应被替换, 实际 %q", tc.header, got)
			}
		})
	}
}

func TestRequestIDReplacesDuplicateHeaders(t *testing.T) {
	rec := doRequestIDGet(t, newRequestIDEngine(), "trace-1", "trace-2")

	got := rec.Header().Get("X-Request-ID")
	if !generatedRequestIDPattern.MatchString(got) {
		t.Fatalf("重复头应被替换, 实际 %q", got)
	}
}
