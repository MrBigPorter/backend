package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"blog/pkg/counter"
	"blog/repository"
)

// signalReadRepo 在首次缓存命中路径查询 FindPublishedMeta 后发信号，
// 让更新在读者仍在运行时开始，替代 time.Sleep 猜时机。
type signalReadRepo struct {
	repository.PostRepository
	firstRead chan struct{}
	once      sync.Once
}

func (r *signalReadRepo) FindPublishedMeta(ctx context.Context, id uint) (*repository.PostCacheMeta, error) {
	meta, err := r.PostRepository.FindPublishedMeta(ctx, id)
	if err == nil {
		r.once.Do(func() { close(r.firstRead) })
	}
	return meta, err
}

// 缓存并发：50 个 goroutine 同时读同一篇，期间更新一次标题。
// 要求：无错误、无 data race、view_count 不倒退、最终读到新标题。
func TestCacheConcurrentReadsAndUpdate(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "旧标题", "正文")
	ctx := context.Background()

	// 预热：用原 repository 写一份快照，让后续请求走缓存命中路径
	warm := NewPostService(repository.NewPostRepository(env.db)).WithCache(fc)
	if _, err := warm.Get(ctx, post.ID); err != nil {
		t.Fatalf("预热 Get 失败: %v", err)
	}

	repo := &signalReadRepo{
		PostRepository: repository.NewPostRepository(env.db),
		firstRead:      make(chan struct{}),
	}
	svc := NewPostService(repo).WithCache(fc).WithCounter(counter.New())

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
				got, err := svc.Get(ctx, post.ID)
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

	// 等到至少一个读者完成缓存命中查询，再改标题触发缓存失效
	<-repo.firstRead
	if _, err := svc.Update(ctx, false, user.ID, post.ID, strPtr("新标题"), nil); err != nil {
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

	final, err := svc.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("收尾 Get 失败: %v", err)
	}
	if final.Title != "新标题" {
		t.Fatalf("更新完成后的最终标题 = %q，期望 %q", final.Title, "新标题")
	}
}
