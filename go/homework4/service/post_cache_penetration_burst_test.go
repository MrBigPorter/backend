package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/cache"
	"blog/repository"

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

// missingPostRepo 模拟所有文章都不存在，只统计被 service 调用回源的次数。
// 详情查询有固定 300ms 超时；用即时返回的假仓储避免 CI 重负载下真实数据库
// 偶发慢查询把“不同 ID 回源”的断言变成超时抖动，业务路径仍完整经过 service。
type missingPostRepo struct {
	repository.PostRepository
	queries atomic.Int64
}

func (r *missingPostRepo) FindPublishedWithAuthor(context.Context, uint) (*models.Post, error) {
	r.queries.Add(1)
	return nil, repository.ErrNotFound
}

func (r *missingPostRepo) FindPostTags(context.Context, uint) ([]models.Tag, error) {
	return nil, nil
}

// 1000 个不同 ID 的穿透：负缓存只挡同一个 ID 的重复访问，
// 每个新 ID 都是首次 miss，全部会打到仓储回源。
// 这个用例断言的是现状（回源次数 == 请求数），用来固定证据。
func TestCachePenetrationManyDistinctIDs(t *testing.T) {
	repo := &missingPostRepo{}
	svc := NewPostService(repo).WithCache(newFakeCache())

	const (
		requests = 1000
		workers  = 8
	)

	ctx := context.Background()
	jobs := make(chan uint, requests)
	errCh := make(chan error, requests)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				if _, err := svc.Get(ctx, id); !errors.Is(err, ErrPostNotFound) {
					errCh <- err
				}
			}
		}()
	}
	for i := 0; i < requests; i++ {
		jobs <- 9_000_000 + uint(i) // 和测试数据不冲突的 ID 段
	}
	close(jobs)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("Get err = %v，期望 ErrPostNotFound", err)
	}

	got := repo.queries.Load()
	t.Logf("不同 ID 并发穿透：%d 个请求，仓储回源 %d 次", requests, got)
	if got != requests {
		t.Fatalf("仓储回源 %d 次，期望 %d 次（负缓存挡不住不同 ID）", got, requests)
	}
}

// 同一个不存在的 ID 并发打进来：singleflight 合并成一次查库。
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

// breakdownRepo 只实现公开详情缓存未命中会用到的查询；
// 文章+作者查询阻塞到测试放行，确保 1000 个请求都在同一次查库期间到达。
type breakdownRepo struct {
	repository.PostRepository
	authorCalls atomic.Int32
	tagCalls    atomic.Int32
	release     chan struct{}
}

func (r *breakdownRepo) FindPublishedWithAuthor(_ context.Context, id uint) (*models.Post, error) {
	r.authorCalls.Add(1)
	<-r.release
	return &models.Post{
		ID: id, Title: "热点文章", Content: "正文", UserID: 7,
		Status: models.PostStatusPublished,
		User:   models.UserPublic{ID: 7, Username: "alice", Nickname: "Alice", AvatarURL: "/a.png"},
	}, nil
}

func (r *breakdownRepo) FindPostTags(context.Context, uint) ([]models.Tag, error) {
	r.tagCalls.Add(1)
	return []models.Tag{{Name: "go"}}, nil
}

// breakdownCache 在 detail/miss 两个 key 都各 miss 满 1000 次时发信号，
// 用来确认所有请求都已走到 singleflight 之前，不依赖固定延迟猜数量。
type breakdownCache struct {
	*fakeCache
	targetID       uint
	detailMisses   atomic.Int64
	negativeMisses atomic.Int64
	detailAll      chan struct{}
	negativeAll    chan struct{}
}

func (c *breakdownCache) Get(ctx context.Context, key string) ([]byte, error) {
	data, err := c.fakeCache.Get(ctx, key)
	if errors.Is(err, cache.ErrMiss) {
		switch key {
		case cache.PostDetailKey(c.targetID):
			if c.detailMisses.Add(1) == 1000 {
				close(c.detailAll)
			}
		case cache.PostMissKey(c.targetID):
			if c.negativeMisses.Add(1) == 1000 {
				close(c.negativeAll)
			}
		}
	}
	return data, err
}

// 1000 个并发请求同时遇到已发布文章缓存未命中：文章+作者与标签各只查库 1 次。
func TestCacheBreakdown1000ConcurrentOneSource(t *testing.T) {
	const requests = 1000
	const postID uint = 777

	repo := &breakdownRepo{release: make(chan struct{})}
	fc := &breakdownCache{
		fakeCache:   newFakeCache(),
		targetID:    postID,
		detailAll:   make(chan struct{}),
		negativeAll: make(chan struct{}),
	}
	svc := NewPostService(repo).WithCache(fc)
	ctx := context.Background()

	start := make(chan struct{})
	errCh := make(chan error, requests)
	var wg sync.WaitGroup
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			post, err := svc.Get(ctx, postID)
			if err != nil {
				errCh <- err
				return
			}
			if post.Title != "热点文章" || post.User.Username != "alice" ||
				len(post.Tags) != 1 || post.Tags[0].Name != "go" {
				errCh <- fmt.Errorf("详情不正确: %+v", post)
			}
		}()
	}
	close(start)

	<-fc.detailAll
	<-fc.negativeAll
	// 两个缓存 Get 都完成后再给调度器一点时间，让最后到达的请求进入 singleflight 等待。
	time.Sleep(50 * time.Millisecond)
	close(repo.release)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("并发详情失败: %v", err)
	}
	if got := repo.authorCalls.Load(); got != 1 {
		t.Fatalf("文章+作者查询 %d 次，期望 1 次", got)
	}
	if got := repo.tagCalls.Load(); got != 1 {
		t.Fatalf("标签查询 %d 次，期望 1 次", got)
	}
}
