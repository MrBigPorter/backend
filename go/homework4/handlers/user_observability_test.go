package handlers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"blog/pkg/logger"
	"blog/router"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 9.7 观测性：固定 X-Request-ID，验证响应头、响应体、访问日志、错误日志
// 用的是同一个 request_id，且日志不落密码、token、文件凭据和请求体。

// logBuffer 收集 logger 输出；写访问日志和错误日志可能在同一个请求里交错，
// 加锁避免 race 检测器报错。
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newTestEngineWithLogCapture 把 router 的 logger 换成写进内存的版本，
// filesEnabled 控制头像绑定是否走真实文件服务。
func newTestEngineWithLogCapture(t *testing.T, filesEnabled bool) (*gin.Engine, *gorm.DB, *logBuffer) {
	t.Helper()

	buf := &logBuffer{}
	l, err := logger.New(logger.Options{Level: slog.LevelInfo, Format: "text", Writer: buf})
	if err != nil {
		t.Fatalf("创建测试 logger 失败: %v", err)
	}

	engine, conn := newTestEngineWithRouterOptions(t, nil, filesEnabled, router.WithLogger(l))
	return engine, conn, buf
}

// sendWithRequestID 和 sendJSON 相同，只是强制带上调用方固定的 X-Request-ID。
func sendWithRequestID(t *testing.T, engine *gin.Engine, method, path, body, token, requestID string) *httptest.ResponseRecorder {
	t.Helper()

	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Request-ID", requestID)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

// assertRequestIDInResponse 检查响应头和响应体里的 request_id 都等于固定值。
func assertRequestIDInResponse(t *testing.T, rec *httptest.ResponseRecorder, requestID string) {
	t.Helper()

	if got := rec.Header().Get("X-Request-ID"); got != requestID {
		t.Fatalf("响应头 X-Request-ID = %q，期望 %q", got, requestID)
	}

	var body struct {
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，body: %s", err, rec.Body.String())
	}
	if body.RequestID != requestID {
		t.Fatalf("响应体 request_id = %q，期望 %q，body: %s",
			body.RequestID, requestID, rec.Body.String())
	}
}

// logLinesWithRequestID 取出所有带指定 request_id 的日志行；一条都没有直接失败。
func logLinesWithRequestID(t *testing.T, buf *logBuffer, requestID string) []string {
	t.Helper()

	var lines []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "request_id="+requestID+" ") {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		t.Fatalf("日志里没有 request_id=%s，完整日志:\n%s", requestID, buf.String())
	}
	return lines
}

// assertAccessLog 确认访问日志带同一个 request_id、状态码和级别。
func assertAccessLog(t *testing.T, buf *logBuffer, requestID string, wantStatus int, wantLevel string) {
	t.Helper()

	wantStatusAttr := fmt.Sprintf("status=%d", wantStatus)
	for _, line := range logLinesWithRequestID(t, buf, requestID) {
		if strings.Contains(line, "msg=http_request") &&
			strings.Contains(line, wantStatusAttr) &&
			strings.Contains(line, "level="+wantLevel) {
			return
		}
	}
	t.Fatalf("没有找到 status=%d level=%s 的访问日志（request_id=%s），完整日志:\n%s",
		wantStatus, wantLevel, requestID, buf.String())
}

// assertNoSecrets 检查日志里没有密码、token、请求体字段或文件凭据。
func assertNoSecrets(t *testing.T, buf *logBuffer, secrets ...string) {
	t.Helper()

	logs := buf.String()
	for _, s := range secrets {
		if s != "" && strings.Contains(logs, s) {
			t.Fatalf("日志泄露敏感内容 %q，完整日志:\n%s", s, logs)
		}
	}
}

// 403：非管理员访问审核队列。响应头/体/访问日志三处 request_id 一致，
// 且日志里没有密码和 token。
func TestUserObservabilityForbiddenRequestID(t *testing.T) {
	engine, _, buf := newTestEngineWithLogCapture(t, true)
	token, _ := registerAndLogin(t, engine, "alice")

	const requestID = "obs-403-admin"
	rec := sendWithRequestID(t, engine, http.MethodGet, adminPendingPath, "", token, requestID)
	assertStatus(t, rec, http.StatusForbidden, 40300)
	assertRequestIDInResponse(t, rec, requestID)
	assertAccessLog(t, buf, requestID, http.StatusForbidden, "WARN")

	assertNoSecrets(t, buf, "secret123", token, "Authorization", "Bearer ")
}

// 409：删除已绑定的头像文件。冲突响应同样带 request_id，
// 日志不得出现文件的 incoming/final key 或预签名参数。
func TestUserObservabilityConflictRequestID(t *testing.T) {
	engine, _, buf := newTestEngineWithLogCapture(t, true)
	token, userID := registerAndLogin(t, engine, "alice")
	file := mustCreateHandlerAvatarFile(t, userID, nil)

	rec := sendJSON(t, engine, http.MethodPut, mePath,
		fmt.Sprintf(`{"avatar_file_id":%d}`, file.ID), token)
	assertStatus(t, rec, http.StatusOK, 0)

	const requestID = "obs-409-file"
	path := fmt.Sprintf("/api/v1/files/%d", file.ID)
	rec = sendWithRequestID(t, engine, http.MethodDelete, path, "", token, requestID)
	assertStatus(t, rec, http.StatusConflict, 40900)
	assertRequestIDInResponse(t, rec, requestID)
	assertAccessLog(t, buf, requestID, http.StatusConflict, "WARN")

	assertNoSecrets(t, buf, token, "incoming/", "avatars/", "X-Amz", "Signature=", file.IncomingKey, file.FinalKey)
}

// 503：文件服务关闭时绑定头像。访问日志级别是 ERROR，request_id 仍然一致。
func TestUserObservabilityUnavailableRequestID(t *testing.T) {
	engine, _, buf := newTestEngineWithLogCapture(t, false)
	token, userID := registerAndLogin(t, engine, "alice")
	file := mustCreateHandlerAvatarFile(t, userID, nil)

	const requestID = "obs-503-avatar"
	rec := sendWithRequestID(t, engine, http.MethodPut, mePath,
		fmt.Sprintf(`{"avatar_file_id":%d}`, file.ID), token, requestID)
	assertStatus(t, rec, http.StatusServiceUnavailable, 50301)
	assertRequestIDInResponse(t, rec, requestID)
	assertAccessLog(t, buf, requestID, http.StatusServiceUnavailable, "ERROR")

	assertNoSecrets(t, buf, "secret123", token, file.IncomingKey, file.FinalKey)
}

// 500 + 错误日志：文件表查询失败时 handler 记录 internal_error，
// 这条错误日志和访问日志都必须带同一个 request_id，且不把底层错误写进响应。
func TestUserObservabilityInternalErrorRequestID(t *testing.T) {
	engine, conn, buf := newTestEngineWithLogCapture(t, true)
	token, _ := registerAndLogin(t, engine, "alice")

	const callbackName = "test:observability:files_fail"
	if err := conn.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table == "files" {
			tx.AddError(errors.New("files db down"))
		}
	}); err != nil {
		t.Fatalf("注册 files 故障回调失败: %v", err)
	}
	t.Cleanup(func() { conn.Callback().Query().Remove(callbackName) })

	const requestID = "obs-500-files"
	rec := sendWithRequestID(t, engine, http.MethodPut, mePath,
		`{"avatar_file_id":999999}`, token, requestID)
	assertStatus(t, rec, http.StatusInternalServerError, 50000)
	assertRequestIDInResponse(t, rec, requestID)
	assertAccessLog(t, buf, requestID, http.StatusInternalServerError, "ERROR")

	// respondInternal 记录的 internal_error 必须也在同一 request_id 下。
	lines := logLinesWithRequestID(t, buf, requestID)
	foundInternal := false
	for _, line := range lines {
		if strings.Contains(line, "msg=internal_error") && strings.Contains(line, "level=ERROR") {
			foundInternal = true
			break
		}
	}
	if !foundInternal {
		t.Fatalf("没有找到 msg=internal_error 的错误日志，完整日志:\n%s", buf.String())
	}
	if strings.Contains(rec.Body.String(), "files db down") {
		t.Fatalf("响应体泄露底层错误: %s", rec.Body.String())
	}
	assertNoSecrets(t, buf, "secret123", token)
}

// 改密成功：200 响应同样带 request_id；日志不含新旧密码、token 和请求体字段。
func TestUserObservabilityPasswordChangeRequestID(t *testing.T) {
	engine, _, buf := newTestEngineWithLogCapture(t, true)
	token, _ := registerAndLogin(t, engine, "alice")

	const requestID = "obs-200-password"
	const body = `{"old_password":"secret123","new_password":"newsecret123"}`
	rec := sendWithRequestID(t, engine, http.MethodPut, mePasswordPath, body, token, requestID)
	assertStatus(t, rec, http.StatusOK, 0)
	assertRequestIDInResponse(t, rec, requestID)
	assertAccessLog(t, buf, requestID, http.StatusOK, "INFO")

	assertNoSecrets(t, buf,
		"secret123", "newsecret123", token,
		"old_password", "new_password", "Authorization", "Bearer ",
	)
}
