package middleware_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"blog/middleware"
	"blog/pkg/logger"
	"blog/pkg/response"

	"github.com/gin-gonic/gin"
)

type jsonBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func newTimeoutEngine(t *testing.T, d time.Duration, buf *bytes.Buffer) *gin.Engine {
	t.Helper()

	l, err := logger.New(logger.Options{Level: slog.LevelInfo, Format: "text", Writer: buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.AccessLog(l, nil))
	r.Use(middleware.Timeout(d))

	// 慢 handler：不写响应，超时后由中间件补 504。
	r.GET("/slow", func(c *gin.Context) {
		time.Sleep(150 * time.Millisecond)
	})
	// 快 handler：正常返回。
	r.GET("/fast", func(c *gin.Context) {
		response.Ok(c, gin.H{"ok": true})
	})
	// 先写响应再超时：不应被 504 覆盖。
	r.GET("/early", func(c *gin.Context) {
		response.Ok(c, gin.H{"ok": true})
		time.Sleep(150 * time.Millisecond)
	})
	// handler 自己响应 context 到期并写 504：中间件不能再写第二段。
	r.GET("/ctx", func(c *gin.Context) {
		<-c.Request.Context().Done()
		response.Timeout(c, "请求超时")
	})
	return r
}

func doTimeoutGet(t *testing.T, engine *gin.Engine, path string) (*httptest.ResponseRecorder, time.Duration) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Request-ID", "trace-timeout")
	start := time.Now()
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w, time.Since(start)
}

func decodeOne(t *testing.T, w *httptest.ResponseRecorder) jsonBody {
	t.Helper()
	var got jsonBody
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是单个合法 JSON（可能写了两段）: %v，body=%q", err, w.Body.String())
	}
	return got
}

func TestTimeoutSlowHandlerReturns504(t *testing.T) {
	var logBuf bytes.Buffer
	engine := newTimeoutEngine(t, 50*time.Millisecond, &logBuf)

	w, elapsed := doTimeoutGet(t, engine, "/slow")

	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("状态码 = %d，期望 504", w.Code)
	}
	got := decodeOne(t, w)
	if got.Code != 50400 || got.Message != "请求超时" {
		t.Errorf("响应 = %+v，期望 code=50400 message=请求超时", got)
	}
	if elapsed < 100*time.Millisecond {
		t.Errorf("耗时 %v 太短，中间件好像没有等 handler 跑完", elapsed)
	}

	logOut := logBuf.String()
	for _, want := range []string{"msg=http_request", "path=/slow", "status=504"} {
		if !strings.Contains(logOut, want) {
			t.Errorf("访问日志缺少 %q: %s", want, logOut)
		}
	}
}

func TestTimeoutFastHandlerUnaffected(t *testing.T) {
	var logBuf bytes.Buffer
	engine := newTimeoutEngine(t, 50*time.Millisecond, &logBuf)

	w, _ := doTimeoutGet(t, engine, "/fast")

	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", w.Code)
	}
	if got := decodeOne(t, w); got.Code != 0 {
		t.Errorf("code = %d，期望 0", got.Code)
	}
}

func TestTimeoutKeepsHandlerFirstWrite(t *testing.T) {
	var logBuf bytes.Buffer
	engine := newTimeoutEngine(t, 50*time.Millisecond, &logBuf)

	w, elapsed := doTimeoutGet(t, engine, "/early")

	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200（handler 已先写）", w.Code)
	}
	if got := decodeOne(t, w); got.Code != 0 {
		t.Errorf("code = %d，期望 0（不应被 504 覆盖）", got.Code)
	}
	if elapsed < 100*time.Millisecond {
		t.Errorf("耗时 %v 太短，handler 的 sleep 没有跑完", elapsed)
	}
	if strings.Contains(logBuf.String(), "status=504") {
		t.Errorf("handler 已写 200，访问日志不应记 504: %s", logBuf.String())
	}
}

func TestTimeoutHandlerWritten504NotDuplicated(t *testing.T) {
	var logBuf bytes.Buffer
	engine := newTimeoutEngine(t, 50*time.Millisecond, &logBuf)

	w, _ := doTimeoutGet(t, engine, "/ctx")

	if w.Code != http.StatusGatewayTimeout {
		t.Fatalf("状态码 = %d，期望 504", w.Code)
	}
	if got := decodeOne(t, w); got.Code != 50400 {
		t.Errorf("code = %d，期望 50400", got.Code)
	}
	if n := strings.Count(w.Body.String(), `"code"`); n != 1 {
		t.Errorf("响应体出现 %d 次 code 字段，期望 1 次: %q", n, w.Body.String())
	}
	if !strings.Contains(logBuf.String(), "status=504") {
		t.Errorf("访问日志应记录 status=504: %s", logBuf.String())
	}
}
