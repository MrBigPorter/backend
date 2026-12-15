package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"blog/models"
	"blog/pkg/counter"
	"blog/repository"
)

func newTestLikeService(env *postTestEnv, repo repository.LikeRepository) *LikeService {
	if repo == nil {
		repo = repository.NewLikeRepository(env.db)
	}
	return NewLikeService(repo)
}

// postLikeCount 从库里读真实 like_count（含软删行）。
func postLikeCount(t *testing.T, env *postTestEnv, id uint) int64 {
	t.Helper()

	var p models.Post
	if err := env.db.Unscoped().Select("like_count").First(&p, id).Error; err != nil {
		t.Fatalf("读取文章 %d 的 like_count 失败: %v", id, err)
	}
	return p.LikeCount
}

func TestLikeRepeatedBySameUserIsIdempotent(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	user := mustCreateUser(t, env, "alice")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")
	ctx := context.Background()

	first, err := svc.Like(ctx, user.ID, post.ID)
	if err != nil {
		t.Fatalf("首次点赞失败: %v", err)
	}
	if !first.Liked || first.LikeCount != 1 {
		t.Fatalf("首次返回 = %+v, 期望 liked=true like_count=1", first)
	}

	second, err := svc.Like(ctx, user.ID, post.ID)
	if err != nil {
		t.Fatalf("重复点赞失败: %v", err)
	}
	if !second.Liked || second.LikeCount != 1 {
		t.Fatalf("重复返回 = %+v, 期望 liked=true like_count=1（不重复计数）", second)
	}
	if got := svc.counts.Pending(post.ID); got != 1 {
		t.Fatalf("pending = %d, 期望 1", got)
	}

	if _, err := svc.FlushAllLikes(ctx, 500); err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if got := postLikeCount(t, env, post.ID); got != 1 {
		t.Fatalf("DB like_count = %d, 期望 1", got)
	}
}

func TestLikeConcurrentSameUserCountsOnce(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	user := mustCreateUser(t, env, "alice")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")
	ctx := context.Background()

	const n = 20
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := svc.Like(ctx, user.ID, post.ID)
			if err != nil {
				errs <- err
				return
			}
			if !res.Liked {
				errs <- fmt.Errorf("liked = false")
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("并发点赞返回错误: %v", err)
	}
	if got := svc.counts.Pending(post.ID); got != 1 {
		t.Fatalf("并发后 pending = %d, 期望 1", got)
	}
	if _, err := svc.FlushAllLikes(ctx, 500); err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if got := postLikeCount(t, env, post.ID); got != 1 {
		t.Fatalf("DB like_count = %d, 期望 1", got)
	}
}

func TestLikeConcurrentDistinctUsersNoLoss(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	author := mustCreateUser(t, env, "author")
	post := mustCreatePost(t, env, author.ID, "标题", "内容")
	ctx := context.Background()

	const n = 100
	users := make([]*models.User, 0, n)
	for i := 0; i < n; i++ {
		users = append(users, mustCreateUser(t, env, fmt.Sprintf("user%d", i)))
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for _, u := range users {
		wg.Add(1)
		go func(userID uint) {
			defer wg.Done()
			<-start
			_, err := svc.Like(ctx, userID, post.ID)
			errs <- err
		}(u.ID)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("并发点赞返回错误: %v", err)
		}
	}
	if got := svc.counts.Pending(post.ID); got != n {
		t.Fatalf("并发后 pending = %d, 期望 %d", got, n)
	}
	if _, err := svc.FlushAllLikes(ctx, 500); err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if got := postLikeCount(t, env, post.ID); got != n {
		t.Fatalf("DB like_count = %d, 期望 %d", got, n)
	}
	if got := svc.counts.Pending(post.ID); got != 0 {
		t.Fatalf("flush 后 pending = %d, 期望 0", got)
	}
}

func TestLikeConcurrentWithFlushNoLoss(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	author := mustCreateUser(t, env, "author")
	post := mustCreatePost(t, env, author.ID, "标题", "内容")
	ctx := context.Background()

	const n = 100
	users := make([]*models.User, 0, n)
	for i := 0; i < n; i++ {
		users = append(users, mustCreateUser(t, env, fmt.Sprintf("user%d", i)))
	}

	done := make(chan struct{})
	flushErr := make(chan error, 1)
	go func() {
		for {
			select {
			case <-done:
				flushErr <- nil
				return
			default:
				if _, err := svc.FlushLikes(ctx, 1); err != nil {
					flushErr <- err
					return
				}
			}
		}
	}()

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for _, u := range users {
		wg.Add(1)
		go func(userID uint) {
			defer wg.Done()
			<-start
			_, err := svc.Like(ctx, userID, post.ID)
			errs <- err
		}(u.ID)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("并发点赞返回错误: %v", err)
		}
	}

	close(done)
	if err := <-flushErr; err != nil {
		t.Fatalf("并发 flush 返回错误: %v", err)
	}
	if _, err := svc.FlushAllLikes(ctx, 500); err != nil {
		t.Fatalf("收尾 flush 失败: %v", err)
	}
	total := postLikeCount(t, env, post.ID) + svc.counts.Pending(post.ID)
	if total != n {
		t.Fatalf("DB + pending = %d, 期望 %d（计数不能丢失或重复）", total, n)
	}
	if got := svc.counts.Pending(post.ID); got != 0 {
		t.Fatalf("收尾 flush 后 pending = %d, 期望 0", got)
	}
}

func TestLikeRejectsUnavailablePost(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	user := mustCreateUser(t, env, "alice")
	ctx := context.Background()

	draft := mustCreateDraftPost(t, env, user.ID, "草稿", "内容")
	deleted := mustCreatePost(t, env, user.ID, "已删", "内容")
	if err := env.db.Where("id = ?", deleted.ID).Delete(&models.Post{}).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}

	for _, tc := range []struct {
		name string
		id   uint
	}{
		{"草稿", draft.ID},
		{"已软删", deleted.ID},
		{"不存在", 999999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Like(ctx, user.ID, tc.id); !errors.Is(err, ErrPostNotFound) {
				t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
			}
			if got := svc.counts.Pending(tc.id); got != 0 {
				t.Fatalf("不可用文章也计数了: pending = %d", got)
			}
		})
	}

	var rows int64
	if err := env.db.Table("post_likes").Count(&rows).Error; err != nil {
		t.Fatalf("统计点赞行失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("不可用文章写入了 %d 行点赞", rows)
	}
}

func TestLikeInvalidInput(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	ctx := context.Background()

	for _, tc := range []struct {
		name   string
		userID uint
		postID uint
	}{
		{"userID 为 0", 0, 1},
		{"postID 为 0", 1, 0},
		{"都为 0", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Like(ctx, tc.userID, tc.postID); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, 期望 ErrInvalidInput", err)
			}
		})
	}
}

func TestLikeResultCountIncludesPending(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	user := mustCreateUser(t, env, "alice")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")
	ctx := context.Background()

	if err := env.db.Model(&models.Post{}).Where("id = ?", post.ID).Update("like_count", 5).Error; err != nil {
		t.Fatalf("写入初始 like_count 失败: %v", err)
	}

	first, err := svc.Like(ctx, user.ID, post.ID)
	if err != nil {
		t.Fatalf("点赞失败: %v", err)
	}
	if first.LikeCount != 6 {
		t.Fatalf("首次返回 like_count = %d, 期望 6（DB 5 + pending 1）", first.LikeCount)
	}
	if got := postLikeCount(t, env, post.ID); got != 5 {
		t.Fatalf("请求线程直接写库了: DB like_count = %d, 期望 5", got)
	}

	if _, err := svc.FlushAllLikes(ctx, 500); err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if got := postLikeCount(t, env, post.ID); got != 6 {
		t.Fatalf("flush 后 DB like_count = %d, 期望 6", got)
	}

	other := mustCreateUser(t, env, "bob")
	second, err := svc.Like(ctx, other.ID, post.ID)
	if err != nil {
		t.Fatalf("他人点赞失败: %v", err)
	}
	if second.LikeCount != 7 {
		t.Fatalf("flush 后点赞返回 like_count = %d, 期望 7（DB 6 + pending 1）", second.LikeCount)
	}
	if got := postLikeCount(t, env, post.ID); got != 6 {
		t.Fatalf("DB like_count = %d, 期望仍为 6", got)
	}
}

// failingLikeFlushRepo 让 BatchIncrementLikeCount 按开关失败，其余方法走真实 repo。
type failingLikeFlushRepo struct {
	repository.LikeRepository
	fail  bool
	calls int
}

func (r *failingLikeFlushRepo) BatchIncrementLikeCount(ctx context.Context, deltas map[uint]int64) error {
	r.calls++
	if r.fail {
		return errors.New("injected flush failure")
	}
	return r.LikeRepository.BatchIncrementLikeCount(ctx, deltas)
}

func TestFlushLikesFailureRequeuesBatch(t *testing.T) {
	env := newTestPostService(t)
	repo := &failingLikeFlushRepo{LikeRepository: repository.NewLikeRepository(env.db)}
	svc := newTestLikeService(env, repo)
	author := mustCreateUser(t, env, "author")
	post := mustCreatePost(t, env, author.ID, "标题", "内容")
	u1 := mustCreateUser(t, env, "u1")
	u2 := mustCreateUser(t, env, "u2")
	ctx := context.Background()

	if _, err := svc.Like(ctx, u1.ID, post.ID); err != nil {
		t.Fatalf("u1 点赞失败: %v", err)
	}
	if _, err := svc.Like(ctx, u2.ID, post.ID); err != nil {
		t.Fatalf("u2 点赞失败: %v", err)
	}

	repo.fail = true
	n, err := svc.FlushLikes(ctx, 500)
	if err == nil {
		t.Fatal("注入故障后 flush 应返回错误")
	}
	if n != 0 {
		t.Fatalf("失败时落库文章数 = %d, 期望 0", n)
	}
	if got := svc.counts.Pending(post.ID); got != 2 {
		t.Fatalf("失败后 pending = %d, 期望整批回加为 2", got)
	}
	if got := postLikeCount(t, env, post.ID); got != 0 {
		t.Fatalf("失败后 DB = %d, 期望 0", got)
	}

	repo.fail = false
	n, err = svc.FlushLikes(ctx, 500)
	if err != nil {
		t.Fatalf("重试失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("重试落库文章数 = %d, 期望 1", n)
	}
	if got := postLikeCount(t, env, post.ID); got != 2 {
		t.Fatalf("重试后 DB = %d, 期望 2", got)
	}
	if got := svc.counts.Pending(post.ID); got != 0 {
		t.Fatalf("重试后 pending = %d, 期望 0", got)
	}
}

func TestFlushLikesBatchLimit(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	author := mustCreateUser(t, env, "author")
	ctx := context.Background()

	posts := []*models.Post{
		mustCreatePost(t, env, author.ID, "a", "内容"),
		mustCreatePost(t, env, author.ID, "b", "内容"),
		mustCreatePost(t, env, author.ID, "c", "内容"),
	}
	for i, post := range posts {
		for j := 0; j <= i; j++ { // a×1, b×2, c×3
			u := mustCreateUser(t, env, fmt.Sprintf("u%d_%d", i, j))
			if _, err := svc.Like(ctx, u.ID, post.ID); err != nil {
				t.Fatalf("点赞失败: %v", err)
			}
		}
	}

	// 上限 2：只落两篇，第三篇留到下一轮。
	n, err := svc.FlushLikes(ctx, 2)
	if err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("落库文章数 = %d, 期望 2", n)
	}
	written := 0
	for _, post := range posts {
		if postLikeCount(t, env, post.ID) > 0 {
			written++
		}
	}
	if written != 2 {
		t.Fatalf("实际写库的文章数 = %d, 期望 2", written)
	}

	n, err = svc.FlushAllLikes(ctx, 2)
	if err != nil {
		t.Fatalf("FlushAll 失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("FlushAll 落库文章数 = %d, 期望 1", n)
	}
	want := []int64{1, 2, 3}
	for i, post := range posts {
		if got := postLikeCount(t, env, post.ID); got != want[i] {
			t.Fatalf("第 %d 篇 DB = %d, 期望 %d", i, got, want[i])
		}
		if got := svc.counts.Pending(post.ID); got != 0 {
			t.Fatalf("第 %d 篇 pending = %d, 期望 0", i, got)
		}
	}
}

func TestFlushAllLikesDrainsEverything(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	author := mustCreateUser(t, env, "author")
	ctx := context.Background()

	const postCount = 5
	posts := make([]*models.Post, 0, postCount)
	for i := 0; i < postCount; i++ {
		posts = append(posts, mustCreatePost(t, env, author.ID, fmt.Sprintf("p%d", i), "内容"))
	}
	for i, post := range posts {
		for j := 0; j <= i; j++ {
			u := mustCreateUser(t, env, fmt.Sprintf("u%d_%d", i, j))
			if _, err := svc.Like(ctx, u.ID, post.ID); err != nil {
				t.Fatalf("点赞失败: %v", err)
			}
		}
	}

	n, err := svc.FlushAllLikes(ctx, 2)
	if err != nil {
		t.Fatalf("FlushAll 失败: %v", err)
	}
	if n != postCount {
		t.Fatalf("累计落库文章数 = %d, 期望 %d", n, postCount)
	}
	for i, post := range posts {
		if got := postLikeCount(t, env, post.ID); got != int64(i+1) {
			t.Fatalf("第 %d 篇 DB = %d, 期望 %d", i, got, i+1)
		}
		if got := svc.counts.Pending(post.ID); got != 0 {
			t.Fatalf("第 %d 篇 pending = %d, 期望 0", i, got)
		}
	}
}

func TestFlushLikesNoPending(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)

	n, err := svc.FlushLikes(context.Background(), 500)
	if err != nil {
		t.Fatalf("空 flush 报错: %v", err)
	}
	if n != 0 {
		t.Fatalf("空 flush 落库数 = %d, 期望 0", n)
	}
	if _, err := svc.FlushAllLikes(context.Background(), 500); err != nil {
		t.Fatalf("空 FlushAll 报错: %v", err)
	}
}

func TestFlushLikesContextCanceledRequeues(t *testing.T) {
	env := newTestPostService(t)
	svc := newTestLikeService(env, nil)
	author := mustCreateUser(t, env, "author")
	post := mustCreatePost(t, env, author.ID, "标题", "内容")
	u1 := mustCreateUser(t, env, "u1")
	u2 := mustCreateUser(t, env, "u2")
	ctx := context.Background()

	if _, err := svc.Like(ctx, u1.ID, post.ID); err != nil {
		t.Fatalf("u1 点赞失败: %v", err)
	}
	if _, err := svc.Like(ctx, u2.ID, post.ID); err != nil {
		t.Fatalf("u2 点赞失败: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.FlushLikes(canceled, 500); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, 期望 context.Canceled", err)
	}
	if got := svc.counts.Pending(post.ID); got != 2 {
		t.Fatalf("取消后 pending = %d, 期望 2", got)
	}
	if got := postLikeCount(t, env, post.ID); got != 0 {
		t.Fatalf("取消后 DB = %d, 期望 0", got)
	}

	if _, err := svc.FlushLikes(ctx, 500); err != nil {
		t.Fatalf("恢复 flush 失败: %v", err)
	}
	if got := postLikeCount(t, env, post.ID); got != 2 {
		t.Fatalf("恢复后 DB = %d, 期望 2", got)
	}
	if got := svc.counts.Pending(post.ID); got != 0 {
		t.Fatalf("恢复后 pending = %d, 期望 0", got)
	}
}

func TestFlushLikesSkipsDeletedPosts(t *testing.T) {
	env := newTestPostService(t)
	counts := counter.New()
	svc := newTestLikeService(env, nil).WithCounter(counts)
	user := mustCreateUser(t, env, "alice")
	post := mustCreatePost(t, env, user.ID, "标题", "内容")
	ctx := context.Background()

	if _, err := svc.Like(ctx, user.ID, post.ID); err != nil {
		t.Fatalf("点赞失败: %v", err)
	}
	if err := env.db.Where("id = ?", post.ID).Delete(&models.Post{}).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}

	// 已删文章的增量被消费，但 UPDATE 的 deleted_at IS NULL 挡住，不增加、不回加。
	n, err := svc.FlushLikes(ctx, 500)
	if err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("取走文章数 = %d, 期望 1", n)
	}
	if got := postLikeCount(t, env, post.ID); got != 0 {
		t.Fatalf("已删文章被计数: DB = %d", got)
	}
	if got := counts.Pending(post.ID); got != 0 {
		t.Fatalf("已删文章的 pending 被回加了: %d", got)
	}
}
