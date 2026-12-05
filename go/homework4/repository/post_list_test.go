package repository_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"blog/models"
	"blog/repository"
)

// 3.1：公开列表的 count 与分页使用同一套过滤条件。
// 可见性：只有 published 且未软删；草稿、软删既不出现在 items，也不计入 total。
func TestPostRepositoryListPublishedPaged(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")

	// 5 篇已发布，创建时间逐秒递增；后创建的排前面。
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	published := make([]*models.Post, 0, 5)
	for i := 0; i < 5; i++ {
		published = append(published, createPostAt(t, conn, alice.ID,
			fmt.Sprintf("已发布-%d", i), models.PostStatusPublished,
			base.Add(time.Duration(i)*time.Second)))
	}

	// 这两篇不可见，用来确认 total 也带着过滤条件。
	createPostWithStatus(t, conn, alice.ID, "草稿", models.PostStatusDraft)
	softDeletePost(t, conn, createPostWithStatus(t, conn, alice.ID,
		"已删除", models.PostStatusPublished))

	list := func(t *testing.T, opts repository.PostListOptions) ([]models.Post, int64) {
		t.Helper()
		posts, total, err := repo.ListPublished(context.Background(), opts)
		if err != nil {
			t.Fatalf("ListPublished 失败: %v", err)
		}
		return posts, total
	}

	t.Run("第一页", func(t *testing.T) {
		posts, total := list(t, repository.PostListOptions{Limit: 2, Offset: 0})
		if total != 5 {
			t.Fatalf("total = %d, want 5", total)
		}
		if len(posts) != 2 {
			t.Fatalf("len(items) = %d, want 2", len(posts))
		}
		if posts[0].ID != published[4].ID || posts[1].ID != published[3].ID {
			t.Fatalf("排序不对: %d, %d", posts[0].ID, posts[1].ID)
		}
	})

	t.Run("第二页", func(t *testing.T) {
		posts, total := list(t, repository.PostListOptions{Limit: 2, Offset: 2})
		if total != 5 {
			t.Fatalf("total = %d, want 5", total)
		}
		if len(posts) != 2 {
			t.Fatalf("len(items) = %d, want 2", len(posts))
		}
		if posts[0].ID != published[2].ID || posts[1].ID != published[1].ID {
			t.Fatalf("排序不对: %d, %d", posts[0].ID, posts[1].ID)
		}
	})

	t.Run("最后一页不满", func(t *testing.T) {
		posts, total := list(t, repository.PostListOptions{Limit: 2, Offset: 4})
		if total != 5 {
			t.Fatalf("total = %d, want 5", total)
		}
		if len(posts) != 1 || posts[0].ID != published[0].ID {
			t.Fatalf("最后一页不对: %+v", posts)
		}
	})

	t.Run("越界页返回空 items 与真实 total", func(t *testing.T) {
		posts, total := list(t, repository.PostListOptions{Limit: 2, Offset: 10})
		if total != 5 {
			t.Fatalf("total = %d, want 5", total)
		}
		if posts == nil || len(posts) != 0 {
			t.Fatalf("越界页应为 []，得到 %#v", posts)
		}
	})

	t.Run("摘要不含正文且带公开作者字段", func(t *testing.T) {
		posts, _ := list(t, repository.PostListOptions{Limit: 1})
		if len(posts) != 1 {
			t.Fatalf("len(items) = %d, want 1", len(posts))
		}
		if posts[0].Content != "" {
			t.Fatalf("列表不应查询 content: %q", posts[0].Content)
		}
		if posts[0].User.Username != "alice" {
			t.Fatalf("作者没有加载: %+v", posts[0].User)
		}
	})
}

// 3.2 第二步：搜索是标题的字面量包含匹配，与可见性、分页共用过滤条件。
func TestPostRepositoryListPublishedSearch(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")

	create := func(title, content, status string) *models.Post {
		t.Helper()
		post := models.Post{Title: title, Content: content, UserID: alice.ID, Status: status}
		if err := conn.Create(&post).Error; err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}
		return &post
	}

	goConcurrency := create("Go 并发入门", "正文", models.PostStatusPublished)
	goLower := create("go 语言", "正文", models.PostStatusPublished)
	percent := create("100% 覆盖率", "正文", models.PostStatusPublished)
	thousand := create("1000 篇文章", "正文", models.PostStatusPublished)
	underscore := create("a_b 命名", "正文", models.PostStatusPublished)
	axb := create("axb 命名", "正文", models.PostStatusPublished)
	backslash := create(`反斜杠 \ 测试`, "正文", models.PostStatusPublished)
	injection := create(`SQL 注入 ' OR 1=1 --`, "正文", models.PostStatusPublished)
	// 正文含「并发」但标题不含：用来确认「只匹配标题」没有被误写成匹配正文。
	create("只有正文", "并发 在这里", models.PostStatusPublished)
	create("并发草稿", "正文", models.PostStatusDraft)
	softDeletePost(t, conn, create("并发已删除", "正文", models.PostStatusPublished))

	list := func(t *testing.T, query string) ([]models.Post, int64) {
		t.Helper()
		posts, total, err := repo.ListPublished(context.Background(), repository.PostListOptions{
			Query: query,
			Limit: 10,
		})
		if err != nil {
			t.Fatalf("ListPublished(q=%q) 失败: %v", query, err)
		}
		return posts, total
	}

	assertOne := func(t *testing.T, query string, wantID uint) {
		t.Helper()
		posts, total := list(t, query)
		if total != 1 || len(posts) != 1 || posts[0].ID != wantID {
			t.Fatalf("q=%q 命中 %d 条 total=%d, want 只有 id=%d", query, len(posts), total, wantID)
		}
		if posts[0].Content != "" {
			t.Fatalf("搜索结果不应查询 content: %q", posts[0].Content)
		}
	}

	t.Run("标题命中", func(t *testing.T) {
		assertOne(t, "并发", goConcurrency.ID)
	})

	t.Run("大小写不敏感", func(t *testing.T) {
		posts, total := list(t, "GO")
		if total != 2 || len(posts) != 2 {
			t.Fatalf("q=GO 返回 %d 条 total=%d, want 2", len(posts), total)
		}
		got := map[uint]bool{posts[0].ID: true, posts[1].ID: true}
		if !got[goConcurrency.ID] || !got[goLower.ID] {
			t.Fatalf("q=GO 命中错误: %v", got)
		}
	})

	t.Run("百分号按字面量匹配", func(t *testing.T) {
		assertOne(t, "100%", percent.ID)
		// 如果 % 被当成通配符，1000 也会命中。
		posts, _ := list(t, "100%")
		for _, p := range posts {
			if p.ID == thousand.ID {
				t.Fatalf("%% 被当成了通配符，命中了 id=%d", thousand.ID)
			}
		}
	})

	t.Run("下划线按字面量匹配", func(t *testing.T) {
		assertOne(t, "a_b", underscore.ID)
		posts, _ := list(t, "a_b")
		for _, p := range posts {
			if p.ID == axb.ID {
				t.Fatalf("_ 被当成了通配符，命中了 id=%d", axb.ID)
			}
		}
	})

	t.Run("反斜杠按字面量匹配", func(t *testing.T) {
		assertOne(t, `\`, backslash.ID)
	})

	t.Run("SQL 注入串不扩大结果集", func(t *testing.T) {
		assertOne(t, `' OR 1=1 --`, injection.ID)

		// 表还在，后续查询没有坏。
		if _, _, err := repo.ListPublished(context.Background(), repository.PostListOptions{Limit: 1}); err != nil {
			t.Fatalf("posts 表被破坏: %v", err)
		}
	})

	t.Run("无结果返回 [] 与 total=0", func(t *testing.T) {
		posts, total := list(t, "不存在的标题")
		if total != 0 {
			t.Fatalf("total = %d, want 0", total)
		}
		if posts == nil || len(posts) != 0 {
			t.Fatalf("无结果应为 []，得到 %#v", posts)
		}
	})

	t.Run("total 使用同一搜索条件，不受分页窗口影响", func(t *testing.T) {
		// 「命名」命中两篇，但只取 1 条；total 仍是 2。
		posts, total, err := repo.ListPublished(context.Background(), repository.PostListOptions{
			Query: "命名",
			Limit: 1,
		})
		if err != nil {
			t.Fatalf("ListPublished 失败: %v", err)
		}
		if total != 2 {
			t.Fatalf("total = %d, want 2", total)
		}
		if len(posts) != 1 {
			t.Fatalf("len(items) = %d, want 1", len(posts))
		}
	})
}
