package repository_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

func createPost(t *testing.T, conn *gorm.DB, userID uint, title string) *models.Post {
	t.Helper()

	post := models.Post{
		Title:   title,
		Content: "content-" + title,
		UserID:  userID,
	}
	if err := conn.Create(&post).Error; err != nil {
		t.Fatalf("创建测试文章失败: %v", err)
	}
	return &post
}

func TestPostRepositoryCreateAndFindByID(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")

	t.Run("创建后能查到作者", func(t *testing.T) {
		post := &models.Post{
			Title:   "标题",
			Content: "正文",
			UserID:  user.ID,
		}
		if err := repo.Create(context.Background(), post); err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		if post.ID == 0 {
			t.Fatal("文章 ID 没有被回填")
		}

		got, err := repo.FindByID(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Title != "标题" || got.Content != "正文" {
			t.Fatalf("字段不对: %+v", got)
		}
		if got.UserID != user.ID {
			t.Fatalf("user_id = %d, 期望 %d", got.UserID, user.ID)
		}
		if got.User.ID != user.ID || got.User.Username != "alice" {
			t.Fatalf("作者投影不对: %+v", got.User)
		}
	})

	t.Run("标题里的 SQL 只是普通文本", func(t *testing.T) {
		title := "x'); DROP TABLE posts; --"
		post := createPost(t, conn, user.ID, title)

		got, err := repo.FindByID(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Title != title {
			t.Fatalf("title = %q, 期望原样保存 %q", got.Title, title)
		}

		// 表还在，后面的查询没有坏。
		if _, err := repo.List(context.Background()); err != nil {
			t.Fatalf("posts 表被破坏: %v", err)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindByID(context.Background(), 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

func TestPostRepositoryList(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")

	posts, err := repo.List(context.Background())
	if err != nil {
		t.Fatalf("空列表查询失败: %v", err)
	}
	if posts == nil {
		t.Fatal("空列表应为 []，不是 nil")
	}
	if len(posts) != 0 {
		t.Fatalf("空表返回了 %d 条", len(posts))
	}

	first := createPost(t, conn, user.ID, "第一篇")
	second := createPost(t, conn, user.ID, "第二篇")

	posts, err = repo.List(context.Background())
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("返回 %d 条, 期望 2", len(posts))
	}
	// created_at DESC, id DESC：后创建的排前面。
	if posts[0].ID != second.ID || posts[1].ID != first.ID {
		t.Fatalf("排序不对: %d, %d", posts[0].ID, posts[1].ID)
	}
	for _, p := range posts {
		if p.User.Username != "alice" {
			t.Fatalf("作者没有加载: %+v", p.User)
		}
	}
}

func TestPostRepositoryFindForAuth(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "标题")

	got, err := repo.FindForAuth(context.Background(), post.ID)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got.ID != post.ID || got.UserID != user.ID {
		t.Fatalf("id/user_id 不对: %+v", got)
	}
	// 只选 id、user_id：正文和作者都不应该被读出来。
	if got.Title != "" || got.Content != "" {
		t.Fatalf("权限查询不应读取正文: %+v", got)
	}
	if got.User.ID != 0 || got.User.Username != "" {
		t.Fatalf("权限查询不应加载作者: %+v", got.User)
	}

	_, err = repo.FindForAuth(context.Background(), 999999)
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("err = %v, 期望 ErrNotFound", err)
	}
}

func TestPostRepositoryUpdateFields(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "旧标题")

	t.Run("只改传入的字段", func(t *testing.T) {
		rows, err := repo.UpdateFields(context.Background(), post.ID, user.ID, map[string]any{
			"title": "新标题",
		})
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("RowsAffected = %d, 期望 1", rows)
		}

		got, err := repo.FindByID(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Title != "新标题" {
			t.Fatalf("title = %q", got.Title)
		}
		// content 没传，就不能被改。
		if got.Content != "content-旧标题" {
			t.Fatalf("content 被误改: %q", got.Content)
		}
	})

	t.Run("不是作者更新不到", func(t *testing.T) {
		other := createUser(t, conn, "bob")

		rows, err := repo.UpdateFields(context.Background(), post.ID, other.ID, map[string]any{
			"title": "被别人改",
		})
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		rows, err := repo.UpdateFields(context.Background(), 999999, user.ID, map[string]any{
			"title": "不存在",
		})
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}
	})
}

// TestPostRepositoryConcurrentUpdate 复现并发丢字段场景：
// 两个 goroutine 同时改同一篇文章的 title 和 content。
// 如果 UpdateFields 退化成 Save，后写的一方会用旧快照覆盖另一字段。
func TestPostRepositoryConcurrentUpdate(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "初始标题")

	const rounds = 50

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup

	update := func(field, prefix string) {
		defer wg.Done()
		<-start
		for i := 0; i < rounds; i++ {
			rows, err := repo.UpdateFields(context.Background(), post.ID, user.ID, map[string]any{
				field: fmt.Sprintf("%s-%d", prefix, i),
			})
			if err != nil {
				errs <- fmt.Errorf("%s 第 %d 轮: %w", field, i, err)
				return
			}
			if rows != 1 {
				errs <- fmt.Errorf("%s 第 %d 轮 RowsAffected = %d", field, i, rows)
				return
			}
		}
	}

	wg.Add(2)
	go update("title", "title")
	go update("content", "content")
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("并发更新失败: %v", err)
	}

	got, err := repo.FindByID(context.Background(), post.ID)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	// 两个 goroutine 的最后一轮都写入了，字段不能互相覆盖。
	if got.Title != fmt.Sprintf("title-%d", rounds-1) {
		t.Fatalf("title = %q, 期望 title-%d", got.Title, rounds-1)
	}
	if got.Content != fmt.Sprintf("content-%d", rounds-1) {
		t.Fatalf("content = %q, 期望 content-%d", got.Content, rounds-1)
	}
}

func TestPostRepositoryDelete(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")
	other := createUser(t, conn, "bob")
	post := createPost(t, conn, user.ID, "要删除的文章")

	t.Run("不是作者删不掉", func(t *testing.T) {
		rows, err := repo.Delete(context.Background(), post.ID, other.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}

		if _, err := repo.FindByID(context.Background(), post.ID); err != nil {
			t.Fatalf("文章不应被删除: %v", err)
		}
	})

	t.Run("作者删除", func(t *testing.T) {
		rows, err := repo.Delete(context.Background(), post.ID, user.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("RowsAffected = %d, 期望 1", rows)
		}

		_, err = repo.FindByID(context.Background(), post.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("删除后 err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("重复删除", func(t *testing.T) {
		rows, err := repo.Delete(context.Background(), post.ID, user.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}
	})
}

func TestPostRepositoryContextCanceled(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "标题")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := repo.FindByID(ctx, post.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("FindByID err = %v, 期望 context.Canceled", err)
	}
	if _, err := repo.FindForAuth(ctx, post.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("FindForAuth err = %v, 期望 context.Canceled", err)
	}
	if _, err := repo.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("List err = %v, 期望 context.Canceled", err)
	}
	if rows, err := repo.UpdateFields(ctx, post.ID, user.ID, map[string]any{"title": "x"}); err == nil || rows != 0 {
		t.Fatalf("UpdateFields rows = %d, err = %v, 期望失败且 0 行", rows, err)
	}
	if rows, err := repo.Delete(ctx, post.ID, user.ID); err == nil || rows != 0 {
		t.Fatalf("Delete rows = %d, err = %v, 期望失败且 0 行", rows, err)
	}
}

func TestPostRepositoryDatabaseUnavailable(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取连接池失败: %v", err)
	}
	sqlDB.Close()

	got, err := repo.List(context.Background())
	if err == nil {
		t.Fatal("连接池已关闭，查询应该失败")
	}
	if got != nil {
		t.Fatalf("失败时不应返回数据: %+v", got)
	}
}
