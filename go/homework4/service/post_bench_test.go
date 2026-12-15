package service

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// BenchmarkGetPost 测公开文章详情读取的服务层数据库路径。
// 固定 1 个用户 + 1 篇已发布文章，默认 Noop 缓存、无计数器/布隆/日志。
func BenchmarkGetPost(b *testing.B) {
	run := func(b *testing.B, parallel bool) {
		env := newTestPostService(b)
		user := mustCreateUser(b, env, "bench_get_post")
		post := mustCreatePost(b, env, user.ID, "基线文章", "基线正文")
		ctx := context.Background()
		rec := newLatencyRecorder(b.N)

		b.ReportAllocs()
		b.ResetTimer()
		if parallel {
			var errOnce sync.Once
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					start := time.Now()
					got, err := env.Get(ctx, post.ID)
					rec.recordParallel(time.Since(start))
					if err != nil {
						errOnce.Do(func() { b.Errorf("Get 失败: %v", err) })
						return
					}
					if got == nil || got.ID != post.ID {
						errOnce.Do(func() { b.Errorf("Get 返回 %+v，期望文章 ID %d", got, post.ID) })
						return
					}
				}
			})
			b.StopTimer()
			reportLatencyMetrics(b, rec)
			reportPoolStats(b, env.sqlDB)
			return
		}

		for i := 0; i < b.N; i++ {
			start := time.Now()
			got, err := env.Get(ctx, post.ID)
			rec.recordSerial(i, time.Since(start))
			if err != nil {
				b.Fatalf("Get 失败: %v", err)
			}
			if got == nil || got.ID != post.ID {
				b.Fatalf("Get 返回 %+v，期望文章 ID %d", got, post.ID)
			}
		}
		b.StopTimer()
		reportLatencyMetrics(b, rec)
		reportPoolStats(b, env.sqlDB)
	}

	b.Run("serial", func(b *testing.B) { run(b, false) })
	b.Run("parallel", func(b *testing.B) { run(b, true) })
}

// TestGetPostBaselineConcurrent 用屏障同时放行 50 个 goroutine 并发读同一篇文章。
func TestGetPostBaselineConcurrent(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "concurrent_get_post")
	post := mustCreatePost(t, env, user.ID, "并发读取文章", "并发读取正文")

	const workers = 50
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-start
			got, err := env.Get(context.Background(), post.ID)
			if err != nil {
				errs <- fmt.Errorf("Get 失败: %w", err)
				return
			}
			if got == nil || got.ID != post.ID {
				errs <- fmt.Errorf("Get 返回 %+v，期望文章 ID %d", got, post.ID)
				return
			}
			errs <- nil
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}
