# Proposal

## Why

当前限流器的 key 记录只在后台定时清理，两次清理之间大量唯一 IP/用户涌入会让 map 持续增长，缺少内存硬上限；进程关闭时 `Close()` 只通知清理 goroutine 停止，没有等待它真正退出，生命周期不确定。

## What Changes

- 新增 `rate_limit_max_entries` 配置，默认 10000，启动校验必须大于 0，支持环境变量 `RATE_LIMIT_MAX_ENTRIES` 覆盖。
- 每个限流器实例的 key 条目数不超过该上限；插入新 key 且 map 已满时，删除 `lastSeen` 最早的一条记录。
- `Close()` 等待后台清理 goroutine 真正退出，并保持重复/并发调用安全。
- 保持现有 429/`42900`、`Retry-After`、OPTIONS 跳过、按 key 隔离和公开/上传限流分离行为不变。

## Capabilities

### New Capabilities

- `rate-limit-hardening`: 限流器每条目数量硬上限、满时淘汰最旧记录、后台清理任务确定性关闭及对应配置约束。

### Modified Capabilities

（无：既有 `production-baseline` 与 `file-upload` 的限流响应与隔离要求不变。）

## Impact

- 代码：`middleware/ratelimit.go`、`config/config.go`、`internal/app/build.go` 及对应测试。
- 配置：`config/config.dev.yaml`、`config/config.prod.yaml` 和 `docs/environment.md` 增加新配置项。
- 文档：`docs/runbook.md`、`docs/testing.md`、`docs/roadmap.md` 同步说明与状态。
- 不新增外部依赖、指标、API 路由或数据库变更。
