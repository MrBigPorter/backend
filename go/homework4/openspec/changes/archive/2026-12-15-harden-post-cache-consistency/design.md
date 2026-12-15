# Design: harden-post-cache-consistency

## Context

当前 `PostService.Get` 的缓存未命中路径在 `singleflight` 闭包内查库，然后直接 `cache.Set(detail)` 或 `cache.Set(miss)`；更新、删除、发布成功后调用 `invalidatePostCache` 删除两个 key。若读请求在写请求删除缓存之后才回填，旧值会重新进入 Redis 并存活一个 TTL。

现有实现已具备负缓存、`singleflight`、TTL 抖动、双删和 Redis 故障降级，本变更只补齐回填竞态与测试缺口。

## Approaches

1. **进程内全局缓存版本号（选用）**
   - `PostService` 增加 `cacheMu sync.Mutex` 与 `cacheEpoch uint64`。
   - 读 miss 在 `singleflight` 闭包内查库前读一次版本号。
   - 写操作成功后：锁内 `cacheEpoch++`，再删除 detail/miss key。
   - 读回填先 `Set`，再检查版本号是否仍等于查库前记录的值；变了就删除刚写的 key。
   - 优点：内存 O(1)、无 map 清理、无后台 goroutine、代码简单，彻底阻止旧值长期留存。
   - 取舍：任何文章写操作都可能让另一个文章正在进行的回填被删除，只造成一次额外缓存 miss，不会产生错误数据；单实例边界内有效。
2. **每文章版本 map + refcount（放弃）**
   - 精确到单篇文章，但需管理引用计数和清理，复杂且容易出生命周期 bug；当前场景没有必要。
3. **延迟双删（放弃）**
   - 只能缩小不一致窗口，查询慢于延迟时间仍会写回旧值，还需后台 goroutine 与停机等待。

## Detailed Design

### 字段

```go
cacheMu    sync.Mutex
cacheEpoch uint64
```

### 版本操作

- `snapshotCacheEpoch()`：锁内返回当前 `cacheEpoch`。
- `invalidatePostCache(ctx, postID)`：先锁内 `cacheEpoch++`，解锁后按原逻辑删除 `PostDetailKey` 与 `PostMissKey`，删除失败继续记录缓存告警。
- 回填流程：`Get` 的 `singleflight` 闭包在查库前获取 `epoch := snapshotCacheEpoch()`；详情/负缓存 `Set` 后调用版本校验，若 `snapshotCacheEpoch() != epoch`，删除刚写入的对应 key（失败只记告警）。

### 为什么不需要在 Set 期间持锁

按以下顺序检查所有交错：

- 写先加版本并删除，读后写：读的版本校验发现变化并删除刚写 key。
- 读先写完并通过校验，写后加版本并删除：写删除旧 key。
- 读写完但校验前写加版本：读校验发现变化并删除刚写 key。
- 写只加版本、尚未删除时新读回填：旧读校验删除新 key 或写删除新 key，最多导致一次 miss，不会留下旧数据。

同一文章 ID 同时只有一个 `singleflight` 领头请求回填，因此旧请求的补偿删除不会误删同一篇文章的更新快照。不同文章使用不同缓存 key，全局版本变化只会多删自己的 key。

### 不变项

- 缓存命中仍只调用 `FindPublishedMeta`。
- 负缓存 TTL 10 秒、详情 TTL 60–75 秒、双删顺序与告警限频不变。
- 不新增 goroutine、定时器、配置或响应字段。
