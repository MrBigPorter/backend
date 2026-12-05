package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
)

// 穿透复现：反复请求不存在的 id，每次都应该被负缓存挡住。
// 期望：200 次请求只查 1 次库；没有负缓存时会是 200 次。
func TestCachePenetration(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)

	var postQueries atomic.Int64
	err := env.db.Callback().Query().After("gorm:query").Register("test:count_post_queries", func(tx *gorm.DB) {
		if tx.Statement.Table == "posts" {
			postQueries.Add(1)
		}
	})
	if err != nil {
		t.Fatalf("注册查询回调失败: %v", err)
	}

	const missingID = 999999
	const requests = 200

	ctx := context.Background()
	for i := 0; i < requests; i++ {
		_, err := env.Get(ctx, missingID)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("第 %d 次请求 err = %v，期望 ErrPostNotFound", i+1, err)
		}
	}

	got := postQueries.Load()
	t.Logf("穿透复现：%d 次请求，数据库 posts 查询 %d 次，缓存 gets=%d",
		requests, got, func() int { g, _, _ := fc.counts(); return g }())
	if got != 1 {
		t.Fatalf("数据库 posts 查询 %d 次，期望 1 次（负缓存生效后）", got)
	}
}
