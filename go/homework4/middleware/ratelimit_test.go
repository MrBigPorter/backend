package middleware_test

import (
	"blog/middleware"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// newRateLimitEngine 挂一个限流中间件和最小测试路由。
func newRateLimitEngine(rl *middleware.RateLimiter) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(rl.Middleware())
	engine.GET("/test", func(ctx *gin.Context) {
		ctx.Status(http.StatusOK)
	})
	return engine
}

// doFromIP 发一个请求，RemoteAddr 决定 ClientIP。
func doFromIP(engine *gin.Engine, ip string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = ip + ":12345"
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// 桶容量 burst 个请求放行，第 burst+1 个返回 429，
// 带 Retry-After 且不小于 1 秒。
func TestRateLimiterBurstPlusOne(t *testing.T) {
	rl := middleware.NewRateLimiter(0.001, 2, time.Minute, 10000)
	defer rl.Close()
	engine := newRateLimitEngine(rl)

	for i := 1; i <= 2; i++ {
		if w := doFromIP(engine, "10.0.0.1"); w.Code != http.StatusOK {
			t.Fatalf("第 %d 个请求状态码 = %d，期望 200", i, w.Code)
		}
	}

	w := doFromIP(engine, "10.0.0.1")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("第 3 个请求状态码 = %d，期望 429", w.Code)
	}

	got := w.Header().Get("Retry-After")
	secs, err := strconv.Atoi(got)
	if err != nil {
		t.Fatalf("Retry-After = %q，不是整数秒", got)
	}
	if secs < 1 {
		t.Fatalf("Retry-After = %d，期望 >= 1", secs)
	}

	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应体失败: %v", err)
	}
	if body.Code != 42900 {
		t.Fatalf("业务码 = %d，期望 42900", body.Code)
	}
}

// 不同 IP 各用各的桶：A 被限不影响 B。
func TestRateLimiterDifferentIPsIndependent(t *testing.T) {
	rl := middleware.NewRateLimiter(0.001, 1, time.Minute, 10000)
	defer rl.Close()
	engine := newRateLimitEngine(rl)

	if w := doFromIP(engine, "10.0.0.1"); w.Code != http.StatusOK {
		t.Fatalf("A 第一个请求 = %d，期望 200", w.Code)
	}
	if w := doFromIP(engine, "10.0.0.1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("A 第二个请求 = %d，期望 429", w.Code)
	}
	if w := doFromIP(engine, "10.0.0.2"); w.Code != http.StatusOK {
		t.Fatalf("B 第一个请求 = %d，期望 200（不同 IP 不应受影响）", w.Code)
	}
}

// 重复 Close 不 panic。
func TestRateLimiterCloseTwice(t *testing.T) {
	rl := middleware.NewRateLimiter(1, 1, time.Minute, 10000)
	rl.Close()
	rl.Close()
}

// burst+50 个请求同一时刻打同一 IP：只有 burst 个 200，其余全部 429 且带 Retry-After。
func TestRateLimiterBurstPlusManyConcurrent(t *testing.T) {
	const burst = 5
	const total = burst + 50

	rl := middleware.NewRateLimiter(0.001, burst, time.Minute, 10000)
	defer rl.Close()
	engine := newRateLimitEngine(rl)

	type result struct {
		code       int
		retryAfter string
	}
	results := make([]result, total)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			w := doFromIP(engine, "10.2.0.1")
			results[i] = result{code: w.Code, retryAfter: w.Header().Get("Retry-After")}
		}(i)
	}
	close(start)
	wg.Wait()

	ok, tooMany := 0, 0
	for _, r := range results {
		switch r.code {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			tooMany++
			if secs, err := strconv.Atoi(r.retryAfter); err != nil || secs < 1 {
				t.Fatalf("429 的 Retry-After = %q，期望 >= 1 的整数秒", r.retryAfter)
			}
		default:
			t.Fatalf("出现预期外状态码 %d", r.code)
		}
	}
	if ok != burst || tooMany != total-burst {
		t.Fatalf("200=%d 429=%d，期望 %d/%d", ok, tooMany, burst, total-burst)
	}
}

// 被限流后按 Retry-After 等待，下一轮请求恢复。
func TestRateLimiterRecoversAfterRetryAfter(t *testing.T) {
	rl := middleware.NewRateLimiter(1, 1, time.Minute, 10000)
	defer rl.Close()
	engine := newRateLimitEngine(rl)

	if w := doFromIP(engine, "10.3.0.1"); w.Code != http.StatusOK {
		t.Fatalf("第 1 个请求 = %d，期望 200", w.Code)
	}
	w := doFromIP(engine, "10.3.0.1")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("第 2 个请求 = %d，期望 429", w.Code)
	}
	secs, err := strconv.Atoi(w.Header().Get("Retry-After"))
	if err != nil || secs < 1 {
		t.Fatalf("Retry-After = %q，期望 >= 1 的整数秒", w.Header().Get("Retry-After"))
	}
	time.Sleep(time.Duration(secs)*time.Second + 100*time.Millisecond)

	if w := doFromIP(engine, "10.3.0.1"); w.Code != http.StatusOK {
		t.Fatalf("等待 Retry-After 后请求 = %d，期望 200", w.Code)
	}
}
