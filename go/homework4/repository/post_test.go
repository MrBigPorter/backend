package repository_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

func createPost(t *testing.T, conn *gorm.DB, userID uint, title string) *models.Post {
	t.Helper()

	// 不传 Status，由数据库默认值落成 draft。
	return createPostWithStatus(t, conn, userID, title, "")
}

// createPostWithStatus 显式指定状态；status 为空串时交给数据库默认值。
func createPostWithStatus(t *testing.T, conn *gorm.DB, userID uint, title, status string) *models.Post {
	t.Helper()

	post := models.Post{
		Title:   title,
		Content: "content-" + title,
		UserID:  userID,
		Status:  status,
	}
	if err := conn.Create(&post).Error; err != nil {
		t.Fatalf("创建测试文章失败: %v", err)
	}
	return &post
}

// softDeletePost 走 GORM 软删除：只写 deleted_at，行还在。
func softDeletePost(t *testing.T, conn *gorm.DB, post *models.Post) {
	t.Helper()

	if err := conn.Delete(post).Error; err != nil {
		t.Fatalf("软删除文章失败: %v", err)
	}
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
		if _, _, err := repo.ListByAuthor(context.Background(), user.ID, 10, 0); err != nil {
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

func TestPostRepositoryListPublished(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")

	posts, total, err := repo.ListPublished(context.Background(), repository.PostListOptions{Limit: 10})
	if err != nil {
		t.Fatalf("空列表查询失败: %v", err)
	}
	if posts == nil || len(posts) != 0 {
		t.Fatalf("空表应返回 []，得到 %#v", posts)
	}
	if total != 0 {
		t.Fatalf("空表 total = %d, want 0", total)
	}

	// 只有 published 且未删除的两篇应该出现。
	first := createPostWithStatus(t, conn, alice.ID, "alice 已发布", models.PostStatusPublished)
	second := createPostWithStatus(t, conn, bob.ID, "bob 已发布", models.PostStatusPublished)

	// 这三篇都不能出现：草稿、已软删的 published、别人的草稿。
	createPostWithStatus(t, conn, alice.ID, "alice 草稿", models.PostStatusDraft)
	deleted := createPostWithStatus(t, conn, alice.ID, "已删除", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)
	createPostWithStatus(t, conn, bob.ID, "bob 草稿", models.PostStatusDraft)

	posts, total, err = repo.ListPublished(context.Background(), repository.PostListOptions{Limit: 10})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("返回 %d 条, 期望 2", len(posts))
	}
	if total != 2 {
		t.Fatalf("total = %d, want 2", total)
	}
	// created_at DESC, id DESC：后创建的排前面。
	if posts[0].ID != second.ID || posts[1].ID != first.ID {
		t.Fatalf("排序不对: %d, %d", posts[0].ID, posts[1].ID)
	}
	for _, p := range posts {
		if p.Status != models.PostStatusPublished {
			t.Fatalf("返回了非 published 文章: id=%d status=%q", p.ID, p.Status)
		}
		if p.DeletedAt.Valid {
			t.Fatalf("返回了已删除文章: id=%d", p.ID)
		}
		// 列表是摘要：只查展示需要的列，不把正文读出来。
		if p.Content != "" {
			t.Fatalf("列表不应查询 content: id=%d content=%q", p.ID, p.Content)
		}
		if p.Title == "" {
			t.Fatalf("列表应包含 title: id=%d", p.ID)
		}
	}
	// 作者按公开字段预加载。
	if posts[0].User.Username != "bob" || posts[1].User.Username != "alice" {
		t.Fatalf("作者没有加载: %q, %q", posts[0].User.Username, posts[1].User.Username)
	}
}

func TestPostRepositoryFindPublishedByID(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")

	published := createPostWithStatus(t, conn, alice.ID, "已发布", models.PostStatusPublished)
	draft := createPostWithStatus(t, conn, alice.ID, "草稿", models.PostStatusDraft)
	deleted := createPostWithStatus(t, conn, alice.ID, "已删除", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)

	t.Run("published 能查到", func(t *testing.T) {
		got, err := repo.FindPublishedByID(context.Background(), published.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.ID != published.ID || got.Title != "已发布" {
			t.Fatalf("返回不对: %+v", got)
		}
		if got.User.Username != "alice" {
			t.Fatalf("作者没有加载: %+v", got.User)
		}
	})

	t.Run("草稿视为不存在", func(t *testing.T) {
		_, err := repo.FindPublishedByID(context.Background(), draft.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("软删视为不存在", func(t *testing.T) {
		_, err := repo.FindPublishedByID(context.Background(), deleted.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindPublishedByID(context.Background(), 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

// 缓存命中时只读可变字段：浏览数 + 作者公开资料，不读正文。
func TestPostRepositoryFindPublishedMeta(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")
	if err := conn.Model(&models.User{}).Where("id = ?", alice.ID).
		Updates(map[string]any{"nickname": "小爱", "avatar_url": "https://cdn.example.com/alice.png"}).Error; err != nil {
		t.Fatalf("更新测试用户资料失败: %v", err)
	}

	published := createPostWithStatus(t, conn, alice.ID, "已发布", models.PostStatusPublished)
	if err := conn.Model(&models.Post{}).Where("id = ?", published.ID).
		Update("view_count", int64(42)).Error; err != nil {
		t.Fatalf("更新浏览数失败: %v", err)
	}
	draft := createPostWithStatus(t, conn, alice.ID, "草稿", models.PostStatusDraft)
	deleted := createPostWithStatus(t, conn, alice.ID, "已删除", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)

	t.Run("published 返回浏览数与作者资料", func(t *testing.T) {
		got, err := repo.FindPublishedMeta(context.Background(), published.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		want := repository.PostCacheMeta{
			ViewCount: 42, Username: "alice", Nickname: "小爱",
			AvatarURL: "https://cdn.example.com/alice.png",
		}
		if *got != want {
			t.Fatalf("返回 %+v，期望 %+v", *got, want)
		}
	})

	t.Run("草稿视为不存在", func(t *testing.T) {
		_, err := repo.FindPublishedMeta(context.Background(), draft.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("软删视为不存在", func(t *testing.T) {
		_, err := repo.FindPublishedMeta(context.Background(), deleted.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindPublishedMeta(context.Background(), 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

// createPostAt 显式指定 created_at，用来构造「同一时间」的排序场景。
func createPostAt(t *testing.T, conn *gorm.DB, userID uint, title, status string, createdAt time.Time) *models.Post {
	t.Helper()

	post := models.Post{
		Title:     title,
		Content:   "content-" + title,
		UserID:    userID,
		Status:    status,
		CreatedAt: createdAt,
	}
	if err := conn.Create(&post).Error; err != nil {
		t.Fatalf("创建测试文章失败: %v", err)
	}
	return &post
}

func TestPostRepositoryListByAuthor(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")

	t.Run("空结果返回 []", func(t *testing.T) {
		posts, total, err := repo.ListByAuthor(context.Background(), alice.ID, 10, 0)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if posts == nil || len(posts) != 0 {
			t.Fatalf("空结果应为 []，得到 %#v", posts)
		}
		if total != 0 {
			t.Fatalf("空结果 total = %d, want 0", total)
		}
	})

	aliceDraft := createPostWithStatus(t, conn, alice.ID, "alice 草稿", models.PostStatusDraft)
	alicePublished := createPostWithStatus(t, conn, alice.ID, "alice 已发布", models.PostStatusPublished)
	createPostWithStatus(t, conn, bob.ID, "bob 已发布", models.PostStatusPublished)
	createPostWithStatus(t, conn, bob.ID, "bob 草稿", models.PostStatusDraft)
	deleted := createPostWithStatus(t, conn, alice.ID, "alice 已删除", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)

	t.Run("只返回本人的草稿与已发布", func(t *testing.T) {
		posts, total, err := repo.ListByAuthor(context.Background(), alice.ID, 10, 0)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 2 {
			t.Fatalf("total = %d, 期望 2（他人与软删不计入）", total)
		}
		if len(posts) != 2 {
			t.Fatalf("返回 %d 条, 期望 2: %+v", len(posts), posts)
		}
		// created_at DESC, id DESC：后创建的在前面。
		if posts[0].ID != alicePublished.ID || posts[1].ID != aliceDraft.ID {
			t.Fatalf("排序或过滤不对: %d, %d", posts[0].ID, posts[1].ID)
		}
		for _, p := range posts {
			if p.UserID != alice.ID {
				t.Fatalf("返回了他人文章: id=%d user_id=%d", p.ID, p.UserID)
			}
			if p.DeletedAt.Valid {
				t.Fatalf("返回了已删除文章: id=%d", p.ID)
			}
			if p.User.Username != "alice" {
				t.Fatalf("作者没有加载: %+v", p.User)
			}
			// 作者列表同样是摘要，不查正文。
			if p.Content != "" {
				t.Fatalf("作者列表不应查询 content: id=%d content=%q", p.ID, p.Content)
			}
		}
	})

	t.Run("同一创建时间按 id 倒序", func(t *testing.T) {
		carol := createUser(t, conn, "carol")
		ts := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
		first := createPostAt(t, conn, carol.ID, "carol 第一篇", models.PostStatusDraft, ts)
		second := createPostAt(t, conn, carol.ID, "carol 第二篇", models.PostStatusDraft, ts)

		posts, _, err := repo.ListByAuthor(context.Background(), carol.ID, 10, 0)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if len(posts) != 2 {
			t.Fatalf("返回 %d 条, 期望 2", len(posts))
		}
		if posts[0].ID != second.ID || posts[1].ID != first.ID {
			t.Fatalf("同一时间应按 id 倒序: %d, %d", posts[0].ID, posts[1].ID)
		}
	})

	t.Run("分页窗口与 total", func(t *testing.T) {
		// alice 当前 2 篇，再补 3 篇，共 5 篇。
		for i := 0; i < 3; i++ {
			createPostWithStatus(t, conn, alice.ID, "alice 追加", models.PostStatusDraft)
		}

		first, total, err := repo.ListByAuthor(context.Background(), alice.ID, 2, 0)
		if err != nil {
			t.Fatalf("首页查询失败: %v", err)
		}
		if total != 5 {
			t.Fatalf("total = %d, want 5", total)
		}
		if len(first) != 2 {
			t.Fatalf("首页返回 %d 条, want 2", len(first))
		}

		second, total, err := repo.ListByAuthor(context.Background(), alice.ID, 2, 2)
		if err != nil {
			t.Fatalf("第二页查询失败: %v", err)
		}
		if total != 5 || len(second) != 2 {
			t.Fatalf("第二页 total=%d len=%d, want 5/2", total, len(second))
		}
		if second[0].ID == first[0].ID || second[0].ID == first[1].ID {
			t.Fatalf("两页数据重叠: first=%+v second=%+v", first, second)
		}

		last, total, err := repo.ListByAuthor(context.Background(), alice.ID, 2, 4)
		if err != nil {
			t.Fatalf("末页查询失败: %v", err)
		}
		if total != 5 || len(last) != 1 {
			t.Fatalf("末页 total=%d len=%d, want 5/1", total, len(last))
		}

		// 越界页：空切片 + 真实 total，不能是 nil。
		out, total, err := repo.ListByAuthor(context.Background(), alice.ID, 2, 100)
		if err != nil {
			t.Fatalf("越界页查询失败: %v", err)
		}
		if total != 5 {
			t.Fatalf("越界页 total = %d, want 5", total)
		}
		if out == nil || len(out) != 0 {
			t.Fatalf("越界页应为 []，得到 %#v", out)
		}
	})
}

func TestPostRepositoryFindByIDForAuthor(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")

	draft := createPostWithStatus(t, conn, alice.ID, "alice 草稿", models.PostStatusDraft)
	published := createPostWithStatus(t, conn, alice.ID, "alice 已发布", models.PostStatusPublished)
	bobDraft := createPostWithStatus(t, conn, bob.ID, "bob 草稿", models.PostStatusDraft)
	deleted := createPostWithStatus(t, conn, alice.ID, "alice 已删除", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)

	t.Run("作者能查自己的草稿", func(t *testing.T) {
		got, err := repo.FindByIDForAuthor(context.Background(), draft.ID, alice.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.ID != draft.ID || got.Status != models.PostStatusDraft {
			t.Fatalf("返回不对: %+v", got)
		}
		if got.Content != "content-alice 草稿" {
			t.Fatalf("没有返回完整正文: %q", got.Content)
		}
		if got.User.Username != "alice" {
			t.Fatalf("作者没有加载: %+v", got.User)
		}
	})

	t.Run("作者能查自己的已发布", func(t *testing.T) {
		got, err := repo.FindByIDForAuthor(context.Background(), published.ID, alice.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.ID != published.ID || got.Status != models.PostStatusPublished {
			t.Fatalf("返回不对: %+v", got)
		}
	})

	t.Run("他人文章视为不存在", func(t *testing.T) {
		_, err := repo.FindByIDForAuthor(context.Background(), bobDraft.ID, alice.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("软删文章视为不存在", func(t *testing.T) {
		_, err := repo.FindByIDForAuthor(context.Background(), deleted.ID, alice.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindByIDForAuthor(context.Background(), 999999, alice.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

func TestPostRepositoryFindForAuth(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")

	draft := createPostWithStatus(t, conn, user.ID, "草稿", models.PostStatusDraft)
	published := createPostWithStatus(t, conn, user.ID, "已发布", models.PostStatusPublished)

	for _, tc := range []struct {
		name   string
		id     uint
		status string
	}{
		{"草稿", draft.ID, models.PostStatusDraft},
		{"已发布", published.ID, models.PostStatusPublished},
	} {
		t.Run(tc.name+"返回 id、user_id、status", func(t *testing.T) {
			got, err := repo.FindForAuth(context.Background(), tc.id)
			if err != nil {
				t.Fatalf("查询失败: %v", err)
			}
			if got.ID != tc.id || got.UserID != user.ID || got.Status != tc.status {
				t.Fatalf("字段不对: %+v", got)
			}
			// 只选三列：正文和作者都不应该被读出来。
			if got.Title != "" || got.Content != "" {
				t.Fatalf("权限查询不应读取正文: %+v", got)
			}
			if got.User.ID != 0 || got.User.Username != "" {
				t.Fatalf("权限查询不应加载作者: %+v", got.User)
			}
		})
	}

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindForAuth(context.Background(), 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("已软删除", func(t *testing.T) {
		deleted := createPostWithStatus(t, conn, user.ID, "已删除", models.PostStatusDraft)
		softDeletePost(t, conn, deleted)

		_, err := repo.FindForAuth(context.Background(), deleted.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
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

func TestPostRepositoryPublish(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")

	t.Run("草稿发布成功", func(t *testing.T) {
		post := createPostWithStatus(t, conn, alice.ID, "草稿", models.PostStatusDraft)

		rows, err := repo.Publish(context.Background(), post.ID, alice.ID)
		if err != nil {
			t.Fatalf("发布失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("RowsAffected = %d, 期望 1", rows)
		}

		got, err := repo.FindByID(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Status != models.PostStatusPublished {
			t.Fatalf("status = %q, 期望 published", got.Status)
		}
	})

	t.Run("重复发布幂等", func(t *testing.T) {
		post := createPostWithStatus(t, conn, alice.ID, "已发布", models.PostStatusPublished)

		rows, err := repo.Publish(context.Background(), post.ID, alice.ID)
		if err != nil {
			t.Fatalf("发布失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}
	})

	t.Run("不是作者发布不了", func(t *testing.T) {
		post := createPostWithStatus(t, conn, alice.ID, "alice 草稿", models.PostStatusDraft)

		rows, err := repo.Publish(context.Background(), post.ID, bob.ID)
		if err != nil {
			t.Fatalf("发布失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}

		got, err := repo.FindByID(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Status != models.PostStatusDraft {
			t.Fatalf("非作者把文章发布了: status = %q", got.Status)
		}
	})

	t.Run("软删文章发布不了", func(t *testing.T) {
		post := createPostWithStatus(t, conn, alice.ID, "已删除", models.PostStatusDraft)
		softDeletePost(t, conn, post)

		rows, err := repo.Publish(context.Background(), post.ID, alice.ID)
		if err != nil {
			t.Fatalf("发布失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		rows, err := repo.Publish(context.Background(), 999999, alice.ID)
		if err != nil {
			t.Fatalf("发布失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}
	})
}

// TestPostRepositoryPublishConcurrent 验证并发发布同一草稿只迁移一次：
// 20 个 goroutine 同时执行条件 UPDATE，每轮恰好一个影响 1 行。
func TestPostRepositoryPublishConcurrent(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")

	const goroutines = 20
	const rounds = 20

	for round := 0; round < rounds; round++ {
		post := createPostWithStatus(t, conn, user.ID, fmt.Sprintf("草稿-%d", round), models.PostStatusDraft)

		start := make(chan struct{})
		rowsCh := make(chan int64, goroutines)
		errs := make(chan error, goroutines)
		var wg sync.WaitGroup

		for i := 0; i < goroutines; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start

				rows, err := repo.Publish(context.Background(), post.ID, user.ID)
				if err != nil {
					errs <- fmt.Errorf("第 %d 轮发布失败: %w", round, err)
					return
				}
				rowsCh <- rows
			}()
		}

		close(start)
		wg.Wait()
		close(rowsCh)
		close(errs)

		for err := range errs {
			t.Fatal(err)
		}

		var successes int
		for rows := range rowsCh {
			switch rows {
			case 1:
				successes++
			case 0:
			default:
				t.Fatalf("第 %d 轮 RowsAffected = %d, 只能是 0 或 1", round, rows)
			}
		}
		if successes != 1 {
			t.Fatalf("第 %d 轮成功 %d 次, 期望恰好 1 次", round, successes)
		}

		got, err := repo.FindByID(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("第 %d 轮查询失败: %v", round, err)
		}
		if got.Status != models.PostStatusPublished {
			t.Fatalf("第 %d 轮 status = %q, 期望 published", round, got.Status)
		}
	}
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

		// 软删除：行还在，只是 deleted_at 有值。
		var row models.Post
		if err := conn.Unscoped().First(&row, post.ID).Error; err != nil {
			t.Fatalf("软删除后数据行不应消失: %v", err)
		}
		if !row.DeletedAt.Valid {
			t.Fatal("deleted_at 应有值")
		}
		if row.Title != "要删除的文章" {
			t.Fatalf("软删除不应修改其他字段: title = %q", row.Title)
		}
	})

	t.Run("删除后不能更新", func(t *testing.T) {
		rows, err := repo.UpdateFields(context.Background(), post.ID, user.ID, map[string]any{
			"title": "删除后更新",
		})
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("RowsAffected = %d, 期望 0", rows)
		}

		var row models.Post
		if err := conn.Unscoped().First(&row, post.ID).Error; err != nil {
			t.Fatalf("读取数据行失败: %v", err)
		}
		if row.Title != "要删除的文章" {
			t.Fatalf("已删除文章被更新了: title = %q", row.Title)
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

func TestPostRepositoryBatchIncrementViewCount(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "alice")
	ctx := context.Background()

	// 读库里的实际计数，绕过 repository 的可见性过滤。
	viewCount := func(id uint) int64 {
		t.Helper()
		var row models.Post
		if err := conn.Unscoped().First(&row, id).Error; err != nil {
			t.Fatalf("读取文章 %d 失败: %v", id, err)
		}
		return row.ViewCount
	}

	postA := createPostWithStatus(t, conn, user.ID, "A", models.PostStatusPublished)
	postB := createPostWithStatus(t, conn, user.ID, "B", models.PostStatusPublished)
	postC := createPostWithStatus(t, conn, user.ID, "C", models.PostStatusPublished)

	t.Run("三个 ID 各自增加自己的增量", func(t *testing.T) {
		err := repo.BatchIncrementViewCount(ctx, map[uint]int64{
			postA.ID: 5,
			postB.ID: 10,
			postC.ID: 1,
		})
		if err != nil {
			t.Fatalf("批量增加失败: %v", err)
		}

		for _, tc := range []struct {
			name string
			id   uint
			want int64
		}{
			{"A", postA.ID, 5},
			{"B", postB.ID, 10},
			{"C", postC.ID, 1},
		} {
			if got := viewCount(tc.id); got != tc.want {
				t.Fatalf("%s view_count = %d, 期望 %d", tc.name, got, tc.want)
			}
		}
	})

	t.Run("第二批是累加不是覆盖", func(t *testing.T) {
		err := repo.BatchIncrementViewCount(ctx, map[uint]int64{
			postA.ID: 2,
			postB.ID: 0,
			postC.ID: 3,
		})
		if err != nil {
			t.Fatalf("批量增加失败: %v", err)
		}

		if got := viewCount(postA.ID); got != 7 {
			t.Fatalf("A view_count = %d, 期望 7", got)
		}
		if got := viewCount(postB.ID); got != 10 {
			t.Fatalf("B view_count = %d, 期望 10（delta=0 不变）", got)
		}
		if got := viewCount(postC.ID); got != 4 {
			t.Fatalf("C view_count = %d, 期望 4", got)
		}
	})

	t.Run("已软删的文章不增加", func(t *testing.T) {
		live := createPostWithStatus(t, conn, user.ID, "live", models.PostStatusPublished)
		deleted := createPostWithStatus(t, conn, user.ID, "deleted", models.PostStatusPublished)
		softDeletePost(t, conn, deleted)

		if err := repo.BatchIncrementViewCount(ctx, map[uint]int64{
			live.ID:    4,
			deleted.ID: 9,
		}); err != nil {
			t.Fatalf("批量增加失败: %v", err)
		}

		if got := viewCount(live.ID); got != 4 {
			t.Fatalf("未删除文章 view_count = %d, 期望 4", got)
		}
		if got := viewCount(deleted.ID); got != 0 {
			t.Fatalf("已删除文章 view_count = %d, 期望 0", got)
		}
	})

	t.Run("不存在的 ID 被忽略且不报错", func(t *testing.T) {
		before := viewCount(postA.ID)

		if err := repo.BatchIncrementViewCount(ctx, map[uint]int64{
			postA.ID: 1,
			999999:   100,
		}); err != nil {
			t.Fatalf("批量增加失败: %v", err)
		}

		if got := viewCount(postA.ID); got != before+1 {
			t.Fatalf("A view_count = %d, 期望 %d", got, before+1)
		}
	})

	t.Run("空 map 提前返回不发 SQL", func(t *testing.T) {
		// 用已取消的 context：只要真的发了 SQL 就会失败；返回 nil 说明在发 SQL 前就退出了。
		canceled, cancel := context.WithCancel(ctx)
		cancel()

		if err := repo.BatchIncrementViewCount(canceled, nil); err != nil {
			t.Fatalf("nil map err = %v, 期望 nil", err)
		}
		if err := repo.BatchIncrementViewCount(canceled, map[uint]int64{}); err != nil {
			t.Fatalf("空 map err = %v, 期望 nil", err)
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
	if _, _, err := repo.ListPublished(ctx, repository.PostListOptions{Limit: 10}); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListPublished err = %v, 期望 context.Canceled", err)
	}
	if _, err := repo.FindPublishedByID(ctx, post.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("FindPublishedByID err = %v, 期望 context.Canceled", err)
	}
	if _, _, err := repo.ListByAuthor(ctx, user.ID, 10, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListByAuthor err = %v, 期望 context.Canceled", err)
	}
	if _, err := repo.FindByIDForAuthor(ctx, post.ID, user.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("FindByIDForAuthor err = %v, 期望 context.Canceled", err)
	}
	if rows, err := repo.UpdateFields(ctx, post.ID, user.ID, map[string]any{"title": "x"}); err == nil || rows != 0 {
		t.Fatalf("UpdateFields rows = %d, err = %v, 期望失败且 0 行", rows, err)
	}
	if rows, err := repo.Delete(ctx, post.ID, user.ID); err == nil || rows != 0 {
		t.Fatalf("Delete rows = %d, err = %v, 期望失败且 0 行", rows, err)
	}
	if rows, err := repo.Publish(ctx, post.ID, user.ID); !errors.Is(err, context.Canceled) || rows != 0 {
		t.Fatalf("Publish rows = %d, err = %v, 期望 context.Canceled 且 0 行", rows, err)
	}
	if err := repo.BatchIncrementViewCount(ctx, map[uint]int64{post.ID: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("BatchIncrementViewCount err = %v, 期望 context.Canceled", err)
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

	got, total, err := repo.ListPublished(context.Background(), repository.PostListOptions{Limit: 10})
	if err == nil {
		t.Fatal("连接池已关闭，ListPublished 应该失败")
	}
	if got != nil {
		t.Fatalf("ListPublished 失败时不应返回数据: %+v", got)
	}
	if total != 0 {
		t.Fatalf("ListPublished 失败时 total = %d, want 0", total)
	}

	if _, err := repo.FindPublishedByID(context.Background(), 1); err == nil {
		t.Fatal("连接池已关闭，FindPublishedByID 应该失败")
	}

	// 连接池故障不能被吞成 ErrNotFound，否则 service 会把故障映射成 404。
	posts, total, err := repo.ListByAuthor(context.Background(), 1, 10, 0)
	if err == nil {
		t.Fatal("连接池已关闭，ListByAuthor 应该失败")
	}
	if errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("ListByAuthor 把连接故障误判成 ErrNotFound: %v", err)
	}
	if len(posts) != 0 {
		t.Fatalf("ListByAuthor 失败时不应返回数据: %+v", posts)
	}
	if total != 0 {
		t.Fatalf("ListByAuthor 失败时 total = %d, want 0", total)
	}

	gotPost, err := repo.FindByIDForAuthor(context.Background(), 1, 1)
	if err == nil {
		t.Fatal("连接池已关闭，FindByIDForAuthor 应该失败")
	}
	if errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("FindByIDForAuthor 把连接故障误判成 ErrNotFound: %v", err)
	}
	if gotPost != nil {
		t.Fatalf("FindByIDForAuthor 失败时不应返回数据: %+v", gotPost)
	}

	rows, err := repo.Publish(context.Background(), 1, 1)
	if err == nil {
		t.Fatal("连接池已关闭，Publish 应该失败")
	}
	if errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("Publish 把连接故障误判成 ErrNotFound: %v", err)
	}
	if rows != 0 {
		t.Fatalf("Publish 失败时 RowsAffected = %d, 期望 0", rows)
	}

	if err := repo.BatchIncrementViewCount(context.Background(), map[uint]int64{1: 1}); err == nil {
		t.Fatal("连接池已关闭，BatchIncrementViewCount 应该失败")
	} else if errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("BatchIncrementViewCount 把连接故障误判成 ErrNotFound: %v", err)
	}
}
