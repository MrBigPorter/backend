package middleware

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// cleanup 只删超过 idle 没访问的条目，新条目保留。
func TestRateLimiterCleanupRemovesIdle(t *testing.T) {
	rl := NewRateLimiter(1, 1, time.Minute)
	defer rl.Close()

	rl.allow("1.1.1.1")
	rl.allow("2.2.2.2")

	// 手动把 1.1.1.1 的最后访问时间拨老，模拟长期没请求。
	rl.mu.Lock()
	rl.limiters["1.1.1.1"].lastSeen = time.Now().Add(-2 * time.Minute)
	rl.mu.Unlock()

	rl.cleanup()

	rl.mu.Lock()
	defer rl.mu.Unlock()
	if _, ok := rl.limiters["1.1.1.1"]; ok {
		t.Fatal("过期 IP 未被回收")
	}
	if _, ok := rl.limiters["2.2.2.2"]; !ok {
		t.Fatal("未过期 IP 被误删")
	}
}

// 并发 allow 不产生数据竞争；同 IP 和新 IP 混合。
func TestRateLimiterConcurrentAllow(t *testing.T) {
	rl := NewRateLimiter(1000, 100, time.Minute)
	defer rl.Close()

	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			rl.allow(fmt.Sprintf("10.0.0.%d", n%10))
		}(i)
	}
	wg.Wait()
}
