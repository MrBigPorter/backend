package service

// 本文件验收迭代 4 任务 5.1：管理员更新/删除任意文章。
// 服务层只认 isAdmin 布尔值（admin 身份由 handler 从数据库角色传入）；
// 判断顺序不变：先 404，再决定是否做作者校验。

import (
	"context"
	"errors"
	"sync"
	"testing"

	"blog/models"
)

func TestPostUpdateDeleteAsAdmin(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	admin := mustCreateUser(t, svc, "admin")
	ctx := context.Background()

	t.Run("管理员更新他人已发布文章", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "原标题", "原内容")

		updated, err := svc.Update(ctx, true, admin.ID, post.ID, strPtr("管理员改标题"), nil)
		if err != nil {
			t.Fatalf("管理员更新失败: %v", err)
		}
		if updated.Title != "管理员改标题" || updated.Content != "原内容" {
			t.Fatalf("更新结果不对: title=%q content=%q", updated.Title, updated.Content)
		}
	})

	t.Run("管理员更新他人草稿", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, owner.ID, "草稿标题", "草稿内容")

		updated, err := svc.Update(ctx, true, admin.ID, post.ID, nil, strPtr("管理员改草稿正文"))
		if err != nil {
			t.Fatalf("管理员更新草稿失败: %v", err)
		}
		if updated.Content != "管理员改草稿正文" || updated.Status != models.PostStatusDraft {
			t.Fatalf("草稿更新结果不对: content=%q status=%q", updated.Content, updated.Status)
		}
	})

	t.Run("管理员更新已软删文章仍 404", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "将被删除", "内容")
		if err := svc.Delete(ctx, false, owner.ID, post.ID); err != nil {
			t.Fatalf("准备软删失败: %v", err)
		}

		_, err := svc.Update(ctx, true, admin.ID, post.ID, strPtr("复活"), nil)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
		}
	})

	t.Run("管理员删除他人已发布文章", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "待删发布", "内容")

		if err := svc.Delete(ctx, true, admin.ID, post.ID); err != nil {
			t.Fatalf("管理员删除失败: %v", err)
		}
		if _, err := svc.Get(ctx, post.ID); !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("删除后 err = %v, 期望 ErrPostNotFound", err)
		}
	})

	t.Run("管理员删除他人草稿", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, owner.ID, "待删草稿", "内容")

		if err := svc.Delete(ctx, true, admin.ID, post.ID); err != nil {
			t.Fatalf("管理员删除草稿失败: %v", err)
		}
		if _, err := svc.GetMine(ctx, owner.ID, post.ID); !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("删除后 GetMine err = %v, 期望 ErrPostNotFound", err)
		}
	})

	t.Run("管理员删除不存在或已软删文章仍 404", func(t *testing.T) {
		if err := svc.Delete(ctx, true, admin.ID, 99999); !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("不存在 err = %v, 期望 ErrPostNotFound", err)
		}

		post := mustCreatePost(t, svc, owner.ID, "重复删除", "内容")
		if err := svc.Delete(ctx, true, admin.ID, post.ID); err != nil {
			t.Fatalf("第一次删除失败: %v", err)
		}
		if err := svc.Delete(ctx, true, admin.ID, post.ID); !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("重复删除 err = %v, 期望 ErrPostNotFound", err)
		}
	})
}

// 5.4：50 轮并发管理员更新不同字段，不能丢更新；配合 -race 检查数据竞争。
func TestAdminUpdateConcurrent50Rounds(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	admin := mustCreateUser(t, svc, "admin")

	for i := 0; i < 50; i++ {
		post := mustCreatePost(t, svc, owner.ID, "旧标题", "旧内容")

		var wg sync.WaitGroup
		var errTitle, errContent error
		start := make(chan struct{})
		wg.Add(2)

		go func() {
			defer wg.Done()
			<-start
			_, errTitle = svc.Update(context.Background(), true, admin.ID, post.ID, strPtr("管理员新标题"), nil)
		}()

		go func() {
			defer wg.Done()
			<-start
			_, errContent = svc.Update(context.Background(), true, admin.ID, post.ID, nil, strPtr("管理员新内容"))
		}()

		close(start)
		wg.Wait()

		if errTitle != nil {
			t.Fatalf("第 %d 轮更新 title 失败: %v", i, errTitle)
		}
		if errContent != nil {
			t.Fatalf("第 %d 轮更新 content 失败: %v", i, errContent)
		}

		got, err := svc.Get(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("第 %d 轮回查失败: %v", i, err)
		}
		if got.Title != "管理员新标题" || got.Content != "管理员新内容" {
			t.Fatalf("第 %d 轮丢字段: title=%q content=%q, 期望 %q/%q",
				i, got.Title, got.Content, "管理员新标题", "管理员新内容")
		}
	}
}

// 5.5：管理员写后失效。先读公开详情写缓存，再由管理员更新/删除，
// 公开详情必须立刻读到新值或 404，而不是旧快照。
func TestAdminWriteInvalidatesCache(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache())

	owner := mustCreateUser(t, env, "owner")
	admin := mustCreateUser(t, env, "admin")
	post := mustCreatePost(t, env, owner.ID, "旧标题", "旧内容")

	ctx := context.Background()
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("首次 Get 失败: %v", err)
	}

	if _, err := env.Update(ctx, true, admin.ID, post.ID, strPtr("管理员新标题"), nil); err != nil {
		t.Fatalf("管理员 Update 失败: %v", err)
	}
	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("管理员 Update 后 Get 失败: %v", err)
	}
	if got.Title != "管理员新标题" {
		t.Fatalf("管理员 Update 后标题 = %q，期望 %q（缓存未失效）", got.Title, "管理员新标题")
	}

	// 再次 Get 会重新写入缓存，随后管理员删除必须让公开详情变 404。
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("第二次 Get 失败: %v", err)
	}
	if err := env.Delete(ctx, true, admin.ID, post.ID); err != nil {
		t.Fatalf("管理员 Delete 失败: %v", err)
	}
	if _, err := env.Get(ctx, post.ID); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("管理员 Delete 后 Get err = %v，期望 ErrPostNotFound", err)
	}
}
