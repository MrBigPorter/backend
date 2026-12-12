package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"blog/config"
	"blog/pkg/cache"
)

// 没配 REDIS_ADDR 时，装配必须用 Noop，服务照常启动。
func TestBuildCacheDisabledWithoutAddr(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

	cfg := &config.Config{
		Env:            "prod",
		DatabaseURL:    dsn,
		JWTSecret:      "test-secret",
		RequestTimeout: 3 * time.Second,
		RedisAddr:      "",
	}

	d, err := build(cfg, log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	defer d.close(log)

	if _, ok := d.cacheStore.(cache.Noop); !ok {
		t.Fatalf("cacheStore = %T，期望 cache.Noop", d.cacheStore)
	}
}

// 配了地址但 Redis 连不上：构建成功、降级为 Noop、打一条 warn。
func TestBuildCacheDisabledWhenPingFails(t *testing.T) {
	dsn := testDSNWithSchema(t, true)
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	cfg := &config.Config{
		Env:            "prod",
		DatabaseURL:    dsn,
		JWTSecret:      "test-secret",
		RequestTimeout: 3 * time.Second,
		RedisAddr:      "127.0.0.1:1", // 必然连不上
	}

	d, err := build(cfg, log, slog.LevelInfo)
	if err != nil {
		t.Fatalf("Redis 不可达不应导致 build 失败: %v", err)
	}
	defer d.close(log)

	if _, ok := d.cacheStore.(cache.Noop); !ok {
		t.Fatalf("cacheStore = %T，期望降级为 cache.Noop", d.cacheStore)
	}
	if !bytes.Contains(buf.Bytes(), []byte("Redis 连接失败")) {
		t.Fatalf("缺少 Redis 连接失败 warn，日志: %s", buf.String())
	}
}

// closeSpy 记录 Close 是否被调用，并可注入错误。
type closeSpy struct {
	closed bool
	err    error
}

func (c *closeSpy) Get(context.Context, string) ([]byte, error)              { return nil, cache.ErrMiss }
func (c *closeSpy) Set(context.Context, string, []byte, time.Duration) error { return nil }
func (c *closeSpy) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return true, nil
}
func (c *closeSpy) Del(context.Context, string) error { return nil }
func (c *closeSpy) Close() error {
	c.closed = true
	return c.err
}

// 停机时必须关闭缓存连接。
func TestDepsCloseClosesCache(t *testing.T) {
	spy := &closeSpy{}
	d := &deps{cacheStore: spy}
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

	d.close(log)

	if !spy.closed {
		t.Fatal("deps.close() 没有关闭缓存")
	}
}

// 关缓存失败只记 warn，不 panic、不影响后续关闭。
func TestDepsCloseLogsCacheError(t *testing.T) {
	spy := &closeSpy{err: errors.New("cache close boom")}
	d := &deps{cacheStore: spy}

	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	d.close(log)

	if !bytes.Contains(buf.Bytes(), []byte("关闭缓存失败")) {
		t.Fatalf("缺少关闭缓存失败的 warn，日志: %s", buf.String())
	}
}
