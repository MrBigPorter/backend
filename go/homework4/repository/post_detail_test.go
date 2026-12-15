package repository_test

import (
	"context"
	"errors"
	"testing"

	"blog/models"
	"blog/repository"
)

func TestFindPublishedWithAuthor(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "detail-author")

	t.Run("已发布文章返回作者公开资料", func(t *testing.T) {
		post := createPostWithStatus(t, conn, user.ID, "详情标题", models.PostStatusPublished)

		got, err := repo.FindPublishedWithAuthor(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.ID != post.ID || got.Title != "详情标题" || got.Content != "content-详情标题" {
			t.Fatalf("文章字段不符: %+v", got)
		}
		if got.User.ID != user.ID || got.User.Username != user.Username || got.User.Nickname != user.Nickname {
			t.Fatalf("作者资料不符: %+v", got.User)
		}
	})

	t.Run("草稿已删或不存在返回 ErrNotFound", func(t *testing.T) {
		draft := createPost(t, conn, user.ID, "草稿")
		deleted := createPostWithStatus(t, conn, user.ID, "已删", models.PostStatusPublished)
		softDeletePost(t, conn, deleted)

		for name, id := range map[string]uint{
			"草稿":  draft.ID,
			"已删除": deleted.ID,
			"不存在": 999999,
		} {
			if _, err := repo.FindPublishedWithAuthor(context.Background(), id); !errors.Is(err, repository.ErrNotFound) {
				t.Fatalf("%s 文章错误 = %v，期望 ErrNotFound", name, err)
			}
		}
	})

	t.Run("ctx 取消返回错误", func(t *testing.T) {
		post := createPostWithStatus(t, conn, user.ID, "取消", models.PostStatusPublished)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, err := repo.FindPublishedWithAuthor(ctx, post.ID); err == nil {
			t.Fatal("ctx 已取消但查询没有报错")
		}
	})
}

func TestFindPostTags(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "tag-author")

	t.Run("有标签时按名字升序返回", func(t *testing.T) {
		post := &models.Post{Title: "带标签", Content: "正文", UserID: user.ID}
		if err := repo.CreateWithTags(context.Background(), post, []string{"redis", "go", "sql"}); err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}

		tags, err := repo.FindPostTags(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查标签失败: %v", err)
		}
		want := []string{"go", "redis", "sql"}
		if len(tags) != len(want) {
			t.Fatalf("标签数量 = %d，期望 %d", len(tags), len(want))
		}
		for i, name := range want {
			if tags[i].Name != name {
				t.Fatalf("第 %d 个标签 = %q，期望 %q", i, tags[i].Name, name)
			}
		}
	})

	t.Run("无标签返回空切片", func(t *testing.T) {
		post := createPost(t, conn, user.ID, "无标签")
		tags, err := repo.FindPostTags(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("查标签失败: %v", err)
		}
		if tags == nil || len(tags) != 0 {
			t.Fatalf("无标签返回 %#v，期望非 nil 空切片", tags)
		}
	})

	t.Run("ctx 取消返回错误", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := repo.FindPostTags(ctx, 1); err == nil {
			t.Fatal("ctx 已取消但查询没有报错")
		}
	})
}
