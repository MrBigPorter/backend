package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/cache"
	"blog/repository"
)

// 写后失效复现 1：缓存住旧快照后改标题，公开详情应立刻读到新标题。
// 没有失效时，第二次读仍命中旧快照。
func TestCacheStaleAfterUpdate(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache())

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "旧标题", "正文")

	ctx := context.Background()
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("首次 Get 失败: %v", err)
	}

	if _, err := env.Update(ctx, false, user.ID, post.ID, strPtr("新标题"), nil); err != nil {
		t.Fatalf("Update 失败: %v", err)
	}

	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("Update 后 Get 失败: %v", err)
	}
	if got.Title != "新标题" {
		t.Fatalf("Update 后标题 = %q，期望 %q（缓存未失效）", got.Title, "新标题")
	}
}

// 写后失效复现 2：草稿先被 404 并写负缓存，发布后应立刻可读。
// 没有失效时，负缓存把发布后的文章继续挡成 404。
func TestCacheMissKeyBlocksPublish(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache())

	user := mustCreateUser(t, env, "porter")
	post := mustCreateDraftPost(t, env, user.ID, "草稿标题", "正文")

	ctx := context.Background()
	if _, err := env.Get(ctx, post.ID); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("草稿 Get err = %v，期望 ErrPostNotFound", err)
	}

	if err := env.Publish(ctx, user.ID, post.ID); err != nil {
		t.Fatalf("Publish 失败: %v", err)
	}

	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("Publish 后 Get 失败: %v（负缓存未清除）", err)
	}
	if got.Title != "草稿标题" {
		t.Fatalf("Publish 后标题 = %q", got.Title)
	}
}

// blockingDetailRepo 在首次查询文章+作者完成后停住，直到测试放行。
// 用来制造「读请求已拿到旧结果，写请求先完成」的确定时序。
type blockingDetailRepo struct {
	repository.PostRepository
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingDetailRepo) FindPublishedWithAuthor(ctx context.Context, id uint) (*models.Post, error) {
	post, err := r.PostRepository.FindPublishedWithAuthor(ctx, id)
	r.once.Do(func() {
		close(r.entered)
		<-r.release
	})
	return post, err
}

// 读请求拿到旧标题后暂停，期间更新成功并删缓存；读恢复后不能把旧快照留在缓存。
func TestDetailBackfillSkippedAfterUpdate(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	repo := &blockingDetailRepo{
		PostRepository: repository.NewPostRepository(env.db),
		entered:        make(chan struct{}),
		release:        make(chan struct{}),
	}
	env.PostService = NewPostService(repo).WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "旧标题", "正文")
	ctx := context.Background()

	type result struct {
		post *models.Post
		err  error
	}
	done := make(chan result, 1)
	go func() {
		got, err := env.Get(ctx, post.ID)
		done <- result{post: got, err: err}
	}()

	<-repo.entered
	_, updateErr := env.Update(ctx, false, user.ID, post.ID, strPtr("新标题"), nil)
	close(repo.release)
	res := <-done

	if updateErr != nil {
		t.Fatalf("Update 失败: %v", updateErr)
	}
	if res.err != nil {
		t.Fatalf("Get 失败: %v", res.err)
	}
	if fc.has(cache.PostDetailKey(post.ID)) {
		t.Fatal("更新期间完成的旧回填不应留在 detail 缓存")
	}

	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("再次 Get 失败: %v", err)
	}
	if got.Title != "新标题" {
		t.Fatalf("标题 = %q，期望新标题", got.Title)
	}
}

// 读请求拿到「不存在」后暂停，期间发布成功并删缓存；读恢复后不能把负缓存留下。
func TestNegativeCacheBackfillSkippedAfterPublish(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	repo := &blockingDetailRepo{
		PostRepository: repository.NewPostRepository(env.db),
		entered:        make(chan struct{}),
		release:        make(chan struct{}),
	}
	env.PostService = NewPostService(repo).WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreateDraftPost(t, env, user.ID, "草稿标题", "正文")
	ctx := context.Background()

	done := make(chan error, 1)
	go func() {
		_, err := env.Get(ctx, post.ID)
		done <- err
	}()

	<-repo.entered
	publishErr := env.Publish(ctx, user.ID, post.ID)
	close(repo.release)
	getErr := <-done

	if publishErr != nil {
		t.Fatalf("Publish 失败: %v", publishErr)
	}
	if !errors.Is(getErr, ErrPostNotFound) {
		t.Fatalf("Get err = %v，期望 ErrPostNotFound", getErr)
	}
	if fc.has(cache.PostMissKey(post.ID)) {
		t.Fatal("发布期间完成的旧负缓存不应留在缓存")
	}

	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("发布后 Get 失败: %v", err)
	}
	if got.Title != "草稿标题" {
		t.Fatalf("标题 = %q，期望草稿标题", got.Title)
	}
}

// 并发回填与失效反复执行，-race 下不能有数据竞争；版本变化后的旧回填必须删掉。
func TestCacheEpochConcurrentInvalidateAndFill(t *testing.T) {
	svc := NewPostService(nil).WithCache(newFakeCache())
	ctx := context.Background()
	const workers = 8
	const loops = 500

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < loops; j++ {
				epoch := svc.snapshotCacheEpoch()
				if err := svc.cache.Set(ctx, cache.PostDetailKey(1), []byte("old"), time.Second); err != nil {
					t.Errorf("Set 失败: %v", err)
					return
				}
				svc.deleteIfEpochChanged(ctx, 1, cache.PostDetailKey(1), epoch)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < loops; j++ {
				svc.invalidatePostCache(ctx, 1)
			}
		}()
	}
	close(start)
	wg.Wait()

	epoch := svc.snapshotCacheEpoch()
	if err := svc.cache.Set(ctx, cache.PostDetailKey(1), []byte("stale"), time.Second); err != nil {
		t.Fatalf("Set 失败: %v", err)
	}
	svc.invalidatePostCache(ctx, 1)
	svc.deleteIfEpochChanged(ctx, 1, cache.PostDetailKey(1), epoch)
	fc := svc.cache.(*fakeCache)
	if fc.has(cache.PostDetailKey(1)) {
		t.Fatal("版本变化后的回填应被删除")
	}
}
