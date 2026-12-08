package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"blog/pkg/logger"

	"github.com/gin-gonic/gin"
)

// 驱动在 ctx 超时后返回的错误不一定满足 errors.Is(DeadlineExceeded)：
// pgx 可能拼成 "timeout: context deadline exceeded; sql: transaction ..."。
// 只要请求 context 已经超时，就应按 504 返回，不能落到 500。
func TestRespondInternalMapsDeadlineFromRequestContext(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/x", func(c *gin.Context) {
		err := errors.New("timeout: context deadline exceeded; sql: transaction has already been committed or rolled back")
		respondInternal(c, err, "服务器内部错误")
	})

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("状态码 = %d，期望 504；body=%q", w.Code, w.Body.String())
	}
	var got struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，body=%q", err, w.Body.String())
	}
	if got.Code != 50400 {
		t.Fatalf("code = %d，期望 50400", got.Code)
	}
}

// 6.6：500 必须留下可排查的 ERROR 日志。
// request_id 由 AccessLog 挂在 base logger 上，这里用同样的方式注入；
// 日志里不能出现预签名 URL 的签名参数。
func TestRespondInternalLogsDiagnostics(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var buf bytes.Buffer
	l, err := logger.New(logger.Options{Level: slog.LevelInfo, Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	r := gin.New()
	r.GET("/files/9", func(c *gin.Context) {
		ctx := logger.WithContext(c.Request.Context(), l.With("request_id", "trace-6-6"))
		c.Request = c.Request.WithContext(ctx)
		c.Set("user_id", uint(7))
		respondInternal(c, errors.New("storage: put private/incoming/1/2: boom"), "服务器内部错误")
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/files/9", nil))

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，期望 500", w.Code)
	}
	out := buf.String()
	for _, want := range []string{
		"msg=internal_error",
		"request_id=trace-6-6",
		"user_id=7",
		"method=GET",
		"path=/files/9",
		"storage: put private/incoming/1/2: boom",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("日志缺少 %q: %s", want, out)
		}
	}
	for _, leak := range []string{"X-Amz-Signature", "X-Amz-Credential", "test-secret"} {
		if strings.Contains(out, leak) {
			t.Fatalf("日志泄漏了敏感信息 %q: %s", leak, out)
		}
	}
}

// 504 也属于 5xx：超时分支提前 return，但日志必须先写。
func TestRespondInternalLogsDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var buf bytes.Buffer
	l, err := logger.New(logger.Options{Level: slog.LevelInfo, Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	r := gin.New()
	r.GET("/slow", func(c *gin.Context) {
		ctx := logger.WithContext(c.Request.Context(), l.With("request_id", "trace-504"))
		c.Request = c.Request.WithContext(ctx)
		c.Set("user_id", uint(9))
		respondInternal(c, errors.New("timeout: context deadline exceeded; sql: ..."), "服务器内部错误")
	})

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/slow", nil).WithContext(ctx))

	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("状态码 = %d，期望 504；body=%q", w.Code, w.Body.String())
	}
	out := buf.String()
	for _, want := range []string{
		"msg=internal_error",
		"request_id=trace-504",
		"user_id=9",
		"path=/slow",
		"timeout: context deadline exceeded",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("504 日志缺少 %q: %s", want, out)
		}
	}
}

func TestRespondInternalMapsDeadlineExceeded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   int
	}{
		{"deadline 映射 504", context.DeadlineExceeded, http.StatusGatewayTimeout, 50400},
		{"普通错误保持 500", errors.New("db down"), http.StatusInternalServerError, 50000},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/x", func(c *gin.Context) {
				respondInternal(c, tc.err, "服务器内部错误")
			})

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

			if w.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，期望 %d", w.Code, tc.wantStatus)
			}
			var got struct {
				Code int `json:"code"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("响应不是合法 JSON: %v，body=%q", err, w.Body.String())
			}
			if got.Code != tc.wantCode {
				t.Errorf("code = %d，期望 %d", got.Code, tc.wantCode)
			}
		})
	}
}
