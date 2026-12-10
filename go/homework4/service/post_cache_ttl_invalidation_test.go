package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"blog/pkg/cache"

	"gorm.io/gorm"
)

// 负缓存会过期：10 秒内重复请求不查库，过期后重新查一次。
func TestNegativeCacheExpires(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)

	var postQueries atomic.Int64
	if err := env.db.Callback().Query().After("gorm:query").Register("test:count_expiry", func(tx *gorm.DB) {
		if tx.Statement.Table == "posts" {
			postQueries.Add(1)
		}
	}); err != nil {
		t.Fatalf("注册查询回调失败: %v", err)
	}

	ctx := context.Background()
	const missingID = 999999

	if _, err := env.Get(ctx, missingID); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("第一次 err = %v", err)
	}
	if _, err := env.Get(ctx, missingID); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("第二次 err = %v", err)
	}
	if got := postQueries.Load(); got != 1 {
		t.Fatalf("10 秒内查询 %d 次，期望 1 次", got)
	}

	// 快进 11 秒，负缓存过期
	fc.advance(11 * time.Second)
	if _, err := env.Get(ctx, missingID); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("过期后 err = %v", err)
	}
	if got := postQueries.Load(); got != 2 {
		t.Fatalf("负缓存过期后查询 %d 次，期望 2 次", got)
	}
}

// 详情缓存会过期：过期前不回写，过期后重新查库并写回。
func TestDetailCacheExpires(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "正文")
	ctx := context.Background()

	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("首次 Get 失败: %v", err)
	}
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("二次 Get 失败: %v", err)
	}
	if _, sets, _ := fc.counts(); sets != 1 {
		t.Fatalf("过期前写入 %d 次，期望 1 次", sets)
	}

	// 快进 76 秒，超过 60+15 的最大抖动
	fc.advance(76 * time.Second)
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("过期后 Get 失败: %v", err)
	}
	if _, sets, _ := fc.counts(); sets != 2 {
		t.Fatalf("过期后写入 %d 次，期望 2 次", sets)
	}
}

// 三个写操作成功后，两个 key 都必须被删掉。
func TestInvalidationDeletesBothKeys(t *testing.T) {
	ctx := context.Background()

	t.Run("Update", func(t *testing.T) {
		env := newTestPostService(t)
		fc := newFakeCache()
		env.PostService = env.WithCache(fc)

		user := mustCreateUser(t, env, "porter")
		post := mustCreatePost(t, env, user.ID, "旧标题", "正文")
		if _, err := env.Get(ctx, post.ID); err != nil {
			t.Fatalf("Get 失败: %v", err)
		}
		if !fc.has(cache.PostDetailKey(post.ID)) {
			t.Fatal("预热后应有 detail key")
		}

		if _, err := env.Update(ctx, false, user.ID, post.ID, strPtr("新标题"), nil); err != nil {
			t.Fatalf("Update 失败: %v", err)
		}
		if fc.has(cache.PostDetailKey(post.ID)) || fc.has(cache.PostMissKey(post.ID)) {
			t.Fatal("Update 后两个 key 都应被删除")
		}
	})

	t.Run("Delete", func(t *testing.T) {
		env := newTestPostService(t)
		fc := newFakeCache()
		env.PostService = env.WithCache(fc)

		user := mustCreateUser(t, env, "porter")
		post := mustCreatePost(t, env, user.ID, "标题", "正文")
		if _, err := env.Get(ctx, post.ID); err != nil {
			t.Fatalf("Get 失败: %v", err)
		}
		if !fc.has(cache.PostDetailKey(post.ID)) {
			t.Fatal("预热后应有 detail key")
		}

		if err := env.Delete(ctx, false, user.ID, post.ID); err != nil {
			t.Fatalf("Delete 失败: %v", err)
		}
		if fc.has(cache.PostDetailKey(post.ID)) || fc.has(cache.PostMissKey(post.ID)) {
			t.Fatal("Delete 后两个 key 都应被删除")
		}
	})

	t.Run("Publish", func(t *testing.T) {
		env := newTestPostService(t)
		fc := newFakeCache()
		env.PostService = env.WithCache(fc)

		user := mustCreateUser(t, env, "porter")
		post := mustCreateDraftPost(t, env, user.ID, "草稿标题", "正文")

		// 草稿被访问 → 写负缓存
		if _, err := env.Get(ctx, post.ID); !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("草稿 Get err = %v", err)
		}
		if !fc.has(cache.PostMissKey(post.ID)) {
			t.Fatal("草稿访问后应有 miss key")
		}

		if err := env.Publish(ctx, user.ID, post.ID); err != nil {
			t.Fatalf("Publish 失败: %v", err)
		}
		if fc.has(cache.PostDetailKey(post.ID)) || fc.has(cache.PostMissKey(post.ID)) {
			t.Fatal("Publish 后两个 key 都应被删除")
		}
	})
}

// Create 不碰缓存：新建文章没有任何旧值需要失效。
func TestCreateDoesNotTouchCache(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	mustCreatePost(t, env, user.ID, "标题", "正文")

	if gets, sets, dels := fc.counts(); gets != 0 || sets != 0 || dels != 0 {
		t.Fatalf("Create 不应访问缓存，实际 gets=%d sets=%d dels=%d", gets, sets, dels)
	}
}
