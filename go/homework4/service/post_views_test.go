package service

// 5.2 浏览量接入的 TDD 契约。实现前这些用例编译不过，属于预期的红。
//
// 需要在 PostService 上补上：
//
//	func (s *PostService) WithCounter(c *counter.Counter) *PostService
//	func (s *PostService) FlushViews(ctx context.Context, limit int) (int, error)
//	func (s *PostService) FlushAllViews(ctx context.Context, limit int) (int, error)
//
// 约定：
//   - Get（公开详情）成功后 Inc 一次；GetMine/List/ListMine 不计数；404 不计数。
//   - Get 返回的 ViewCount = DB 值 + Pending（包含本次 Inc，避免计数先退再跳）。
//   - FlushViews 取走最多 limit 篇文章的增量，成功返回「落库的文章数」。
//   - FlushViews 失败时把整批 Add 回内存，返回 0 和错误，下一轮可重试。
//   - FlushAllViews 反复 FlushViews 直到没有待落库增量，返回累计文章数。
//   - counter 为 nil 时 Get 不计数也不 panic（兼容没装配 counter 的旧测试）。

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"blog/models"
	"blog/pkg/counter"
	"blog/pkg/pagination"
	"blog/repository"
)

// newViewService 返回接入了 counter 的 service，repo 可替换。
func newViewService(env *postTestEnv, repo repository.PostRepository, views *counter.Counter) *PostService {
	if repo == nil {
		repo = repository.NewPostRepository(env.db)
	}
	return NewPostService(repo).WithCounter(views)
}

// postViewCount 从库里读真实 view_count（含软删行）。
func postViewCount(t *testing.T, env *postTestEnv, id uint) int64 {
	t.Helper()

	var p models.Post
	if err := env.db.Unscoped().Select("view_count").First(&p, id).Error; err != nil {
		t.Fatalf("读取文章 %d 的 view_count 失败: %v", id, err)
	}
	return p.ViewCount
}

// mustGet 调公开详情并在失败时终止测试。
func mustGet(t *testing.T, svc *PostService, id uint) *models.Post {
	t.Helper()

	post, err := svc.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("公开详情失败: %v", err)
	}
	return post
}

func TestPublicGetCountsViewAndIncludesPending(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")

	// 第一次访问：DB 还是 0，但响应要带上刚 Inc 的 1。
	first := mustGet(t, svc, post.ID)
	if first.ViewCount != 1 {
		t.Fatalf("第一次 view_count = %d, 期望 1（DB 0 + pending 1）", first.ViewCount)
	}
	if got := postViewCount(t, env, post.ID); got != 0 {
		t.Fatalf("请求线程写库了：DB view_count = %d，期望 0", got)
	}
	if got := views.Pending(post.ID); got != 1 {
		t.Fatalf("pending = %d, 期望 1", got)
	}

	// 第二次访问：DB 仍是 0，响应变为 2，说明每次访问都算。
	second := mustGet(t, svc, post.ID)
	if second.ViewCount != 2 {
		t.Fatalf("第二次 view_count = %d, 期望 2", second.ViewCount)
	}
	if got := postViewCount(t, env, post.ID); got != 0 {
		t.Fatalf("第二次访问后 DB view_count = %d，期望 0", got)
	}

	// 作者详情、公开列表、作者列表都不计数。
	if _, err := svc.GetMine(context.Background(), user.ID, post.ID); err != nil {
		t.Fatalf("作者详情失败: %v", err)
	}
	if _, err := svc.List(context.Background(), "", pagination.Normalize(1, 10)); err != nil {
		t.Fatalf("公开列表失败: %v", err)
	}
	if _, err := svc.ListMine(context.Background(), user.ID, pagination.Normalize(1, 10)); err != nil {
		t.Fatalf("作者列表失败: %v", err)
	}
	if got := views.Pending(post.ID); got != 2 {
		t.Fatalf("非公开详情改变了计数：pending = %d，期望 2", got)
	}
}

// 6.1 并发浏览：100 个 goroutine 同时读同一篇已发布文章，
// 每次成功都只 Inc 一次；FlushAllViews 后 DB 恰好 +100，不多不少。
func TestPublicGetConcurrent100CountsExactly(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "并发浏览", "内容")

	const n = 100
	start := make(chan struct{})
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.Get(context.Background(), post.ID)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("并发详情返回错误: %v", err)
		}
	}
	if got := views.Pending(post.ID); got != n {
		t.Fatalf("并发访问后 pending = %d, 期望 %d", got, n)
	}

	// 批量落库一次，DB 必须恰好等于并发次数。
	if _, err := svc.FlushAllViews(context.Background(), 500); err != nil {
		t.Fatalf("FlushAll 失败: %v", err)
	}
	if got := postViewCount(t, env, post.ID); got != n {
		t.Fatalf("DB view_count = %d, 期望 %d（不能多算或漏算）", got, n)
	}
	if got := views.Pending(post.ID); got != 0 {
		t.Fatalf("落库后 pending = %d, 期望 0", got)
	}
}

func TestPublicGetNotFoundDoesNotCount(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")

	draft := mustCreateDraftPost(t, env, user.ID, "草稿", "内容")
	deleted := mustCreatePost(t, env, user.ID, "已删", "内容")
	if err := env.db.Where("id = ?", deleted.ID).Delete(&models.Post{}).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}

	cases := []struct {
		name string
		id   uint
	}{
		{"草稿", draft.ID},
		{"已软删", deleted.ID},
		{"不存在", 999999},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Get(context.Background(), tt.id); !errors.Is(err, ErrPostNotFound) {
				t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
			}
			if got := views.Pending(tt.id); got != 0 {
				t.Fatalf("404 也计数了：pending = %d", got)
			}
		})
	}
}

func TestPublicGetWithoutCounterDoesNotPanic(t *testing.T) {
	// 兼容：没有装配 counter 时（旧测试、手工构造），公开详情照常返回。
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")

	got, err := env.Get(context.Background(), post.ID)
	if err != nil {
		t.Fatalf("公开详情失败: %v", err)
	}
	if got.ViewCount != 0 {
		t.Fatalf("没有 counter 时 view_count = %d, 期望 DB 值 0", got.ViewCount)
	}
}

func TestFlushViewsWritesPendingToDB(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")
	p1 := mustCreatePost(t, env, user.ID, "第一篇", "内容")
	p2 := mustCreatePost(t, env, user.ID, "第二篇", "内容")

	for i := 0; i < 3; i++ {
		mustGet(t, svc, p1.ID)
	}
	for i := 0; i < 2; i++ {
		mustGet(t, svc, p2.ID)
	}

	n, err := svc.FlushViews(context.Background(), 500)
	if err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("落库文章数 = %d, 期望 2", n)
	}
	if got := postViewCount(t, env, p1.ID); got != 3 {
		t.Fatalf("p1 DB view_count = %d, 期望 3", got)
	}
	if got := postViewCount(t, env, p2.ID); got != 2 {
		t.Fatalf("p2 DB view_count = %d, 期望 2", got)
	}
	if got := views.Pending(p1.ID); got != 0 {
		t.Fatalf("p1 pending = %d, 期望 0", got)
	}

	// flush 后新访问：响应 = DB 3 + pending 1。
	got := mustGet(t, svc, p1.ID)
	if got.ViewCount != 4 {
		t.Fatalf("flush 后 view_count = %d, 期望 4", got.ViewCount)
	}
	if dbGot := postViewCount(t, env, p1.ID); dbGot != 3 {
		t.Fatalf("访问又直接写库了：DB = %d", dbGot)
	}

	// 第二轮只落 p1 的 1 次。
	n, err = svc.FlushViews(context.Background(), 500)
	if err != nil {
		t.Fatalf("第二轮 flush 失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("第二轮落库文章数 = %d, 期望 1", n)
	}
	if got := postViewCount(t, env, p1.ID); got != 4 {
		t.Fatalf("p1 第二轮 DB = %d, 期望 4", got)
	}
}

// countingPostRepo 记录批量写浏览量的调用次数，其余方法直接交给真实仓库。
type countingPostRepo struct {
	repository.PostRepository
	batchCalls atomic.Int64
}

func (r *countingPostRepo) BatchIncrementViewCount(ctx context.Context, deltas map[uint]int64) error {
	r.batchCalls.Add(1)
	return r.PostRepository.BatchIncrementViewCount(ctx, deltas)
}

// 同一篇文章攒 1000 次浏览量，一次 flush 只发一条批量写库；
// 再 flush 没有增量，不重复调用、不重复累加。
func TestPostServiceFlushViewsBatchesManyRequests(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	repo := &countingPostRepo{PostRepository: repository.NewPostRepository(env.db)}
	svc := newViewService(env, repo, views)
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "批量落库", "内容")

	for i := 0; i < 1000; i++ {
		views.Inc(post.ID)
	}

	n, err := svc.FlushViews(context.Background(), 500)
	if err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("落库文章数 = %d，期望 1", n)
	}
	if calls := repo.batchCalls.Load(); calls != 1 {
		t.Fatalf("批量写库调用 %d 次，期望 1 次", calls)
	}
	if got := postViewCount(t, env, post.ID); got != 1000 {
		t.Fatalf("DB view_count = %d，期望 1000", got)
	}

	n, err = svc.FlushViews(context.Background(), 500)
	if err != nil {
		t.Fatalf("第二次 flush 失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("第二次落库文章数 = %d，期望 0", n)
	}
	if calls := repo.batchCalls.Load(); calls != 1 {
		t.Fatalf("无增量时不应调用写库，调用次数 = %d", calls)
	}
	if got := postViewCount(t, env, post.ID); got != 1000 {
		t.Fatalf("第二次 flush 后 DB view_count = %d，期望仍为 1000", got)
	}
}

func TestFlushViewsNoPending(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)

	n, err := svc.FlushViews(context.Background(), 500)
	if err != nil {
		t.Fatalf("空 flush 报错: %v", err)
	}
	if n != 0 {
		t.Fatalf("空 flush 落库数 = %d, 期望 0", n)
	}
}

// failingFlushRepo 让 BatchIncrementViewCount 按开关失败，其余方法走真实 repo。
type failingFlushRepo struct {
	repository.PostRepository
	fail  bool
	calls int
}

func (r *failingFlushRepo) BatchIncrementViewCount(ctx context.Context, deltas map[uint]int64) error {
	r.calls++
	if r.fail {
		return errors.New("injected flush failure")
	}
	return r.PostRepository.BatchIncrementViewCount(ctx, deltas)
}

func TestFlushViewsFailureRequeuesBatch(t *testing.T) {
	env := newTestPostService(t)
	repo := &failingFlushRepo{PostRepository: repository.NewPostRepository(env.db)}
	views := counter.New()
	svc := newViewService(env, repo, views)
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")

	mustGet(t, svc, post.ID)
	mustGet(t, svc, post.ID)

	repo.fail = true
	n, err := svc.FlushViews(context.Background(), 500)
	if err == nil {
		t.Fatal("注入故障后 flush 应返回错误")
	}
	if n != 0 {
		t.Fatalf("失败时落库文章数 = %d, 期望 0", n)
	}
	if got := views.Pending(post.ID); got != 2 {
		t.Fatalf("失败后 pending = %d, 期望整批回加为 2", got)
	}
	if got := postViewCount(t, env, post.ID); got != 0 {
		t.Fatalf("失败后 DB = %d, 期望 0", got)
	}

	// 下一轮恢复，计数不丢、也不重复。
	repo.fail = false
	n, err = svc.FlushViews(context.Background(), 500)
	if err != nil {
		t.Fatalf("重试失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("重试落库文章数 = %d, 期望 1", n)
	}
	if got := postViewCount(t, env, post.ID); got != 2 {
		t.Fatalf("重试后 DB = %d, 期望 2", got)
	}
	if got := views.Pending(post.ID); got != 0 {
		t.Fatalf("重试后 pending = %d, 期望 0", got)
	}
}

func TestFlushViewsBatchLimit(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")

	posts := []*models.Post{
		mustCreatePost(t, env, user.ID, "a", "内容"),
		mustCreatePost(t, env, user.ID, "b", "内容"),
		mustCreatePost(t, env, user.ID, "c", "内容"),
	}
	for i, post := range posts {
		for j := 0; j <= i; j++ { // a×1, b×2, c×3
			mustGet(t, svc, post.ID)
		}
	}

	// 上限 2：只落两篇，第三篇留到下一轮。
	n, err := svc.FlushViews(context.Background(), 2)
	if err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("落库文章数 = %d, 期望 2", n)
	}
	written := 0
	for _, post := range posts {
		if postViewCount(t, env, post.ID) > 0 {
			written++
		}
	}
	if written != 2 {
		t.Fatalf("实际写库的文章数 = %d, 期望 2", written)
	}

	// FlushAll 把剩余一轮扫完。
	n, err = svc.FlushAllViews(context.Background(), 2)
	if err != nil {
		t.Fatalf("FlushAll 失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("FlushAll 落库文章数 = %d, 期望 1", n)
	}
	want := []int64{1, 2, 3}
	for i, post := range posts {
		if got := postViewCount(t, env, post.ID); got != want[i] {
			t.Fatalf("第 %d 篇 DB = %d, 期望 %d", i, got, want[i])
		}
		if got := views.Pending(post.ID); got != 0 {
			t.Fatalf("第 %d 篇 pending = %d, 期望 0", i, got)
		}
	}
}

func TestFlushAllViewsDrainsEverything(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")

	const postCount = 5
	posts := make([]*models.Post, 0, postCount)
	for i := 0; i < postCount; i++ {
		posts = append(posts, mustCreatePost(t, env, user.ID, "标题", "内容"))
	}
	for i, post := range posts {
		for j := 0; j <= i; j++ {
			mustGet(t, svc, post.ID)
		}
	}

	n, err := svc.FlushAllViews(context.Background(), 2)
	if err != nil {
		t.Fatalf("FlushAll 失败: %v", err)
	}
	if n != postCount {
		t.Fatalf("累计落库文章数 = %d, 期望 %d", n, postCount)
	}
	for i, post := range posts {
		if got := postViewCount(t, env, post.ID); got != int64(i+1) {
			t.Fatalf("第 %d 篇 DB = %d, 期望 %d", i, got, i+1)
		}
		if got := views.Pending(post.ID); got != 0 {
			t.Fatalf("第 %d 篇 pending = %d, 期望 0", i, got)
		}
	}
}

func TestFlushViewsSkipsDeletedPosts(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")

	mustGet(t, svc, post.ID)
	if err := env.db.Where("id = ?", post.ID).Delete(&models.Post{}).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}

	// 已删文章的增量被消费，但 UPDATE 的 deleted_at IS NULL 挡住，不增加、不回加。
	n, err := svc.FlushViews(context.Background(), 500)
	if err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("取走文章数 = %d, 期望 1", n)
	}
	if got := postViewCount(t, env, post.ID); got != 0 {
		t.Fatalf("已删文章被计数：DB = %d", got)
	}
	if got := views.Pending(post.ID); got != 0 {
		t.Fatalf("已删文章的 pending 被回加了：%d", got)
	}
}

func TestFlushViewsContextCanceledRequeues(t *testing.T) {
	env := newTestPostService(t)
	views := counter.New()
	svc := newViewService(env, nil, views)
	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")

	mustGet(t, svc, post.ID)
	mustGet(t, svc, post.ID)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.FlushViews(ctx, 500); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, 期望 context.Canceled", err)
	}
	if got := views.Pending(post.ID); got != 2 {
		t.Fatalf("取消后 pending = %d, 期望 2", got)
	}
	if got := postViewCount(t, env, post.ID); got != 0 {
		t.Fatalf("取消后 DB = %d, 期望 0", got)
	}

	// 恢复后照常落库。
	if _, err := svc.FlushViews(context.Background(), 500); err != nil {
		t.Fatalf("恢复 flush 失败: %v", err)
	}
	if got := postViewCount(t, env, post.ID); got != 2 {
		t.Fatalf("恢复后 DB = %d, 期望 2", got)
	}
}
