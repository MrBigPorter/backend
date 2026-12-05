package repository_test

import (
	"context"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

// setViewCount 直接改库里的浏览量，用来构造热门排序数据。
func setViewCount(t *testing.T, conn *gorm.DB, id uint, n int64) {
	t.Helper()
	if err := conn.Model(&models.Post{}).Where("id = ?", id).Update("view_count", n).Error; err != nil {
		t.Fatalf("设置文章 %d 的 view_count 失败: %v", id, err)
	}
}

// 4.1：热门按 view_count DESC, id DESC 取 Top N，只含 published 且未软删。
func TestPostRepositoryListHot(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")

	// 可见文章：3、7、7、10；两个 7 用来验证 id 倒序兜底。
	low := createPostWithStatus(t, conn, alice.ID, "low", models.PostStatusPublished)
	mid1 := createPostWithStatus(t, conn, alice.ID, "mid1", models.PostStatusPublished)
	mid2 := createPostWithStatus(t, conn, alice.ID, "mid2", models.PostStatusPublished)
	high := createPostWithStatus(t, conn, alice.ID, "high", models.PostStatusPublished)
	setViewCount(t, conn, low.ID, 3)
	setViewCount(t, conn, mid1.ID, 7)
	setViewCount(t, conn, mid2.ID, 7)
	setViewCount(t, conn, high.ID, 10)

	// 不可见但浏览量更高：草稿、软删。
	draft := createPostWithStatus(t, conn, alice.ID, "草稿", models.PostStatusDraft)
	setViewCount(t, conn, draft.ID, 999)
	deleted := createPostWithStatus(t, conn, alice.ID, "已删除", models.PostStatusPublished)
	setViewCount(t, conn, deleted.ID, 888)
	softDeletePost(t, conn, deleted)

	hot := func(t *testing.T, limit int) []models.Post {
		t.Helper()
		posts, err := repo.ListHot(context.Background(), limit)
		if err != nil {
			t.Fatalf("ListHot 失败: %v", err)
		}
		return posts
	}

	t.Run("按浏览量倒序，草稿与软删不出现", func(t *testing.T) {
		posts := hot(t, 10)
		want := []uint{high.ID, mid2.ID, mid1.ID, low.ID}
		if len(posts) != len(want) {
			t.Fatalf("返回 %d 条, want %d: %+v", len(posts), len(want), posts)
		}
		for i, id := range want {
			if posts[i].ID != id {
				t.Fatalf("第 %d 条 id = %d, want %d（view_count DESC, id DESC）", i, posts[i].ID, id)
			}
			if posts[i].Status != models.PostStatusPublished {
				t.Fatalf("第 %d 条 status = %q, 只应返回 published", i, posts[i].Status)
			}
			if posts[i].User.Username != "alice" {
				t.Fatalf("第 %d 条作者没有加载: %+v", i, posts[i].User)
			}
			// 热门项同样是摘要，不查正文。
			if posts[i].Content != "" {
				t.Fatalf("第 %d 条不应查询 content: %q", i, posts[i].Content)
			}
		}
	})

	t.Run("limit 截断", func(t *testing.T) {
		posts := hot(t, 2)
		if len(posts) != 2 || posts[0].ID != high.ID || posts[1].ID != mid2.ID {
			t.Fatalf("limit=2 结果不对: %+v", posts)
		}

		posts = hot(t, 100)
		if len(posts) != 4 {
			t.Fatalf("limit 大于总数时应返回全部 4 条，得到 %d", len(posts))
		}
	})
}

// 4.1：没有任何可见文章时返回非 nil 空切片。
func TestPostRepositoryListHotEmpty(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")

	// 只有草稿，热门应为空。
	createPostWithStatus(t, conn, alice.ID, "草稿", models.PostStatusDraft)

	posts, err := repo.ListHot(context.Background(), 10)
	if err != nil {
		t.Fatalf("ListHot 失败: %v", err)
	}
	if posts == nil || len(posts) != 0 {
		t.Fatalf("空结果应为 []，得到 %#v", posts)
	}
}
