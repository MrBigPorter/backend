package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/pkg/counter"
)

// 缓存并发：50 个 goroutine 同时读同一篇，期间更新一次标题。
// 要求：无错误、无 data race、view_count 不倒退、最终读到新标题。
func TestCacheConcurrentReadsAndUpdate(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache()).WithCounter(counter.New())

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "旧标题", "正文")
	ctx := context.Background()

	// 预热：先写一份快照，让后续请求走缓存命中路径
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("预热 Get 失败: %v", err)
	}

	const readers = 50
	const readsPerReader = 20

	var wg sync.WaitGroup
	errCh := make(chan error, readers)
	var nonMonotonic atomic.Int64

	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			last := int64(-1)
			for j := 0; j < readsPerReader; j++ {
				got, err := env.Get(ctx, post.ID)
				if err != nil {
					errCh <- err
					return
				}
				// 更新前后只允许看到旧值或新值，不能是空串或其它
				if got.Title != "旧标题" && got.Title != "新标题" {
					errCh <- fmt.Errorf("标题异常: %q", got.Title)
					return
				}
				if got.ViewCount < last {
					nonMonotonic.Add(1)
				}
				last = got.ViewCount
			}
		}()
	}

	// 让一部分读者先跑起来，再改标题触发缓存失效
	time.Sleep(50 * time.Millisecond)
	if _, err := env.Update(ctx, false, user.ID, post.ID, strPtr("新标题"), nil); err != nil {
		t.Fatalf("并发更新失败: %v", err)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("并发读失败: %v", err)
	}
	if n := nonMonotonic.Load(); n > 0 {
		t.Fatalf("view_count 倒退了 %d 次", n)
	}

	final, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("收尾 Get 失败: %v", err)
	}
	if final.Title != "新标题" {
		t.Fatalf("更新完成后的最终标题 = %q，期望 %q", final.Title, "新标题")
	}
}
