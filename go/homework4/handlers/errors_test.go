package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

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
