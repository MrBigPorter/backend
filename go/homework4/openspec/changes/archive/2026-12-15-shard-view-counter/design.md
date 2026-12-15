# Design

## 背景

现有 `counter.Counter` 用 `map[uint]*atomic.Int64` 保存每篇文章的待落库增量；`Inc` 为了安全地按需插入 map，对整个方法加写锁，导致所有文章的 `Add(1)` 也串行。ticker、批量 UPDATE、失败回加和停机 flush 已由 `service.PostService` 与 `internal/app` 实现，本次只改计数器的并发结构。

## 方案选择

- 方案 A（已选）：每篇文章维护固定 16 个分片 `atomic.Int64`；`Inc` 使用读锁查表、随机分片累加；写锁只用于首次创建或 `TakeBatch`/`Add`。
- 方案 B：保持单计数器，只补 1 万并发测试；实现最小，但不解决热点锁竞争，也未落地 roadmap 的分片要求。
- 方案 C：map 本身按桶分片；改动范围大，热点文章仍落在同一桶，且 `TakeBatch` 需要跨桶协调，不采用。

## 数据结构与流程

```go
const shardCount = 16

type postCounter struct {
    shards [shardCount]atomic.Int64
}

type Counter struct {
    mu sync.RWMutex
    m  map[uint]*postCounter
}
```

- `Inc(postID)`：
  1. `RLock` 查 map；命中则选 `idx := int(rand.Uint64N(shardCount))` 并 `shards[idx].Add(1)`，释放读锁。
  2. 未命中则释放读锁，改拿 `Lock` 二次检查；仍没有就创建 `postCounter` 放入 map，再累加，释放写锁。
- `Add(postID, delta)`：与 `Inc` 相同的查表/创建逻辑，delta 加到随机分片；用于 flush 失败回加。
- `Pending(postID)`：`RLock` 下对 16 片 `Load()` 求和。
- `TakeBatch(limit)`：`Lock` 下最多取 `limit` 篇文章，对每篇的 16 片执行 `Swap(0)` 求和；总和大于 0 写入 batch 并删除 map key。因为写锁会等待所有持有读锁的 `Inc` 结束，取走期间不会有并发加数落到已取走的分片。
- 分片选择使用 `math/rand/v2.Uint64N`，底层为运行时 per-P fastrand，无全局锁；不引入自定义时钟或配置。

## 正确性不变量

- 任意时刻每篇文章的待落库值等于 16 片之和。
- `Inc`/`Add` 的写入路径与 `TakeBatch` 通过同一个 `RWMutex` 互斥：只要某次 `Inc` 正在加数，`TakeBatch` 不能同时清空该文章。
- `TakeBatch` 取走后删除 key，后续 `Inc` 会重新创建计数器；旧指针不会被其它路径持有。
- flush 失败通过 `Add` 将整批增量加回，总量守恒。

## 不改的部分

- `PostService.Get` 的 `DB + Pending` 响应口径、`FlushViews` 单条批量 UPDATE、`FlushAllViews` 停机循环。
- 配置 `view_flush_interval`/`view_flush_timeout`/`view_flush_batch_size` 及默认值。
- 软删除跳过、数据库结构和 HTTP 契约。
