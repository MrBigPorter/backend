package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
