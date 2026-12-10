package service

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"blog/pkg/cache"
	"blog/pkg/logger"
)

// 缓存报错 + 文章不存在：仍返回 404，不能变成 5xx。
func TestCacheErrorNotFoundStillNotFound(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	fc.err = errors.New("redis down")
	env.PostService = env.WithCache(fc)

	_, err := env.Get(context.Background(), 999999)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v，期望 ErrPostNotFound", err)
	}
}

// 写操作后清缓存失败，不影响写本身的结果。
func TestCacheDelErrorDoesNotFailUpdate(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	fc.err = errors.New("redis down")
	env.PostService = env.WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "旧标题", "正文")

	updated, err := env.Update(context.Background(), false, user.ID, post.ID, strPtr("新标题"), nil)
	if err != nil {
		t.Fatalf("缓存删除失败不应影响 Update: %v", err)
	}
	if updated.Title != "新标题" {
		t.Fatalf("标题 = %q", updated.Title)
	}
}

// Redis 不可达（真实客户端、死端口）：详情仍从数据库返回，且不拖慢请求。
func TestCacheDownDegradesToDatabase(t *testing.T) {
	env := newTestPostService(t)
	env.PostService = env.WithCache(cache.NewRedis("127.0.0.1:1", "", 0))

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "正文")

	start := time.Now()
	got, err := env.Get(context.Background(), post.ID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Redis 不可达时 Get 失败: %v", err)
	}
	if got.Title != "标题" {
		t.Fatalf("标题 = %q", got.Title)
	}
	if elapsed > time.Second {
		t.Fatalf("降级耗时 %v，期望 1s 内（短超时 + 不重试）", elapsed)
	}
}

// 缓存故障日志：级别 warn，带文章 ID 与请求的 request_id，不包含文章内容。
func TestCacheWarnHasNoContent(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	fc.err = errors.New("redis down")

	var buf bytes.Buffer
	logSink := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	env.PostService = env.WithCache(fc).WithLogger(logSink)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "秘密标题", "秘密正文")

	ctx := logger.WithContext(context.Background(), logSink.With("request_id", "trace-cache"))
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("Get 失败: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "level=WARN") {
		t.Fatalf("期望 warn 日志，实际: %q", out)
	}
	if !strings.Contains(out, "post_id=") {
		t.Fatalf("日志缺少文章 ID: %q", out)
	}
	if !strings.Contains(out, "request_id=trace-cache") {
		t.Fatalf("日志缺少请求级 request_id: %q", out)
	}
	if strings.Contains(out, "秘密标题") || strings.Contains(out, "秘密正文") {
		t.Fatalf("日志泄露了文章内容: %q", out)
	}
}
