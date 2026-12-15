# Tasks

## 1. 配置与启动校验

- [x] 1.1 在 `config/config.go` 增加 `RateLimitMaxEntries`（yaml 键 `rate_limit_max_entries`、环境变量 `RATE_LIMIT_MAX_ENTRIES`），默认值 10000，并在配置校验中拒绝小于等于 0 的值；验证：`config/config_test.go` 覆盖默认值、环境变量覆盖、0 和负数失败，`go test ./config -count=1` 通过。
- [x] 1.2 在 `config/config.dev.yaml`、`config/config.prod.yaml` 增加 `rate_limit_max_entries: 10000`，并更新 `docs/environment.md` 的配置表和环境变量说明；验证：示例配置可被测试加载，文档中的键名/默认值与代码一致。

## 2. 限流器有界记录与关闭等待

- [x] 2.1 修改 `middleware/ratelimit.go`：`NewRateLimiter` 增加 `maxEntries int` 参数（小于 1 按 1 处理），`rateEntry` 可定位 key；插入新 key 且 map 已满时在锁内删除 `lastSeen` 最早的记录，已存在 key 不触发淘汰；并在 `middleware/ratelimit_internal_test.go` 增加上限淘汰、最旧 key 被删、被淘汰 key 重新计数和上限为 1 的测试；验证：`go test -race ./middleware -run RateLimiter -count=1` 通过。
- [x] 2.2 在 `RateLimiter` 增加 `sync.WaitGroup`：启动清理 goroutine 前 `Add(1)`，`cleanupLoop` 退出时 `Done()`，`Close()` 关闭 `done` 后 `Wait()`；在 `middleware/ratelimit_internal_test.go` 增加重复/并发 `Close` 和 `goleak.VerifyNone` 无残留 goroutine 的测试；验证：`go test -race ./middleware -count=1` 通过且无泄漏报告。
- [x] 2.3 更新 `middleware` 现有测试与 `internal/app/build.go` 中两处 `NewRateLimiter` 调用，公开 IP 与上传 `user:<id>` 限流器都传入 `cfg.RateLimitMaxEntries`；验证：`go test -race ./middleware ./internal/app -count=1` 编译并通过受影响的限流测试；`docs/runbook.md` 更新“内存回收只靠空闲清理”的旧描述为最大条目上限加空闲清理。

## 3. 集成验收与对抗性反查

### 跨层副作用表与三问结论

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| 每次限流请求 | key 条目、最近访问时间 | 进程内存 map | 锁内查找/淘汰/插入，锁外调用 Reserve | 超限返回 429，不写数据库 | 进程退出内存回收，无持久化副作用 |
| 空闲清理 ticker | 删除空闲条目 | 进程内存 map | 与请求同一把锁；`Close` 后先停 ticker 再退出 | 清理失败不影响请求，条目受上限约束 | 进程退出内存回收 |
| `Close()` | 关闭 done、等待清理 goroutine | 进程同步状态 | 请求停止 → `Close` → 配置/缓存关闭 | 等待超时风险低（goroutine 只等 ticker/done） | 进程退出由操作系统回收 |

**三问结论**：

1. 谁先于谁：请求处理完成后才进入应用关闭；`Close` 关闭 `done` 并等待清理 goroutine 退出后才返回，随后关闭缓存与数据库连接。
2. 一个成功一个失败：淘汰或清理只是删除内存记录，不影响当前请求已持有的令牌桶指针；配置非法时启动失败，不创建限流器。
3. 中途被 kill：限流状态只在内存，无持久化数据；进程退出后无残留资源。

**不变量**：`len(limiters) <= maxEntries` 在任何锁内变更后成立；`Close` 返回 happens-before 清理 goroutine 退出；公开与上传限流器不共享 map。

- [x] 3.1 补并发与数据量测试：多个 goroutine 并发访问远超上限的唯一 key，同时触发清理，`-race` 下断言记录数始终不超过上限且无并发 map 读写；验证：`go test -race ./middleware -count=1` 通过。
- [x] 3.2 更新 `docs/testing.md` 的限流测试说明，补充最大条目、淘汰、关闭等待测试与运行命令；验证：文档测试名与代码一致，`make check-matrix ALL=1` 输出本变更 `7/7`，`make check-tests` 通过。
- [x] 3.3 运行影响面回归与格式检查：`go test ./middleware ./config -race`、`make check-matrix ALL=1`、`make check-tests`、`git diff --check`；验证：全部通过，`git diff --name-only` 仅包含本变更新增/修改文件，不涉及迁移、路由、鉴权、Compose 或外部依赖。

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 1.1、2.1：上限内不同 key 独立限流，满时保留最近访问 key；既有 HTTP 限流测试仍返回 429 + `Retry-After` |
| 反例 | 覆盖 | 任务 1.1、2.1：配置 0/负数被拒绝；超过上限时最旧 key 被淘汰、新 key 可用、被淘汰 key 重新计数 |
| 并发 | 覆盖 | 任务 2.1、3.1：`go test -race ./middleware` 下并发 allow、清理与淘汰，记录数不越界且无 data race |
| 异常故障 | 覆盖 | 任务 2.1、2.2：上限为 1 边界、重复和并发 `Close` 不 panic、不死锁 |
| 生命周期 | 覆盖 | 任务 2.2：goleak 验证 `NewRateLimiter` → `Close` 后无残留清理 goroutine |
| 数据量 | 覆盖 | 任务 3.1：插入远超上限的唯一 key，map 大小始终等于上限；原有空闲回收测试仍通过 |
| 安全 | 覆盖 | 任务 1.1、2.1：key 记录数有硬上限，配置错误信息不包含 key/IP 原文 |

## Workflow follow-up

- 实现并通过门禁后，按 OpenSpec 流程归档本 change 并同步 `openspec/specs/rate-limit-hardening/spec.md`。
