# Design

## Context

限流器当前用 `map[string]*rateEntry` 保存每个 key 的令牌桶和 `lastSeen`，互斥锁保护 map，后台 goroutine 定时调用 `cleanup()` 删除空闲记录。`Close()` 只关闭 `done` 通道，没有同步原语确认清理 goroutine 已退出。参见 `proposal.md` 了解动机，参见 `specs/rate-limit-hardening/spec.md` 了解行为要求。

## Goals / Non-Goals

**Goals:**
- 用尽量少的代码给每个限流器实例加条目上限和满时淘汰。
- `Close()` 返回时后台清理 goroutine 已退出，重复/并发调用安全。
- 新增配置沿用现有加载、环境变量和校验方式。

**Non-Goals:**
- 不实现链表 LRU、时钟注入或测试专用钩子。
- 不新增指标、日志字段、封禁机制或拒绝新 key 的策略。
- 不修改 429 响应、限流 key 构造、清理间隔和路由装配顺序。

## Decisions

### 1. 满时扫描删除最旧记录

`rateEntry` 增加保存 key 的字段，或在遍历 map 时记录 key。插入新 key 且 `len(map) >= maxEntries` 时，在锁内遍历 map 找到 `lastSeen` 最早的条目并 delete，再创建新条目。`maxEntries` 通过 `NewRateLimiter` 新增参数传入；直接调用时若小于 1 按 1 处理，保证 map 始终有界。配置层另行拒绝非正数，正常启动不会走到兜底。

选择原因：复用现有 map 和 `lastSeen`，没有新数据结构；只有达到上限后插入新 key 才发生 O(maxEntries) 扫描，代码易读。未选链表 LRU：更快但需要额外节点和移动逻辑，超出本次学习范围。

### 2. 用 `sync.WaitGroup` 等待清理 goroutine

构造时在启动 `go m.cleanupLoop()` 前执行 `wg.Add(1)`，`cleanupLoop` 内 `defer wg.Done()` 并继续 `defer ticker.Stop()`。`Close()` 先通过 `once.Do` 关闭 `done`，随后调用 `wg.Wait()`。`sync.Once` 保证重复和并发调用只关闭一次通道；`WaitGroup` 保证所有调用都在 goroutine 退出后才返回。

### 3. 配置与装配

在 `config.Config` 增加 `RateLimitMaxEntries`，默认 10000，环境变量 `RATE_LIMIT_MAX_ENTRIES`，校验必须大于 0。`internal/app/build.go` 创建公开 IP 限流器和上传 `user:<id>` 限流器时都传入同一个配置值；两个实例各自拥有独立 map，各自最多保存 `maxEntries` 条。

## Risks / Trade-offs

- [被淘汰的 key 重新获得完整突发额度] → 这是有界内存的取舍；大量轮换 key 的洪泛可能挤掉正常 key 的记录。本次只保证内存有硬上限，不保证恶意轮换下的严格限流精度。
- [满时插入扫描整个 map] → 上限默认 10000 且仅在满后新 key 到达时扫描；若实际 key 规模很大，可后续改为链表 LRU，不改变外部规格。
- [公共与上传各存一份上限] → 进程内最多两份上限；两份独立符合现有“公开与上传限流互不影响”的要求，已在规格和文档中说明。
- [并发淘汰与清理互相影响] → 所有 map 读写在同一把互斥锁内完成；请求持有的令牌桶指针在解锁后仍由本次请求引用，不会因 map 删除而失效。

## Migration Plan

配置项有默认值，旧配置无需修改即可启动；部署时按需在配置文件或环境变量中覆盖。回滚只需恢复上一版本二进制和配置。
