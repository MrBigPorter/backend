package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// doGet 发一次 GET，headers 可为 nil。
func doGet(t *testing.T, engine *gin.Engine, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func decodeResponse(t *testing.T, rec *httptest.ResponseRecorder) apiResponse {
	t.Helper()

	var resp apiResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，原始内容: %s", err, rec.Body.String())
	}
	return resp
}

// 数据库正常：免登录 200，data 表示服务正常。
func TestHealthHandlerOK(t *testing.T) {
	engine, _ := newTestEngine(t)

	rec := doGet(t, engine, "/healthz", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200，body: %s", rec.Code, rec.Body.String())
	}

	resp := decodeResponse(t, rec)
	if resp.Code != 0 {
		t.Errorf("业务码 = %d，期望 0", resp.Code)
	}
	if got := resp.Data["status"]; got != "ok" {
		t.Errorf("data.status = %v，期望 ok", got)
	}
}

// 数据库关闭：503/50301，且不泄露 SQL 或连接细节。
func TestHealthHandlerDatabaseDown(t *testing.T) {
	engine, conn := newTestEngine(t)

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	// 关闭底层连接池后，PingContext 会立即返回 "sql: database is closed"。
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭连接池失败: %v", err)
	}

	rec := doGet(t, engine, "/healthz", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d，期望 503，body: %s", rec.Code, rec.Body.String())
	}

	resp := decodeResponse(t, rec)
	if resp.Code != 50301 {
		t.Errorf("业务码 = %d，期望 50301", resp.Code)
	}
	if resp.Data != nil {
		t.Errorf("故障时 data 应为空，实际 %v", resp.Data)
	}

	// 客户端不应看到驱动错误、SQL 或连接串。
	lower := strings.ToLower(resp.Message)
	for _, leak := range []string{"sql", "closed", "postgres", "host=", "password"} {
		if strings.Contains(lower, leak) {
			t.Errorf("响应 message 泄露内部细节 %q: %q", leak, resp.Message)
		}
	}
}

// 健康检查不走 RequireAuth：坏 token 也按数据库状态返回，而不是 401。
func TestHealthHandlerIgnoresAuthorization(t *testing.T) {
	engine, _ := newTestEngine(t)

	rec := doGet(t, engine, "/healthz", map[string]string{
		"Authorization": "Bearer not-a-valid-token",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200（不应鉴权），body: %s", rec.Code, rec.Body.String())
	}
}
