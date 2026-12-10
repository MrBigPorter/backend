package service

import (
	"context"
	"errors"
	"testing"
)

// 写后失效复现 1：缓存住旧快照后改标题，公开详情应立刻读到新标题。
// 没有失效时，第二次读仍命中旧快照。
func TestCacheStaleAfterUpdate(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache())

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "旧标题", "正文")

	ctx := context.Background()
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("首次 Get 失败: %v", err)
	}

	if _, err := env.Update(ctx, false, user.ID, post.ID, strPtr("新标题"), nil); err != nil {
		t.Fatalf("Update 失败: %v", err)
	}

	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("Update 后 Get 失败: %v", err)
	}
	if got.Title != "新标题" {
		t.Fatalf("Update 后标题 = %q，期望 %q（缓存未失效）", got.Title, "新标题")
	}
}

// 写后失效复现 2：草稿先被 404 并写负缓存，发布后应立刻可读。
// 没有失效时，负缓存把发布后的文章继续挡成 404。
func TestCacheMissKeyBlocksPublish(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(newFakeCache())

	user := mustCreateUser(t, env, "porter")
	post := mustCreateDraftPost(t, env, user.ID, "草稿标题", "正文")

	ctx := context.Background()
	if _, err := env.Get(ctx, post.ID); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("草稿 Get err = %v，期望 ErrPostNotFound", err)
	}

	if err := env.Publish(ctx, user.ID, post.ID); err != nil {
		t.Fatalf("Publish 失败: %v", err)
	}

	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("Publish 后 Get 失败: %v（负缓存未清除）", err)
	}
	if got.Title != "草稿标题" {
		t.Fatalf("Publish 后标题 = %q", got.Title)
	}
}
