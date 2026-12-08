package middleware_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/middleware"
	"blog/pkg/logger"
	"blog/pkg/logqueue"
	"blog/pkg/response"

	"github.com/gin-gonic/gin"
)

// syncBuffer 给异步日志用：worker goroutine 写、测试 goroutine 读，bytes.Buffer 不安全。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newAccessLogEngine(t *testing.T, w io.Writer) *gin.Engine {
	t.Helper()
	return newAccessLogEngineWithQueue(t, w, nil)
}

func newAccessLogEngineWithQueue(t *testing.T, w io.Writer, q *logqueue.Queue) *gin.Engine {
	t.Helper()

	l, err := logger.New(logger.Options{Level: slog.LevelInfo, Format: "text", Writer: w})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RequestID())
	r.Use(middleware.AccessLog(l, q))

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
	r.GET("/me", func(c *gin.Context) {
		c.Set("user_id", uint(7))
		response.Ok(c, gin.H{"ok": true})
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

// 启用队列后访问日志由 worker 异步写出：请求返回后轮询等待日志出现。
func TestAccessLogAsyncEnqueued(t *testing.T) {
	buf := &syncBuffer{}
	q := logqueue.New(8)
	t.Cleanup(q.Close)

	engine := newAccessLogEngineWithQueue(t, buf, q)
	doAccessLogGet(t, engine, "/ok")

	waitForLog(t, buf, "msg=http_request")
	out := buf.String()
	if !strings.Contains(out, "status=200") {
		t.Fatalf("异步访问日志缺少 status=200: %s", out)
	}
	if n := q.Dropped(); n != 0 {
		t.Fatalf("容量充足却丢弃了 %d 条", n)
	}
}

// 队列满时请求必须照常成功，丢弃由 Queue 内部计数。
func TestAccessLogDroppedWhenQueueFull(t *testing.T) {
	buf := &syncBuffer{}
	q := logqueue.New(1)
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		q.Close()
	})

	// 先塞一个阻塞任务，并等 worker 真正进入它，再用一个任务占满缓冲。
	started := make(chan struct{})
	q.Enqueue(func() {
		close(started)
		<-release
	})
	<-started
	q.Enqueue(func() {})

	engine := newAccessLogEngineWithQueue(t, buf, q)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("队列满时请求状态码 = %d，期望 200", rec.Code)
	}
	if n := q.Dropped(); n == 0 {
		t.Fatal("队列满时 Dropped 没有增加")
	}
}

// 队列满时 5xx 日志仍必须同步写出，不能被丢弃。
func TestAccessLogServerErrorSyncWhenQueueFull(t *testing.T) {
	buf := &syncBuffer{}
	q := logqueue.New(1)
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		q.Close()
	})

	started := make(chan struct{})
	q.Enqueue(func() {
		close(started)
		<-release
	})
	<-started
	q.Enqueue(func() {})

	engine := newAccessLogEngineWithQueue(t, buf, q)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/err", nil)
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，期望 500", rec.Code)
	}
	// 同步路径：ServeHTTP 返回时日志一定已经写出，不需要等待。
	out := buf.String()
	for _, want := range []string{"msg=http_request", "level=ERROR", "status=500"} {
		if !strings.Contains(out, want) {
			t.Fatalf("队列满时 5xx 日志缺少 %q: %s", want, out)
		}
	}
}

// waitForLog 轮询等待异步日志出现，避免依赖 worker 的调度时机。
func waitForLog(t *testing.T, buf interface{ String() string }, substr string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), substr) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待日志 %q 超时，当前内容: %s", substr, buf.String())
}

// 6.6：访问日志要能回答「是谁的请求」。已登录带 user_id，匿名不加。
func TestAccessLogUserID(t *testing.T) {
	t.Run("已登录带 user_id", func(t *testing.T) {
		var buf bytes.Buffer
		doAccessLogGet(t, newAccessLogEngine(t, &buf), "/me")

		out := buf.String()
		if !strings.Contains(out, "msg=http_request") || !strings.Contains(out, "user_id=7") {
			t.Fatalf("访问日志缺少 user_id=7: %s", out)
		}
	})

	// 匿名请求固定记 user_id=0（用户 ID 从 1 起），字段始终存在便于检索。
	t.Run("匿名记 user_id=0", func(t *testing.T) {
		var buf bytes.Buffer
		doAccessLogGet(t, newAccessLogEngine(t, &buf), "/ok")

		out := buf.String()
		if !strings.Contains(out, "msg=http_request") || !strings.Contains(out, "user_id=0") {
			t.Fatalf("匿名访问日志缺少 user_id=0: %s", out)
		}
	})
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
