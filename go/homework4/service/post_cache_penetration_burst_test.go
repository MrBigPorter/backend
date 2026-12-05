package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
)

// countPostQueries 注册一个只数 posts 表查询的回调，返回计数器。
func countPostQueries(t *testing.T, env *postTestEnv) *atomic.Int64 {
	t.Helper()

	var n atomic.Int64
	err := env.db.Callback().Query().After("gorm:query").
		Register("test:count_burst_queries", func(tx *gorm.DB) {
			if tx.Statement.Table == "posts" {
				n.Add(1)
			}
		})
	if err != nil {
		t.Fatalf("注册查询回调失败: %v", err)
	}
	return &n
}

// 万个不同 ID 的穿透：负缓存只挡同一个 ID 的重复访问，
// 每个新 ID 都是首次 miss，全部会打到数据库。
// 这个用例断言的是现状（查询次数 == 请求数），用来固定证据。
func TestCachePenetrationManyDistinctIDs(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache())
	queries := countPostQueries(t, env)

	const requests = 1000

	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, requests)

	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func(id uint) {
			defer wg.Done()
			<-start // 同时放行，尽量制造并发
			if _, err := env.Get(ctx, id); !errors.Is(err, ErrPostNotFound) {
				errCh <- err
			}
		}(9_000_000 + uint(i)) // 和测试数据不冲突的 ID 段
	}

	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("Get err = %v，期望 ErrPostNotFound", err)
	}

	got := queries.Load()
	t.Logf("不同 ID 并发穿透：%d 个请求，数据库 posts 查询 %d 次", requests, got)
	if got != requests {
		t.Fatalf("数据库查询 %d 次，期望 %d 次（负缓存挡不住不同 ID）", got, requests)
	}
}

// 同一个不存在的 ID 并发打进来：期望合并成一次查库。
// 当前没有 singleflight，会并发查 N 次——这个用例现在是红的，
// 等 Get 里接入 singleflight 后应变绿。
func TestCachePenetrationConcurrentSameID(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache())
	queries := countPostQueries(t, env)

	const missingID = 999_999
	const requests = 50

	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, requests)

	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := env.Get(ctx, missingID); !errors.Is(err, ErrPostNotFound) {
				errCh <- err
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("Get err = %v，期望 ErrPostNotFound", err)
	}

	got := queries.Load()
	t.Logf("同 ID 并发穿透：%d 个请求，数据库 posts 查询 %d 次", requests, got)
	if got != 1 {
		t.Fatalf("数据库查询 %d 次，期望合并为 1 次（singleflight）", got)
	}
}

// 同样的 1000 个不同 ID，打开布隆过滤器（空过滤器 = 全都没发布）：
// 全部在 service 层被拒绝，数据库和缓存都不碰。用来对比“没有布隆”的基线。
func TestCachePenetrationManyDistinctIDsWithFilter(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	ff := newFakeFilter()
	env.PostService = env.WithCache(fc).WithFilter(ff)
	queries := countPostQueries(t, env)

	const requests = 1000

	ctx := context.Background()
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, requests)

	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func(id uint) {
			defer wg.Done()
			<-start
			if _, err := env.Get(ctx, id); !errors.Is(err, ErrPostNotFound) {
				errCh <- err
			}
		}(9_000_000 + uint(i))
	}

	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("Get err = %v，期望 ErrPostNotFound", err)
	}

	got := queries.Load()
	gets, sets, dels := fc.counts()
	t.Logf("不同 ID + 布隆：%d 个请求，数据库查询 %d 次，缓存 gets=%d sets=%d dels=%d",
		requests, got, gets, sets, dels)
	if got != 0 {
		t.Fatalf("数据库查询 %d 次，期望 0 次（布隆提前拒绝）", got)
	}
	if gets != 0 || sets != 0 || dels != 0 {
		t.Fatalf("缓存访问 gets=%d sets=%d dels=%d，期望全为 0", gets, sets, dels)
	}
}
