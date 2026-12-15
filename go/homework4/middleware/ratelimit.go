package middleware

import (
	"blog/pkg/response"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

// rateEntry 是单个 IP 的限流状态。
type rateEntry struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

// 令牌桶三问：
//  1. 一次最多放几个？ burst —— 桶容量，瞬时突发上限
//  2. 隔多久补一张票？ 1/rps —— rps=2 即每 0.5 秒补一个
//  3. 没票怎么办？     429 + Retry-After = 缺票数 / rps，不排队
//
// RateLimiter 按 IP 维护令牌桶，并定期回收空闲条目。
type RateLimiter struct {
	mu         sync.Mutex
	limiters   map[string]*rateEntry
	rps        rate.Limit
	burst      int
	idle       time.Duration
	maxEntries int
	done       chan struct{}
	once       sync.Once
	wg         sync.WaitGroup
}

// NewRateLimiter 创建限流器；idle 为条目多久没访问就回收，maxEntries 为 map 最大条数。
func NewRateLimiter(rps float64, burst int, idle time.Duration, maxEntries int) *RateLimiter {
	if maxEntries < 1 {
		maxEntries = 1 // 兜底，保证记录数一定有上限
	}
	m := &RateLimiter{
		limiters:   make(map[string]*rateEntry),
		rps:        rate.Limit(rps),
		burst:      burst,
		idle:       idle,
		maxEntries: maxEntries,
		done:       make(chan struct{}),
	}
	m.wg.Add(1)        // 必须在启动 goroutine 前加，否则可能先 Done 导致负数
	go m.cleanupLoop() // 启动后台回收
	return m
}

// allow 返回是否放行；不放行时返回建议等待的时间。
func (m *RateLimiter) allow(ip string) (bool, time.Duration) {
	// map 要加锁；rate.Limiter 自己线程安全，拿令牌放在锁外。
	now := time.Now()
	m.mu.Lock()
	e, ok := m.limiters[ip]
	if !ok {
		if len(m.limiters) >= m.maxEntries {
			m.evictOldestLocked() // 满了先删最久没出现的 key
		}
		e = &rateEntry{lim: rate.NewLimiter(m.rps, m.burst)}
		m.limiters[ip] = e
	}
	e.lastSeen = now // 只给后台回收和淘汰用
	m.mu.Unlock()

	r := e.lim.Reserve()
	if !r.OK() {
		return false, 0 // burst 小于 1 才会发生，等于永久拒绝
	}

	if d := r.Delay(); d > 0 {
		// 例：rps=2、缺 1 个 → 500ms 后才有票。
		// Cancel 把预约还回去，否则被拒请求会占住未来的令牌。
		r.Cancel()
		return false, d
	}
	return true, 0
}

// Middleware 按客户端 IP 限流；超限时返回 429，并告诉客户端多久后重试。
func (m *RateLimiter) Middleware() gin.HandlerFunc {
	return m.limit(func(ctx *gin.Context) string { return ctx.ClientIP() })
}

// MiddlewareWithKey 按 keyOf 返回的字符串限流；超限同样返回 429 + Retry-After。
func (m *RateLimiter) MiddlewareWithKey(keyOf func(*gin.Context) string) gin.HandlerFunc {
	return m.limit(keyOf) // key 由调用方给
}

// limit 是两种入口共用的实现：按 keyOf 找桶，再取令牌。
func (m *RateLimiter) limit(keyOf func(*gin.Context) string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		// 预检请求不消耗令牌，避免浏览器跨域预检被 429。
		if ctx.Request.Method == http.MethodOptions {
			ctx.Next()
			return
		}
		ok, wait := m.allow(keyOf(ctx))
		if ok {
			ctx.Next()
			return
		}
		// Retry-After 单位是秒，向上取整且最小 1 秒。
		secs := int(math.Ceil(wait.Seconds()))
		if secs < 1 {
			secs = 1
		}
		response.TooManyRequests(ctx, "请求过于频繁，请稍后再试", secs)
		ctx.Abort()
	}
}

// evictOldestLocked 删除 lastSeen 最早的条目；调用方必须持有 m.mu。
func (m *RateLimiter) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	first := true
	for key, e := range m.limiters {
		if first || e.lastSeen.Before(oldest) {
			oldestKey = key
			oldest = e.lastSeen
			first = false
		}
	}
	if !first {
		delete(m.limiters, oldestKey)
	}
}

// cleanupLoop 周期性删除太久没访问的 IP，避免 map 无限增长。
func (m *RateLimiter) cleanupLoop() {
	// 先注册 Done，defer 后进先出，保证 stop ticker 后最后执行 Done。
	defer m.wg.Done()

	// 扫描频率取 idle 的一半，太短会空转，最长 1 秒兜底。
	interval := m.idle / 2 // 多久检查一次：idle 的一半
	if interval < time.Second {
		interval = time.Second // 最快 1 秒一次，别空转
	}
	// 闹钟：每隔 interval 往 ticker.C 发一个时间
	ticker := time.NewTicker(interval)
	// 函数退出时关掉闹钟，否则泄漏
	defer ticker.Stop()
	// 一直循环，直到被叫停
	for {
		select {
		// 闹钟响了 → 该清理了
		case <-ticker.C:
			m.cleanup()
		case <-m.done:
			return
		}
	}
}

func (m *RateLimiter) cleanup() {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for ip, e := range m.limiters {
		if now.Sub(e.lastSeen) > m.idle {
			delete(m.limiters, ip)
		}
	}
}

// Close 停止后台回收并等待它退出；重复/并发调用安全。
func (m *RateLimiter) Close() {
	m.once.Do(func() {
		close(m.done)
	})
	m.wg.Wait()
}
