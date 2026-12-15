# Design

## Context

见 [proposal.md](proposal.md)。当前仓库已有：

- `service.PostService.Get` 与 `service.CommentService.Create` 两条主路径；测试辅助 `newTestPostService` / `newTestCommentService` 使用 `TEST_DATABASE_URL`、执行正式迁移、清空夹具，连接池为最大 25 / 空闲 10。
- `middleware/auth_bench_test.go` 的三个基准；`internal/app/build_test.go` 的 `TestDepsCloseStopsBackgroundGoroutines` 目前用 `runtime.NumGoroutine` + 轮询，没有 `goleak`。
- `TestGetPost`/`TestCreateComment` 目标基准、pprof 采样脚本、`docs/benchmarks/` 与 `Makefile` 压测入口均不存在。
- 约束：只使用独立测试库 `TEST_DATABASE_URL`；不改产品接口、迁移、Compose、观测栈；压测与 profile 不入 CI。

## Goals / Non-Goals

**Goals:**

- 为文章详情读取和评论创建提供可重复的串行/并发压测基线，记录 `ns/op`、`allocs/op`、p50/p99、QPS 与连接池统计。
- 用 `-race` 并发用例和 `goleak` 生命周期用例覆盖正确性与泄漏边界。
- 提供按需 pprof（cpu/heap/block/mutex）采样和一份真实基线报告。

**Non-Goals:**

- 不优化业务实现、不改 HTTP API/数据库结构、不改 Redis/Kafka/Compose。
- 不建设 HTTP 压测服务或引入外部压测工具；本轮以 `testing.B` 服务层直测为准。
- 不把压测、profile 或报告数字接入 CI/`make verify`，不承诺生产容量。

## Decisions

1. **压测层选 service + 真实测试库，而不是 HTTP 全链路**
   - `service/post_bench_test.go` 提供 `BenchmarkGetPost`，`service/comment_bench_test.go` 提供 `BenchmarkCreateComment`；二者各含 `serial` 与 `parallel` 子基准（`b.RunParallel`）。
   - 复用并拓宽现有测试辅助为接收 `testing.TB`，基准与普通测试共享迁移、清空、清理逻辑，固定 `MaxOpenConns=25`、`MaxIdleConns=10`。
   - `GetPost` 使用默认 `Noop` 缓存、不接计数器/布隆/日志，测数据库读路径；`CreateComment` 用固定一个用户和一篇已发布文章，每次迭代提交一条评论。这是为了排除 Redis/外部状态波动，口径写入报告；HTTP 负载测试留给后续迭代。
   - 备选方案：用 `httptest` 压 handler；会引入鉴权、响应序列化和更多依赖，定位问题不如 service 层直接，故不选。

2. **指标口径固定且可对照**
   - 每次调用记录实际耗时到按 `b.N` 预分配的 `[]int64`，用原子游标写入（串行分支直接下标写入）；结束后排序，按最近秩法计算 p50/p99（`index = ceil(p*n)-1`，夹在 `[0,n-1]`），通过 `b.ReportMetric` 输出 `p50-ms`、`p99-ms`、`qps`（`b.N / b.Elapsed().Seconds()`），并开启 `b.ReportAllocs()`。
   - 统计记录的轻微开销计入每次测量，改动前后同一套代码测量，保证可比；报告说明它不代表无插桩性能。
   - 每个基准结束（`b.StopTimer()` 后）读取 `sql.DB.Stats()`，用 `b.ReportMetric` 输出 `pool-open`、`pool-inuse`、`pool-idle`、`pool-wait-count`、`pool-wait-ms`，并在日志中输出配置的 `MaxOpenConns=25`、`MaxIdleConns=10`；报告据此记录连接池占用。
   - 脚本默认 `-benchtime=1s -count=3`，报告列出三轮值与中位数；固定夹具：文章读 1 个用户 + 1 篇已发布文章，评论写 1 个用户 + 1 篇已发布文章、每轮新建评论。夹具清理走 `t.Cleanup`/benchmark cleanup。
   - 默认不接 Redis；`TEST_DATABASE_URL` 必须显式设置，绝不回退 `DATABASE_URL`。

3. **泄漏检查用 goleak，放在应用生命周期测试**
   - 新增依赖 `go.uber.org/goleak`（版本写入 `go.mod`/`go.sum`）。
   - 在 `internal/app` 新增 `TestDepsCloseNoGoroutineLeak`：与现有 goroutine 计数测试一样启用限流清理、异步日志队列和数据库池，先断言 `build` 后确有后台 goroutine 增加，再 `drainLogs` + `close`，最后 `goleak.VerifyNone`。
   - 若发现非应用的测试/驱动后台 goroutine，只允许对明确记录的库内部顶层函数使用 `goleak.IgnoreTopFunction` 并在测试注释写出原因；不得忽略应用自己的循环。
   - 并发正确性：`service` 新增 `TestGetPostBaselineConcurrent` 与 `TestCreateCommentBaselineConcurrent`，用 barrier channel 同时放行 goroutine，断言全部成功与数量正确；由 `go test -race` 执行。

4. **脚本与 Makefile 显式按需**
   - `scripts/bench-baseline.sh`：校验 `TEST_DATABASE_URL` 非空且数据库名以 `_test` 结尾（防止误连开发库），打印脱敏 DSN（密码替换为 `***`）；运行 `go test -run '^$' -bench 'BenchmarkGetPost|BenchmarkCreateComment' -benchmem -count=${COUNT:-3} ./service | tee tmp/bench/baseline-<timestamp>.log`；任一步失败非零退出。不碰 Docker、不启停服务。
   - `scripts/bench-profile.sh`：支持 `PROFILE=cpu|heap|block|mutex`（默认 cpu）与 `TARGET=BenchmarkGetPost|BenchmarkCreateComment`（默认 GetPost）；要求 `TEST_DATABASE_URL`，把 profile 写到 `tmp/bench/profiles/`（`tmp/` 已被 `.gitignore` 忽略），输出 `go tool pprof -top` 命令/top 摘要；非法 `PROFILE` 在运行基准前非零退出。
   - `Makefile` 新增 `.PHONY` 目标 `bench`（调用 `scripts/bench-baseline.sh`）与 `bench-profile`（`PROFILE=$(PROFILE) TARGET=$(TARGET) bash scripts/bench-profile.sh`），两者不加入 `verify`、CI 或 pre-commit。
   - 压测实现前先确认 `go test -bench -cpuprofile/-memprofile/-blockprofile/-mutexprofile` 在当前 Go 版本下的产出和是否需要设置 runtime 采样率；结论回填任务 2.2。

5. **报告格式与位置**
   - 基线报告写到 `docs/benchmarks/YYYY-MM-DD-iteration7-baseline.md`（实施当天实际日期），内容：环境（commit、`go version`、PostgreSQL 版本、CPU/内存）、固定夹具与命令、三轮及中位数指标、连接池 `MaxOpenConns/MaxIdleConns/Open/InUse/Idle/WaitCount/WaitDuration`、`-race`/goleak 结果、pprof top 摘要、已知边界。
   - 原始 profile 二进制不进仓库，只记录命令和 top 摘要；未测项写明原因，不填估算数字。

## 跨层副作用表与三问

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| `make bench` | 测试用户、文章、评论夹具 | `TEST_DATABASE_URL` 测试库 | 迁移 → 清空 → 造夹具 → 测量 → 清理 | 脚本非零退出；残留夹具由下次清空覆盖 | 测试库残留夹具与未释放连接，重跑清理；不影响其他库 |
| `make bench-profile` | 基准夹具 + profile 文件 | 测试库、`tmp/bench/` | 基准完成后再由测试二进制写出 profile | 非零退出，不执行非法 profile | 可能留下半成品 profile，位于 `tmp/` 可忽略清理 |
| `go test -race ./internal/app` | goroutine/内存状态 | 进程内存 | `build` → 排空日志 → `close` → `goleak` 检查 | 测试失败并输出泄漏栈 | 测试进程退出释放资源 |

**三问：**

1. 谁必须先于谁：夹具在 `b.ResetTimer` 前完成；所有测量在清理前完成；`drainLogs`/`close` 必须先于 goleak 检查。反过来会在计时中夹入建数据或把合法退出中的 goroutine 当泄漏。
2. 一个成功一个失败会怎样：基准调用成功但清理失败时，测试以清理错误失败、脚本非零退出，不生成报告；报告只取真实命令输出，不把失败轮次写成通过。
3. 两者之间进程被 kill：测试进程退出会断开连接，测试库可能残留夹具行；下一次 `make bench` 先清空再运行。profile 文件可能未写完，留在 `tmp/bench/`，不进入版本库。

**不变量：**

- `setup(fixture)` happens-before `StartTimer/measure`
- `measure` happens-before `cleanup(test fixtures)`
- `drainLogs && close(deps)` happens-before `goleak.VerifyNone`
- `bench/profile/report` 不被 `make verify` 或 CI 调用

## Risks / Trade-offs

- [插桩统计耗时引入额外开销] → 前后使用同一套测量代码，报告中说明数字用于自身对照，不作为绝对容量。
- [真实 PostgreSQL 受机器负载/缓存影响] → 固定夹具、固定 pool、`-count=3` 取中位数，并记录环境；不跨机器直接比较。
- [goleak 误报测试或驱动内部 goroutine] → 首次运行定位；只对带注释的已知库内部顶层函数 ignore，应用 goroutine 泄漏必须触发失败。
- [block/mutex profile 在短基准上可能无样本] → 实施时验证采样率与 `-benchtime`，无样本时在报告标注未采集原因。
- [CreateComment 基准期间评论表持续增长] → 复用同一用户和文章，记录 `b.N` 与表行数口径，结束清理；结论只用于同脚本前后对比。
- [误连开发库] → 脚本校验 `TEST_DATABASE_URL` 且要求库名以 `_test` 结尾，打印脱敏 DSN，不读取 `DATABASE_URL`。

## Migration Plan

无数据库迁移、无运行时发布步骤。实施顺序：依赖与测试 → 脚本/Makefile → 真实基线运行与报告 → 文档与门禁。回滚只需撤销本次提交；不影响生产路径。

## Open Questions

- `-blockprofile` / `-mutexprofile` 在当前 Go 版本的采样行为在实施时用最小命令核实；如需显式设置 `runtime` 采样率，记录在实施任务的验证结果中，不改变接口与任务拆分。
