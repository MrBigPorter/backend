package cache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"blog/pkg/cache"
)

// Redis 不可用时：构造必须成功，Get 必须返回连接错误而不是 ErrMiss，
// 否则调用方会把「缓存故障」误判为「未命中」以外的分支。
func TestRedisUnavailable(t *testing.T) {
	r := cache.NewRedis("127.0.0.1:1", "", 0)
	defer func() {
		if err := r.Close(); err != nil {
			t.Logf("Close err = %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := r.Ping(ctx); err == nil {
		t.Fatal("Ping 期望失败，实际为 nil")
	}

	val, err := r.Get(ctx, "k")
	if err == nil {
		t.Fatalf("Get 期望连接错误，实际为 nil（val=%q）", val)
	}
	if errors.Is(err, cache.ErrMiss) {
		t.Fatalf("连接错误不应映射成 ErrMiss: %v", err)
	}

	if err := r.Set(ctx, "k", []byte("v"), time.Second); err == nil {
		t.Error("Set 期望连接错误，实际为 nil")
	}
	if err := r.Del(ctx, "k"); err == nil {
		t.Error("Del 期望连接错误，实际为 nil")
	}
}
