package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/cache"
	"blog/repository"

	"go.uber.org/goleak"
)

// waitCtx 模拟一次依赖调用：要么在 d 后成功，要么随 ctx 取消提前返回。
func waitCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// 四个独立任务各耗时 100ms，并发总耗时应该接近 100ms 而不是 400ms。
func TestRunParallelTasksFourDependencies(t *testing.T) {
	const n = 4
	var finished atomic.Int64
	tasks := make([]parallelTask, n)
	for i := range tasks {
		tasks[i] = parallelTask{run: func(ctx context.Context) error {
			if err := waitCtx(ctx, 100*time.Millisecond); err != nil {
				return err
			}
			finished.Add(1)
			return nil
		}}
	}

	start := time.Now()
	if err := runParallelTasks(context.Background(), time.Second, tasks...); err != nil {
		t.Fatalf("runParallelTasks 失败: %v", err)
	}
	elapsed := time.Since(start)

	if got := finished.Load(); got != n {
		t.Fatalf("完成任务数 = %d，期望 %d", got, n)
	}
	if elapsed >= 250*time.Millisecond {
		t.Fatalf("四个 100ms 任务总耗时 %s，期望接近 100ms（串行约 400ms）", elapsed)
	}
}

// 一个必选任务卡住超过超时时间：整体在约 300ms 返回 deadline，其他任务被取消并退出。
func TestRunParallelTasksTimeoutCancelsAll(t *testing.T) {
	defer goleak.VerifyNone(t)

	var canceled atomic.Int64
	blocked := func(ctx context.Context) error {
		<-ctx.Done()
		canceled.Add(1)
		return ctx.Err()
	}

	start := time.Now()
	err := runParallelTasks(context.Background(), 100*time.Millisecond,
		parallelTask{run: blocked},
		parallelTask{run: blocked},
	)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时错误 = %v，期望 context.DeadlineExceeded", err)
	}
	if got := canceled.Load(); got != 2 {
		t.Fatalf("被取消任务数 = %d，期望 2", got)
	}
	if elapsed < 100*time.Millisecond || elapsed >= 500*time.Millisecond {
		t.Fatalf("超时返回耗时 = %s，期望约 100ms", elapsed)
	}
}

// 一个必选任务失败：其他任务收到 context 取消，Wait 返回失败任务的错误。
func TestRunParallelTasksRequiredErrorCancelsOthers(t *testing.T) {
	defer goleak.VerifyNone(t)

	boom := errors.New("查询失败")
	otherStarted := make(chan struct{})
	otherCanceled := make(chan struct{})

	err := runParallelTasks(context.Background(), time.Second,
		parallelTask{run: func(ctx context.Context) error {
			close(otherStarted)
			<-ctx.Done()
			close(otherCanceled)
			return ctx.Err()
		}},
		parallelTask{run: func(ctx context.Context) error {
			<-otherStarted
			return boom
		}},
	)

	if !errors.Is(err, boom) {
		t.Fatalf("错误 = %v，期望 %v", err, boom)
	}
	select {
	case <-otherCanceled:
	default:
		t.Fatal("必选任务失败后，另一个任务没有被取消")
	}
}

// 可选任务失败被忽略，整体仍然成功。
func TestRunParallelTasksOptionalFailureDegrades(t *testing.T) {
	var optionalRan atomic.Bool
	err := runParallelTasks(context.Background(), time.Second,
		parallelTask{run: func(ctx context.Context) error { return nil }},
		parallelTask{optional: true, run: func(ctx context.Context) error {
			optionalRan.Store(true)
			return errors.New("可选查询失败")
		}},
	)
	if err != nil {
		t.Fatalf("可选任务失败不应返回错误: %v", err)
	}
	if !optionalRan.Load() {
		t.Fatal("可选任务没有执行")
	}
}

// 上游 context 取消会传导到所有子任务。
func TestRunParallelTasksParentCancelPropagates(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	var running atomic.Int64
	task := func(taskCtx context.Context) error {
		running.Add(1)
		started <- struct{}{}
		<-taskCtx.Done()
		return taskCtx.Err()
	}

	go func() {
		<-started
		<-started
		cancel()
	}()

	err := runParallelTasks(ctx, time.Second,
		parallelTask{run: task},
		parallelTask{run: task},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("错误 = %v，期望 context.Canceled", err)
	}
	if got := running.Load(); got != 2 {
		t.Fatalf("启动任务数 = %d，期望 2", got)
	}
}

// detailFakeRepo 只覆盖公开详情用到的三个查询，其余方法由嵌入的接口兜底。
type detailFakeRepo struct {
	repository.PostRepository
	articleDelay time.Duration
	tagDelay     time.Duration
	authorCalls  atomic.Int32
	tagCalls     atomic.Int32
	metaCalls    atomic.Int32
}

func (r *detailFakeRepo) FindPublishedWithAuthor(ctx context.Context, id uint) (*models.Post, error) {
	r.authorCalls.Add(1)
	if err := waitCtx(ctx, r.articleDelay); err != nil {
		return nil, err
	}
	return &models.Post{
		ID: id, Title: "并发详情", Content: "正文", UserID: 7,
		Status: models.PostStatusPublished,
		User:   models.UserPublic{ID: 7, Username: "alice", Nickname: "Alice", AvatarURL: "/a.png"},
	}, nil
}

func (r *detailFakeRepo) FindPostTags(ctx context.Context, _ uint) ([]models.Tag, error) {
	r.tagCalls.Add(1)
	if err := waitCtx(ctx, r.tagDelay); err != nil {
		return nil, err
	}
	return []models.Tag{{Name: "go"}, {Name: "redis"}}, nil
}

func (r *detailFakeRepo) FindPublishedMeta(context.Context, uint) (*repository.PostCacheMeta, error) {
	r.metaCalls.Add(1)
	return &repository.PostCacheMeta{ViewCount: 42, Username: "alice2", Nickname: "Alice2", AvatarURL: "/b.png"}, nil
}

// 缓存未命中时两个查询并发，约 100ms 返回且作者/标签正确；
// 第二次命中缓存只走 FindPublishedMeta，不再触发并发查询。
func TestGetDetailParallelQueries(t *testing.T) {
	repo := &detailFakeRepo{articleDelay: 100 * time.Millisecond, tagDelay: 100 * time.Millisecond}
	memCache := newFakeCache()
	svc := NewPostService(repo).WithCache(memCache)

	start := time.Now()
	post, err := svc.Get(context.Background(), 99)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}
	if elapsed >= 250*time.Millisecond {
		t.Fatalf("缓存未命中耗时 %v，未并发（串行约 200ms）", elapsed)
	}
	if post.Title != "并发详情" || post.User.Username != "alice" || post.User.AvatarURL != "/a.png" {
		t.Fatalf("作者或正文不对: %+v", post)
	}
	if len(post.Tags) != 2 || post.Tags[0].Name != "go" || post.Tags[1].Name != "redis" {
		t.Fatalf("标签不对: %+v", post.Tags)
	}
	if !memCache.has(cache.PostDetailKey(99)) {
		t.Fatal("缓存未回填")
	}

	cached, err := svc.Get(context.Background(), 99)
	if err != nil {
		t.Fatalf("缓存命中 Get 失败: %v", err)
	}
	if repo.metaCalls.Load() != 1 || repo.authorCalls.Load() != 1 || repo.tagCalls.Load() != 1 {
		t.Fatalf("调用次数 meta=%d author=%d tag=%d，命中缓存不应再查作者/标签",
			repo.metaCalls.Load(), repo.authorCalls.Load(), repo.tagCalls.Load())
	}
	if cached.ViewCount != 42 || cached.User.Username != "alice2" || len(cached.Tags) != 2 {
		t.Fatalf("缓存命中返回不对: %+v", cached)
	}
}
