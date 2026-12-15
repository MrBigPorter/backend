# Proposal: harden-post-cache-consistency

## Why

公开详情已有负缓存、`singleflight`、TTL 抖动与写后双删，但缓存未命中的读请求在查库完成后直接回填缓存。若更新/删除/发布恰好在「查库完成」与「回填」之间提交，旧快照或「不存在」会被写回缓存，导致更新后最多 60–75 秒读到旧内容，或发布后最多 10 秒继续 404。

此外，迭代 7 验收要求的「1000 并发热点只回源 1 次」缺少精确测试，现有并发读更新测试用 `time.Sleep` 猜时序。

## What Changes

- 在 `PostService` 增加进程内缓存版本号（`cacheEpoch`）：每次写操作成功后递增并删除 detail/miss key；读 miss 在查库前记录版本，回填后若版本变化则删除刚写的 key。版本号是单个 `uint64`，常量内存、无后台 goroutine。
- 缓存详情与负缓存回填都受版本保护；缓存命中路径、响应字段、TTL、负缓存时长和故障降级语义不变。
- 新增确定性竞态测试、1000 并发单飞回源测试，并把现有依赖 `time.Sleep` 的并发读更新测试改为屏障同步。
- 修正单飞测试中「当前没有 singleflight」的过期注释。

## Capabilities

### Modified Capabilities

- `posts`: 新增公开详情缓存回填一致性要求，并明确并发 miss 只回源一次。

## Impact

- 代码：`service/post.go`、`service/post_cache_penetration_burst_test.go`、`service/post_cache_invalidation_test.go`、`service/post_cache_concurrency_test.go`、`service/post_cache_test.go`。
- 规格与文档：`openspec/specs/posts/spec.md`、`docs/testing.md`、`docs/roadmap.md`。
- 不改数据库迁移、路由、配置、响应字段或多实例缓存一致性（单实例边界，内存版本号不跨进程共享）。
