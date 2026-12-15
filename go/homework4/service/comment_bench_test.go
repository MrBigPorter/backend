package service

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// BenchmarkCreateComment 测评论创建的服务层数据库路径。
// 固定 1 个用户 + 1 篇已发布文章，每次迭代创建 1 条合法评论。
func BenchmarkCreateComment(b *testing.B) {
	run := func(b *testing.B, parallel bool) {
		env := newTestCommentService(b)
		author := mustCreateCommentUser(b, env.db, "bench_create_comment")
		post := mustCreateCommentPost(b, env.db, author.ID, "基线评论文章")
		ctx := context.Background()
		rec := newLatencyRecorder(b.N)

		b.ReportAllocs()
		b.ResetTimer()
		if parallel {
			var errOnce sync.Once
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					start := time.Now()
					comment, err := env.Create(ctx, author.ID, post.ID, "基线评论内容")
					rec.recordParallel(time.Since(start))
					if err != nil {
						errOnce.Do(func() { b.Errorf("Create 失败: %v", err) })
						return
					}
					if comment == nil || comment.ID == 0 || comment.PostID != post.ID {
						errOnce.Do(func() { b.Errorf("Create 返回 %+v，期望 post_id=%d", comment, post.ID) })
						return
					}
				}
			})
			b.StopTimer()
			if got := countCommentRows(b, env.db); got != int64(b.N) {
				b.Fatalf("评论行数 = %d，期望 %d", got, b.N)
			}
			reportLatencyMetrics(b, rec)
			reportPoolStats(b, env.sqlDB)
			return
		}

		for i := 0; i < b.N; i++ {
			start := time.Now()
			comment, err := env.Create(ctx, author.ID, post.ID, "基线评论内容")
			rec.recordSerial(i, time.Since(start))
			if err != nil {
				b.Fatalf("Create 失败: %v", err)
			}
			if comment == nil || comment.ID == 0 || comment.PostID != post.ID {
				b.Fatalf("Create 返回 %+v，期望 post_id=%d", comment, post.ID)
			}
		}
		b.StopTimer()
		if got := countCommentRows(b, env.db); got != int64(b.N) {
			b.Fatalf("评论行数 = %d，期望 %d", got, b.N)
		}
		reportLatencyMetrics(b, rec)
		reportPoolStats(b, env.sqlDB)
	}

	b.Run("serial", func(b *testing.B) { run(b, false) })
	b.Run("parallel", func(b *testing.B) { run(b, true) })
}

// TestCreateCommentBaselineConcurrent 用屏障同时放行 50 个 goroutine 创建评论，
// 断言全部成功且评论行数精确增加 50。
func TestCreateCommentBaselineConcurrent(t *testing.T) {
	env := newTestCommentService(t)
	author := mustCreateCommentUser(t, env.db, "concurrent_create_comment")
	post := mustCreateCommentPost(t, env.db, author.ID, "并发评论文章")

	const workers = 50
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			<-start
			comment, err := env.Create(context.Background(), author.ID, post.ID, fmt.Sprintf("并发评论-%d", i))
			if err != nil {
				errs <- fmt.Errorf("Create 失败: %w", err)
				return
			}
			if comment == nil || comment.ID == 0 || comment.PostID != post.ID {
				errs <- fmt.Errorf("Create 返回 %+v，期望 post_id=%d", comment, post.ID)
				return
			}
			errs <- nil
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	failed := false
	for err := range errs {
		if err != nil {
			t.Error(err)
			failed = true
		}
	}
	if failed {
		return
	}
	if got := countCommentRows(t, env.db); got != workers {
		t.Fatalf("评论行数 = %d，期望 %d", got, workers)
	}
}
