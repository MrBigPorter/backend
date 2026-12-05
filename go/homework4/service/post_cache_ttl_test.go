package service

import (
	"testing"
	"time"
)

// TTL 抖动：默认基础值 60s，每次取值都在 60~75 秒之间，且不是固定值。
func TestDetailTTLRange(t *testing.T) {
	svc := NewPostService(nil)
	min, max := detailTTLBase, detailTTLBase+detailTTLJitter
	seen := map[time.Duration]bool{}

	for i := 0; i < 1000; i++ {
		ttl := svc.detailTTL()
		if ttl < min || ttl > max {
			t.Fatalf("第 %d 次 detailTTL() = %v，超出 [%v, %v]", i, ttl, min, max)
		}
		seen[ttl] = true
	}

	if len(seen) < 2 {
		t.Fatalf("1000 次都得到同一个 TTL %v，抖动没生效", min)
	}
}

// 配置值作为基础 TTL；0 或负数保留默认 60s。
func TestWithCacheTTL(t *testing.T) {
	svc := NewPostService(nil).WithCacheTTL(5 * time.Second)
	for i := 0; i < 100; i++ {
		ttl := svc.detailTTL()
		if ttl < 5*time.Second || ttl > 5*time.Second+detailTTLJitter {
			t.Fatalf("第 %d 次 detailTTL() = %v，超出 [5s, 20s]", i, ttl)
		}
	}

	zero := NewPostService(nil).WithCacheTTL(0)
	if zero.cacheTTL != detailTTLBase {
		t.Fatalf("WithCacheTTL(0) 后基础 TTL = %v，期望默认 %v", zero.cacheTTL, detailTTLBase)
	}
}
