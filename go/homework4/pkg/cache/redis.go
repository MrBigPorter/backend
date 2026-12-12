package cache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis 是 Store 的 Redis 实现。
// 客户端在 NewRedis 时只构造、不拨号：Redis 没起来时构造仍然成功，
// 由启动流程调用 Ping 决定是否启用缓存。
type Redis struct {
	client *redis.Client
}

var _ Store = (*Redis)(nil)

// NewRedis 构造 Redis 客户端。
// 超时故意设得很短：缓存是加速层，读写慢了就立刻放弃、退化为查库，
// 不能把请求拖到 Redis 的默认超时（秒级）。
func NewRedis(addr, password string, db int) *Redis {
	return &Redis{
		client: redis.NewClient(&redis.Options{
			Addr:          addr,
			Password:      password,
			DB:            db,
			DialTimeout:   500 * time.Millisecond,
			DialerRetries: 1, // 拨号只试一次：默认 5 次会在 Redis 挂掉时把请求拖到秒级
			ReadTimeout:   50 * time.Millisecond,
			WriteTimeout:  50 * time.Millisecond,
			MaxRetries:    -1, // 不重试：0 表示默认 3 次，-1 才是关闭
			PoolSize:      10,
		}),
	}
}

// Ping 用于启动时探活。返回 nil 表示可以启用缓存。
func (r *Redis) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

// Get 读取缓存。key 不存在时返回 ErrMiss，其他错误（连接失败、超时）原样返回，
// 让调用方区分「未命中」和「缓存故障」。
func (r *Redis) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := r.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrMiss
	}
	return val, err
}

func (r *Redis) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return r.client.Set(ctx, key, value, ttl).Err()
}

// SetNX 只在 key 不存在时写入，SET key value NX EX ttl 一条命令完成「判断+占位」。
// 用于重发冷却：返回 true 表示本次抢到，false 表示还在冷却期里。
func (r *Redis) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	return r.client.SetNX(ctx, key, value, ttl).Result()
}

func (r *Redis) Del(ctx context.Context, key string) error {
	return r.client.Del(ctx, key).Err()
}

func (r *Redis) Close() error {
	return r.client.Close()
}
