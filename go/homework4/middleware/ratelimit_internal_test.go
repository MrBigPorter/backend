package middleware

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
)

// cleanup 只删超过 idle 没访问的条目，新条目保留。
func TestRateLimiterCleanupRemovesIdle(t *testing.T) {
	rl := NewRateLimiter(1, 1, time.Minute, 10000)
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
	rl := NewRateLimiter(1000, 100, time.Minute, 10000)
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

// map 满时删 lastSeen 最早的 key，最近访问过的 key 保留。
func TestRateLimiterEvictsOldest(t *testing.T) {
	rl := NewRateLimiter(1000, 100, time.Hour, 2)
	defer rl.Close()

	rl.allow("A")
	rl.allow("B")

	rl.mu.Lock()
	rl.limiters["A"].lastSeen = time.Now().Add(-3 * time.Second)
	rl.limiters["B"].lastSeen = time.Now().Add(-2 * time.Second)
	rl.mu.Unlock()

	rl.allow("A") // A 重新访问，lastSeen 变成现在
	rl.allow("C") // 满了，应删掉最旧的 B

	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.limiters) != 2 {
		t.Fatalf("记录数 = %d，期望 2", len(rl.limiters))
	}
	if _, ok := rl.limiters["B"]; ok {
		t.Fatal("最旧的 B 未被淘汰")
	}
	if _, ok := rl.limiters["A"]; !ok {
		t.Fatal("最近访问的 A 被误删")
	}
	if _, ok := rl.limiters["C"]; !ok {
		t.Fatal("新 key C 未插入")
	}
}

// 上限为 1：被淘汰的 key 再次出现时按新桶重新计数。
func TestRateLimiterEvictedKeyStartsFresh(t *testing.T) {
	rl := NewRateLimiter(0.001, 1, time.Hour, 1)
	defer rl.Close()

	if ok, _ := rl.allow("A"); !ok {
		t.Fatal("A 第 1 次应放行")
	}
	if ok, _ := rl.allow("A"); ok {
		t.Fatal("A 第 2 次应被限流")
	}
	if ok, _ := rl.allow("B"); !ok {
		t.Fatal("B 第 1 次应放行并淘汰 A")
	}
	if ok, _ := rl.allow("A"); !ok {
		t.Fatal("A 被淘汰后应按新桶重新放行")
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.limiters) != 1 {
		t.Fatalf("记录数 = %d，期望 1", len(rl.limiters))
	}
}

// 并发插入大量唯一 key 与清理同时进行：记录数不超过上限，-race 无报告。
func TestRateLimiterMaxEntriesConcurrent(t *testing.T) {
	const maxEntries = 50
	rl := NewRateLimiter(1000, 100, time.Hour, maxEntries)
	defer rl.Close()

	var wg sync.WaitGroup
	for g := 0; g < 20; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				rl.allow(fmt.Sprintf("10.%d.%d", g, i))
			}
		}(g)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			rl.cleanup()
		}
	}()
	wg.Wait()

	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.limiters) != maxEntries {
		t.Fatalf("记录数 = %d，期望等于上限 %d", len(rl.limiters), maxEntries)
	}
}

// Close 等待清理 goroutine 退出；重复/并发调用安全且无残留 goroutine。
func TestRateLimiterCloseWaitsNoLeak(t *testing.T) {
	rl := NewRateLimiter(1, 1, time.Minute, 10)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rl.Close()
		}()
	}
	wg.Wait()
	rl.Close() // 顺序重复调用也应安全

	goleak.VerifyNone(t)
}
