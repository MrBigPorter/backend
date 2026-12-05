package repository_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

func createComment(t *testing.T, conn *gorm.DB, userID, postID uint, content, status string) *models.Comment {
	t.Helper()

	comment := models.Comment{
		Content: content,
		PostID:  postID,
		UserID:  userID,
		Status:  status,
	}
	if err := conn.Create(&comment).Error; err != nil {
		t.Fatalf("创建测试评论失败: %v", err)
	}
	return &comment
}

func TestCommentRepositoryCreateAndFindByID(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "文章")

	t.Run("创建后能查到作者", func(t *testing.T) {
		comment := &models.Comment{
			Content: "你好",
			PostID:  post.ID,
			UserID:  user.ID,
			Status:  models.CommentStatusApproved,
		}
		if err := repo.Create(context.Background(), comment); err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		if comment.ID == 0 {
			t.Fatal("评论 ID 没有被回填")
		}

		got, err := repo.FindByID(context.Background(), comment.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Content != "你好" || got.PostID != post.ID {
			t.Fatalf("字段不对: %+v", got)
		}
		if got.User.ID != user.ID || got.User.Username != "alice" {
			t.Fatalf("作者投影不对: %+v", got.User)
		}
	})

	t.Run("内容里的 SQL 只是普通文本", func(t *testing.T) {
		content := "x'); DROP TABLE comments; --"
		comment := createComment(t, conn, user.ID, post.ID, content, models.CommentStatusApproved)

		got, err := repo.FindByID(context.Background(), comment.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Content != content {
			t.Fatalf("content = %q, 期望原样保存 %q", got.Content, content)
		}

		// 表还在，后面的查询没有坏。
		if _, _, err := repo.ListApprovedByPost(context.Background(), post.ID, 10, 0); err != nil {
			t.Fatalf("comments 表被破坏: %v", err)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindByID(context.Background(), 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

func TestCommentRepositoryFindForAuth(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "文章")
	comment := createComment(t, conn, user.ID, post.ID, "内容", models.CommentStatusApproved)

	got, err := repo.FindForAuth(context.Background(), comment.ID)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got.ID != comment.ID || got.UserID != user.ID {
		t.Fatalf("id/user_id 不对: %+v", got)
	}
	// 只选 id、user_id：正文、状态和作者都不应该被读出来。
	if got.Content != "" || got.Status != "" {
		t.Fatalf("权限查询不应读取正文/状态: %+v", got)
	}
	if got.User.ID != 0 || got.User.Username != "" {
		t.Fatalf("权限查询不应加载作者: %+v", got.User)
	}

	_, err = repo.FindForAuth(context.Background(), 999999)
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("err = %v, 期望 ErrNotFound", err)
	}
}

func TestCommentRepositoryListApprovedByPost(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")
	post := createPost(t, conn, alice.ID, "文章")
	otherPost := createPost(t, conn, alice.ID, "另一篇")

	comments, total, err := repo.ListApprovedByPost(context.Background(), post.ID, 10, 0)
	if err != nil {
		t.Fatalf("空列表查询失败: %v", err)
	}
	if comments == nil {
		t.Fatal("空列表应为 []，不是 nil")
	}
	if len(comments) != 0 || total != 0 {
		t.Fatalf("空表返回 %d 条 total=%d", len(comments), total)
	}

	first := createComment(t, conn, alice.ID, post.ID, "第一条", models.CommentStatusApproved)
	createComment(t, conn, bob.ID, post.ID, "待审核", models.CommentStatusPending)
	createComment(t, conn, bob.ID, post.ID, "已拒绝", models.CommentStatusRejected)
	second := createComment(t, conn, bob.ID, post.ID, "第二条", models.CommentStatusApproved)
	createComment(t, conn, alice.ID, otherPost.ID, "别的文章", models.CommentStatusApproved)
	deleted := createComment(t, conn, alice.ID, post.ID, "已删除", models.CommentStatusApproved)
	if err := conn.Delete(&models.Comment{}, deleted.ID).Error; err != nil {
		t.Fatalf("软删除失败: %v", err)
	}

	t.Run("只返回 approved 且未软删，count 与列表同条件", func(t *testing.T) {
		comments, total, err := repo.ListApprovedByPost(context.Background(), post.ID, 10, 0)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 2 {
			t.Fatalf("total = %d, 期望 2（pending/rejected/软删/别的文章都不计）", total)
		}
		if len(comments) != 2 {
			t.Fatalf("返回 %d 条, 期望 2: %+v", len(comments), comments)
		}
		// created_at ASC, id ASC：先发的在前。
		if comments[0].ID != first.ID || comments[1].ID != second.ID {
			t.Fatalf("排序不对: %d, %d", comments[0].ID, comments[1].ID)
		}
		if comments[0].User.Username != "alice" || comments[1].User.Username != "bob" {
			t.Fatalf("作者没有加载: %+v, %+v", comments[0].User, comments[1].User)
		}
	})

	t.Run("分页窗口与越界", func(t *testing.T) {
		page1, total, err := repo.ListApprovedByPost(context.Background(), post.ID, 1, 0)
		if err != nil {
			t.Fatalf("第一页查询失败: %v", err)
		}
		if total != 2 || len(page1) != 1 || page1[0].ID != first.ID {
			t.Fatalf("第一页不对: total=%d %+v", total, page1)
		}

		page2, total, err := repo.ListApprovedByPost(context.Background(), post.ID, 1, 1)
		if err != nil {
			t.Fatalf("第二页查询失败: %v", err)
		}
		if total != 2 || len(page2) != 1 || page2[0].ID != second.ID {
			t.Fatalf("第二页不对: total=%d %+v", total, page2)
		}

		empty, total, err := repo.ListApprovedByPost(context.Background(), post.ID, 1, 99)
		if err != nil {
			t.Fatalf("越界页查询失败: %v", err)
		}
		if total != 2 || empty == nil || len(empty) != 0 {
			t.Fatalf("越界页应为 [] 且 total=2，得到 %#v total=%d", empty, total)
		}
	})
}

func TestCommentRepositoryDelete(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")
	post := createPost(t, conn, alice.ID, "文章")
	comment := createComment(t, conn, alice.ID, post.ID, "要删除的评论", models.CommentStatusApproved)

	t.Run("不是作者删不掉", func(t *testing.T) {
		rows, err := repo.Delete(context.Background(), comment.ID, bob.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}

		if _, err := repo.FindByID(context.Background(), comment.ID); err != nil {
			t.Fatalf("评论不应被删除: %v", err)
		}
	})

	t.Run("作者删除是软删除", func(t *testing.T) {
		rows, err := repo.Delete(context.Background(), comment.ID, alice.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("RowsAffected = %d, 期望 1", rows)
		}

		_, err = repo.FindByID(context.Background(), comment.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("删除后 err = %v, 期望 ErrNotFound", err)
		}

		// 行还在，只是 deleted_at 有值。
		var count int64
		if err := conn.Unscoped().Model(&models.Comment{}).
			Where("id = ? AND deleted_at IS NOT NULL", comment.ID).
			Count(&count).Error; err != nil {
			t.Fatalf("统计失败: %v", err)
		}
		if count != 1 {
			t.Fatalf("软删除行数 = %d, 期望 1", count)
		}
	})

	t.Run("重复删除", func(t *testing.T) {
		rows, err := repo.Delete(context.Background(), comment.ID, alice.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}
	})
}

// TestCommentRepositoryConcurrentDelete 模拟两个请求同时删同一条评论：
// 只能有一个成功，另一个返回 0 行，不能报错。
func TestCommentRepositoryConcurrentDelete(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	alice := createUser(t, conn, "alice")
	post := createPost(t, conn, alice.ID, "文章")
	comment := createComment(t, conn, alice.ID, post.ID, "并发删除", models.CommentStatusApproved)

	const workers = 2

	start := make(chan struct{})
	errs := make(chan error, workers)
	rowsCh := make(chan int64, workers)
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rows, err := repo.Delete(context.Background(), comment.ID, alice.ID)
			if err != nil {
				errs <- err
				return
			}
			rowsCh <- rows
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(rowsCh)

	for err := range errs {
		t.Fatalf("并发删除失败: %v", err)
	}

	var total int64
	for rows := range rowsCh {
		total += rows
	}
	if total != 1 {
		t.Fatalf("总删除行数 = %d, 期望 1", total)
	}
}

func TestCommentRepositoryContextCanceled(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "文章")
	comment := createComment(t, conn, user.ID, post.ID, "内容", models.CommentStatusApproved)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := repo.FindByID(ctx, comment.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("FindByID err = %v, 期望 context.Canceled", err)
	}
	if _, err := repo.FindForAuth(ctx, comment.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("FindForAuth err = %v, 期望 context.Canceled", err)
	}
	if _, _, err := repo.ListApprovedByPost(ctx, post.ID, 10, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListApprovedByPost err = %v, 期望 context.Canceled", err)
	}
	if err := repo.Create(ctx, &models.Comment{}); err == nil {
		t.Fatal("取消的 context 不应写入成功")
	}
	if rows, err := repo.Delete(ctx, comment.ID, user.ID); err == nil || rows != 0 {
		t.Fatalf("Delete rows = %d, err = %v, 期望失败且 0 行", rows, err)
	}
}

func TestCommentRepositoryDatabaseUnavailable(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "文章")

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取连接池失败: %v", err)
	}
	sqlDB.Close()

	got, _, err := repo.ListApprovedByPost(context.Background(), post.ID, 10, 0)
	if err == nil {
		t.Fatal("连接池已关闭，查询应该失败")
	}
	if got != nil {
		t.Fatalf("失败时不应返回数据: %+v", got)
	}
}
