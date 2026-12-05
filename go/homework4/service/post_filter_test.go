package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"blog/models"
)

// fakeFilter 用 map 模拟布隆过滤器：Test 只回答“可能在”；Add 记录误加。
type fakeFilter struct {
	mu  sync.Mutex
	ids map[uint]bool
}

func newFakeFilter() *fakeFilter {
	return &fakeFilter{ids: make(map[uint]bool)}
}

func (f *fakeFilter) Test(id uint) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ids[id]
}

func (f *fakeFilter) Add(id uint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids[id] = true
}

func (f *fakeFilter) has(id uint) bool {
	return f.Test(id)
}

// 过滤器判定“不存在”时，不进缓存、不查库，直接 404。
func TestGetFilterRejectsMissingID(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	ff := newFakeFilter()
	env.PostService = env.WithCache(fc).WithFilter(ff)
	queries := countPostQueries(t, env)

	_, err := env.Get(context.Background(), 424_242)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v，期望 ErrPostNotFound", err)
	}
	if got := queries.Load(); got != 0 {
		t.Fatalf("布隆过滤器拒绝后仍查库 %d 次，期望 0 次", got)
	}
	if gets, sets, dels := fc.counts(); gets != 0 || sets != 0 || dels != 0 {
		t.Fatalf("布隆过滤器拒绝后仍访问缓存 gets=%d sets=%d dels=%d", gets, sets, dels)
	}
}

// 误判“可能存在”时安全回退：查缓存/库，最终仍返回 404。
func TestGetFilterStalePositiveFallsThrough(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	ff := newFakeFilter()
	ff.Add(424_242) // 模拟误判：这个 ID 实际不存在
	env.PostService = env.WithCache(fc).WithFilter(ff)
	queries := countPostQueries(t, env)

	_, err := env.Get(context.Background(), 424_242)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v，期望 ErrPostNotFound", err)
	}
	if got := queries.Load(); got != 1 {
		t.Fatalf("误判放行后查库 %d 次，期望 1 次", got)
	}
}

// 草稿转发布成功后，ID 必须进入过滤器，否则发布后立刻 404。
func TestPublishAddsToFilter(t *testing.T) {
	env := newTestPostService(t)
	ff := newFakeFilter()
	env.PostService = env.WithFilter(ff)

	user := mustCreateUser(t, env, "porter")
	post := mustCreateDraftPost(t, env, user.ID, "草稿", "正文")

	if ff.has(post.ID) {
		t.Fatal("草稿创建时不应加入过滤器")
	}
	if err := env.Publish(context.Background(), user.ID, post.ID); err != nil {
		t.Fatalf("Publish 失败: %v", err)
	}
	if !ff.has(post.ID) {
		t.Fatal("Publish 成功后 ID 应加入过滤器")
	}
}

// 直接以 published 创建的文章，也要加入过滤器。
func TestCreatePublishedAddsToFilter(t *testing.T) {
	env := newTestPostService(t)
	ff := newFakeFilter()
	env.PostService = env.WithFilter(ff)

	user := mustCreateUser(t, env, "porter")
	post, err := env.Create(context.Background(), user.ID, "标题", "正文", strPtr(models.PostStatusPublished))
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	if !ff.has(post.ID) {
		t.Fatal("published 创建成功后 ID 应加入过滤器")
	}
}

// 草稿不属于公开集合，不加入过滤器。
func TestDraftCreateDoesNotAddToFilter(t *testing.T) {
	env := newTestPostService(t)
	ff := newFakeFilter()
	env.PostService = env.WithFilter(ff)

	user := mustCreateUser(t, env, "porter")
	post := mustCreateDraftPost(t, env, user.ID, "标题", "正文")

	if ff.has(post.ID) {
		t.Fatal("草稿创建不应加入过滤器")
	}
}
