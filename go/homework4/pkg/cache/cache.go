package cache

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// Store 是缓存的最小接口。service 只依赖它，不关心背后是 Redis 还是空实现。
// 约定：key 不存在时 Get 返回 ErrMiss；其他错误原样返回，由调用方决定降级。
type Store interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Del(ctx context.Context, key string) error
	Close() error
}

// ErrMiss 表示缓存未命中（key 不存在或已过期）。
// 调用方用 errors.Is 判断，避免把「没命中」当成「缓存故障」。
var ErrMiss = errors.New("cache miss")

// Noop 是空实现：Get 永远未命中，Set/Del 什么都不做。
// REDIS_ADDR 为空或启动时 Ping 失败时注入它，接口行为退化为每次查库，但不会 nil panic。
type Noop struct{}

func (Noop) Get(ctx context.Context, key string) ([]byte, error) {
	return nil, ErrMiss
}

func (Noop) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error { return nil }
func (Noop) Del(ctx context.Context, key string) error                                  { return nil }
func (Noop) Close() error                                                               { return nil }

// 业务 key 构造函数。统一加 blog:v1: 前缀：
// blog 是应用名，v1 是快照结构版本，以后改字段可以升 v2，不用清库。
func PostDetailKey(id uint) string {
	// 文章详情快照：key 存在表示「这篇文章可公开读取」。
	return "blog:v1:post:detail:" + strconv.FormatUint(uint64(id), 10)
}

func PostMissKey(id uint) string {
	// 负缓存：key 存在表示「这个 id 已确认不存在/不可公开」，TTL 很短（10s）。
	// 没有它时，反复请求不存在的 id 会每次都打数据库（穿透）。
	return "blog:v1:post:miss:" + strconv.FormatUint(uint64(id), 10)
}
