package repository_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"blog/models"
	"blog/repository"
)

func TestLikeRepositoryAddIsIdempotent(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewLikeRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPostWithStatus(t, conn, user.ID, "标题", models.PostStatusPublished)
	ctx := context.Background()

	inserted, err := repo.Add(ctx, user.ID, post.ID)
	if err != nil {
		t.Fatalf("首次点赞失败: %v", err)
	}
	if !inserted {
		t.Fatalf("首次点赞 inserted = false, 期望 true")
	}

	inserted, err = repo.Add(ctx, user.ID, post.ID)
	if err != nil {
		t.Fatalf("重复点赞不应报错: %v", err)
	}
	if inserted {
		t.Fatalf("重复点赞 inserted = true, 期望 false")
	}

	var rows int64
	if err := conn.Table("post_likes").Where("user_id = ? AND post_id = ?", user.ID, post.ID).Count(&rows).Error; err != nil {
		t.Fatalf("统计点赞行失败: %v", err)
	}
	if rows != 1 {
		t.Fatalf("post_likes 行数 = %d, 期望 1", rows)
	}
}

func TestLikeRepositoryAddConcurrentSameUser(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewLikeRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPostWithStatus(t, conn, user.ID, "标题", models.PostStatusPublished)
	ctx := context.Background()

	const n = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	var insertedCount atomic.Int32
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			inserted, err := repo.Add(ctx, user.ID, post.ID)
			if err != nil {
				errs <- err
				return
			}
			if inserted {
				insertedCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("并发点赞返回错误: %v", err)
	}
	if got := insertedCount.Load(); got != 1 {
		t.Fatalf("并发首次插入次数 = %d, 期望 1", got)
	}

	var rows int64
	if err := conn.Table("post_likes").Where("user_id = ? AND post_id = ?", user.ID, post.ID).Count(&rows).Error; err != nil {
		t.Fatalf("统计点赞行失败: %v", err)
	}
	if rows != 1 {
		t.Fatalf("post_likes 行数 = %d, 期望 1", rows)
	}
}

func TestLikeRepositoryAddForeignKeyRace(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewLikeRepository(conn)
	user := createUser(t, conn, "alice")

	// 文章不存在（模拟校验后被物理删除的竞态）：插入触发 post_id 外键错误。
	_, err := repo.Add(context.Background(), user.ID, 999999)
	if err == nil {
		t.Fatalf("给不存在文章点赞应返回错误")
	}
	if !repository.IsPostForeignKeyViolation(err) {
		t.Fatalf("err = %v, 期望被识别为 post_likes_post_id_fkey 外键冲突", err)
	}
}

func TestLikeRepositoryPublishedLikeCountRejectsUnavailable(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewLikeRepository(conn)
	user := createUser(t, conn, "alice")
	ctx := context.Background()

	published := createPostWithStatus(t, conn, user.ID, "已发布", models.PostStatusPublished)
	if err := conn.Model(&models.Post{}).Where("id = ?", published.ID).Update("like_count", 7).Error; err != nil {
		t.Fatalf("写入 like_count 失败: %v", err)
	}
	got, err := repo.PublishedLikeCount(ctx, published.ID)
	if err != nil {
		t.Fatalf("读取已发布文章点赞数失败: %v", err)
	}
	if got != 7 {
		t.Fatalf("like_count = %d, 期望 7", got)
	}

	draft := createPostWithStatus(t, conn, user.ID, "草稿", models.PostStatusDraft)
	deleted := createPostWithStatus(t, conn, user.ID, "已删", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)

	for _, tc := range []struct {
		name string
		id   uint
	}{
		{"草稿", draft.ID},
		{"已软删", deleted.ID},
		{"不存在", 999999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := repo.PublishedLikeCount(ctx, tc.id); !errors.Is(err, repository.ErrNotFound) {
				t.Fatalf("err = %v, 期望 repository.ErrNotFound", err)
			}
		})
	}
}

func TestLikeRepositoryBatchIncrementLikeCount(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewLikeRepository(conn)
	user := createUser(t, conn, "alice")
	ctx := context.Background()

	likeCount := func(id uint) int64 {
		t.Helper()
		var row models.Post
		if err := conn.Unscoped().Select("like_count").First(&row, id).Error; err != nil {
			t.Fatalf("读取文章 %d 失败: %v", id, err)
		}
		return row.LikeCount
	}

	postA := createPostWithStatus(t, conn, user.ID, "A", models.PostStatusPublished)
	postB := createPostWithStatus(t, conn, user.ID, "B", models.PostStatusPublished)

	if err := repo.BatchIncrementLikeCount(ctx, map[uint]int64{
		postA.ID: 5,
		postB.ID: 10,
	}); err != nil {
		t.Fatalf("批量增加失败: %v", err)
	}
	if got := likeCount(postA.ID); got != 5 {
		t.Fatalf("A like_count = %d, 期望 5", got)
	}
	if got := likeCount(postB.ID); got != 10 {
		t.Fatalf("B like_count = %d, 期望 10", got)
	}

	// 累加而非覆盖，并跳过已软删文章、忽略不存在的 ID。
	deleted := createPostWithStatus(t, conn, user.ID, "已删", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)

	if err := repo.BatchIncrementLikeCount(ctx, map[uint]int64{
		postA.ID:   3,
		deleted.ID: 9,
		999999:     100,
	}); err != nil {
		t.Fatalf("第二批批量增加失败: %v", err)
	}
	if got := likeCount(postA.ID); got != 8 {
		t.Fatalf("A like_count = %d, 期望 8", got)
	}
	if got := likeCount(deleted.ID); got != 0 {
		t.Fatalf("已删除文章 like_count = %d, 期望 0", got)
	}

	// 空 map 在发 SQL 前就返回，即使 ctx 已取消也不报错。
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := repo.BatchIncrementLikeCount(canceled, nil); err != nil {
		t.Fatalf("nil map err = %v, 期望 nil", err)
	}
	if err := repo.BatchIncrementLikeCount(canceled, map[uint]int64{}); err != nil {
		t.Fatalf("空 map err = %v, 期望 nil", err)
	}
}

func TestLikeRepositoryBatchIncrementLikeCountCanceled(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewLikeRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPostWithStatus(t, conn, user.ID, "标题", models.PostStatusPublished)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := repo.BatchIncrementLikeCount(ctx, map[uint]int64{post.ID: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("BatchIncrementLikeCount err = %v, 期望 context.Canceled", err)
	}
}
