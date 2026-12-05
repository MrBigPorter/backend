package response_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"blog/pkg/requestid"
	"blog/pkg/response"

	"github.com/gin-gonic/gin"
)

type body struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func doGet(engine *gin.Engine, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestTimeoutWrites504(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/timeout", func(c *gin.Context) {
		response.Timeout(c, "请求超时")
	})

	w := doGet(r, "/timeout")
	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("状态码 = %d，期望 504", w.Code)
	}

	var got body
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，body=%q", err, w.Body.String())
	}
	if got.Code != 50400 {
		t.Errorf("code = %d，期望 50400", got.Code)
	}
	if got.Message != "请求超时" {
		t.Errorf("message = %q，期望 %q", got.Message, "请求超时")
	}
}

func TestBusinessBadRequestWrites40001(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/business", func(c *gin.Context) {
		response.BusinessBadRequest(c, "状态不合法")
	})

	w := doGet(r, "/business")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("状态码 = %d，期望 400", w.Code)
	}

	var got body
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，body=%q", err, w.Body.String())
	}
	if got.Code != 40001 {
		t.Errorf("code = %d，期望 40001", got.Code)
	}
	if got.Message != "状态不合法" {
		t.Errorf("message = %q，期望 %q", got.Message, "状态不合法")
	}
}

func TestWriteSkipsSecondWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/dup", func(c *gin.Context) {
		response.Ok(c, gin.H{"ok": true})
		// 模拟 handler 忘了 return：第二次写必须被丢弃，body 不能拼成两段。
		response.Internal(c, "boom")
	})

	w := doGet(r, "/dup")
	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200（以第一次写入为准）", w.Code)
	}

	var got body
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应出现了两段 JSON: %v，body=%q", err, w.Body.String())
	}
	if got.Code != 0 {
		t.Errorf("code = %d，期望 0（第一次 Ok 的响应）", got.Code)
	}
}

// 429 响应：状态码、业务码、消息、Retry-After 与 request_id 都要正确。
func TestTooManyRequestsWrites429(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/limited", func(c *gin.Context) {
		requestid.SetGin(c, "req-429")
		response.TooManyRequests(c, "请求过于频繁，请稍后再试", 3)
	})

	w := doGet(r, "/limited")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("状态码 = %d，期望 429", w.Code)
	}
	if got := w.Header().Get("Retry-After"); got != "3" {
		t.Errorf("Retry-After = %q，期望 \"3\"", got)
	}

	var got struct {
		Code      int    `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，body=%q", err, w.Body.String())
	}
	if got.Code != 42900 {
		t.Errorf("code = %d，期望 42900", got.Code)
	}
	if got.Message != "请求过于频繁，请稍后再试" {
		t.Errorf("message = %q", got.Message)
	}
	if got.RequestID != "req-429" {
		t.Errorf("request_id = %q，期望 req-429", got.RequestID)
	}
}

// retryAfter < 1 时兜底为 1 秒。
func TestTooManyRequestsClampsRetryAfter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/limited", func(c *gin.Context) {
		response.TooManyRequests(c, "限流", 0)
	})

	w := doGet(r, "/limited")
	if got := w.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q，期望 \"1\"", got)
	}
}
