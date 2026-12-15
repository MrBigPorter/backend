# Tasks

## 1. 基线辅助与依赖

- [x] 1.1 引入 `go.uber.org/goleak` 依赖并整理 `go.mod`/`go.sum`；验证：`go list -m go.uber.org/goleak` 输出具体版本，且 `go test ./internal/app` 编译通过。
- [x] 1.2 将 `service` 的 `newTestPostService` / `newTestCommentService` 及相关夹具辅助拓宽为接收 `testing.TB`（保持 `TEST_DATABASE_URL` 缺失跳过、`migrations.Up`、清空夹具、连接池最大 25 / 空闲 10、关闭连接），并暴露 `*sql.DB` 或 `Stats()` 供基准采集连接池；新增延迟统计辅助（按 `b.N` 预分配、串行下标写入 / 并行原子游标写入、结束后排序并按 `ceil(p*n)-1` 计算 p50/p99）、无数据库单测 `TestLatencyRecorderQuantiles`（空、单样本、1..100、10,000 样本）；验证：`go test -run TestLatencyRecorderQuantiles -count=1 ./service` 通过，现有 service 测试仍可编译。
- [x] 1.3 在基准辅助中提供结束时的连接池统计输出：`b.StopTimer()` 后读取 `sql.DB.Stats()`，用 `b.ReportMetric` 输出 `pool-open`、`pool-inuse`、`pool-idle`、`pool-wait-count`、`pool-wait-ms` 并记录配置的 25/10；验证：任务 2.1/2.2 的基准输出中出现上述指标且与 `Stats()` 字段一致。

## 2. 服务层基准、并发正确性与泄漏检查

- [x] 2.1 新增 `service/post_bench_test.go` 中的 `BenchmarkGetPost`，包含 `serial` 与 `parallel` 子基准：固定 1 个用户 + 1 篇已发布文章，默认 `Noop` 缓存、不接计数器/布隆/日志，开启 `b.ReportAllocs()`，输出 `p50-ms`、`p99-ms`、`qps` 与连接池指标，清理夹具；验证：设置独立测试库 `TEST_DATABASE_URL` 后运行 `go test -run '^$' -bench '^BenchmarkGetPost$' -benchmem -count=1 ./service` 两个子基准均有完整输出并退出 0，连续运行两次不因残留夹具冲突失败。
- [x] 2.2 新增 `service/comment_bench_test.go` 中的 `BenchmarkCreateComment`，包含 `serial` 与 `parallel` 子基准：固定 1 个用户 + 1 篇已发布文章，使用合法正文（1–1000 字符），每次迭代创建评论并检查无错误，输出与清理同任务 2.1；验证：`TEST_DATABASE_URL=... go test -run '^$' -bench '^BenchmarkCreateComment$' -benchmem -count=1 ./service` 两个子基准通过、退出 0，连续运行两次无夹具冲突。
- [x] 2.3 新增并发正确性测试 `TestGetPostBaselineConcurrent`（`service/post_bench_test.go`）与 `TestCreateCommentBaselineConcurrent`（`service/comment_bench_test.go`）：使用 barrier channel 同时放行 50 个 goroutine，分别断言读全部成功、写全部成功且评论行数精确增加 50；验证：`TEST_DATABASE_URL=... go test -race -run 'TestGetPostBaselineConcurrent|TestCreateCommentBaselineConcurrent' -count=1 ./service` 通过且无 race 报告。
- [x] 2.4 在 `internal/app/build_test.go` 新增 `TestDepsCloseNoGoroutineLeak`：启用限流清理、异步日志队列与数据库池，构建后确认后台 goroutine 增加，再调用 `drainLogs` 与 `close`，最后调用 `goleak.VerifyNone(t)` 断言无残留（残留时由 goleak 输出堆栈并使测试失败）；保留现有 `TestDepsCloseStopsBackgroundGoroutines`；验证：`TEST_DATABASE_URL=... go test -race -run TestDepsCloseNoGoroutineLeak -count=1 ./internal/app` 通过。
- [x] 2.5 更新 `docs/testing.md` 迭代 7「压测与观测基线」条目，写入 `BenchmarkGetPost`、`BenchmarkCreateComment`、两个并发测试、`TestDepsCloseNoGoroutineLeak` 与 `goleak`、`-race` 运行命令；验证：文档中的命令可逐字复制执行，测试/基准名与代码一致。

## 3. pprof 采样、脚本与 Makefile

- [x] 3.1 先核实当前 Go 版本下 `go test` 的 `-cpuprofile`、`-memprofile`、`-blockprofile`、`-mutexprofile` 输出与采样率要求，把结论（是否需要显式设置 runtime 采样率、使用的参数）记录到 `scripts/bench-profile.sh` 注释与报告；验证：最小基准命令能产出非空 profile，结论有命令依据。
- [x] 3.2 新增可执行脚本 `scripts/bench-baseline.sh`：`set -euo pipefail`，要求 `TEST_DATABASE_URL` 非空且数据库名以 `_test` 结尾（否则非零退出），绝不回退 `DATABASE_URL`，打印脱敏 DSN，创建 `tmp/bench/`，运行 `go test -run '^$' -bench 'BenchmarkGetPost|BenchmarkCreateComment' -benchmem -count=${COUNT:-3} ./service` 并将输出写入 `tmp/bench/baseline-<timestamp>.log`，任一步失败非零退出；验证：未设置环境变量、库名不为 `_test`、测试库不可达三种情况均非零退出且不泄露密码；测试库可用时 `COUNT=1` 退出 0 且日志包含全部指标。
- [x] 3.3 新增可执行脚本 `scripts/bench-profile.sh`：支持 `PROFILE=cpu|heap|block|mutex`（默认 `cpu`）与 `TARGET=BenchmarkGetPost|BenchmarkCreateComment`（默认 `BenchmarkGetPost`），同样校验 `TEST_DATABASE_URL` 与 `_test` 后缀，运行前拒绝非法 `PROFILE`/`TARGET`，将测试二进制与 profile 写入 `tmp/bench/profiles/`（使用 `-o` 避免在当前目录留下 `service.test`，`tmp/` 已忽略），结束后打印 `go tool pprof -top` 命令与摘要；验证：非法 `PROFILE` 在运行基准前非零退出；测试库可用时四种 profile 均退出 0、文件非空且 `go tool pprof -top` 可读取。
- [x] 3.4 在 `Makefile` 增加 `.PHONY` 目标 `bench` 与 `bench-profile`（支持 `PROFILE`、`TARGET`、`COUNT` 变量）分别调用上述脚本，不加入 `verify`、`test` 或 CI；同时在 `docs/testing.md` 写明命令用法；验证：`make -n bench`、`make -n bench-profile` 显示脚本调用，`make -n verify` 不含 bench/profile，`.github/workflows/` 中无 bench/profile 调用。

## 4. 真实基线、报告与文档同步

- [x] 4.1 在实施当天对独立测试库运行真实基线：执行 `TEST_DATABASE_URL=postgres://blog:blog@localhost:5433/blog_test?sslmode=disable make bench`（默认 3 轮）以及 `PROFILE=cpu`、`heap`、`block`、`mutex` 四次 `make bench-profile`，输出保存在 `tmp/bench/`；验证：命令全部退出 0，基准输出含串行/并行子基准、`ns/op`、`allocs/op`、p50/p99、QPS、连接池指标，四个 profile 文件非空且基准后测试库夹具已清理，未启动或停止任何 Docker/共享服务。
- [x] 4.2 新增 `docs/benchmarks/YYYY-MM-DD-iteration7-baseline.md`（日期取实际运行日）：记录环境（commit、`go version`、PostgreSQL 版本、CPU/内存）、固定夹具与口径（`Noop` 缓存、pool 25/10、`b.N`、`-count=3`）、原始命令、三轮结果与中位数、p50/p99/QPS/allocs、连接池统计、`-race` 与 goleak 结果、pprof top 摘要、已知边界（单机测试库不代表生产容量、插桩开销、未测项原因）；验证：数字逐项与 `tmp/bench/` 原始输出一致，无预估占位、无密码/token/邮箱，包含单机边界说明。
- [x] 4.3 同步文档：更新 `docs/testing.md` 迭代 7 基线小节（脚本、报告路径与命令），更新 `docs/roadmap.md` 第 0 项状态为已实现并链接报告与脚本（日期按实际实施日），不把迭代 7 第 1–6 项标为完成；验证：`git diff --check` 通过，文档路径与仓库实际文件一致。

## 5. 集成验收与对抗性反查

### 跨层副作用表与三问结论

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| `make bench` | 测试用户、文章、评论夹具 | `TEST_DATABASE_URL` 独立测试库 | 迁移 → 清空 → 造夹具 → 测量 → 清理 | 脚本非零退出，不产出报告数字；残留夹具由下次清空 | 测试库残留夹具与未释放连接，重跑前清空；不影响其他库 |
| `make bench-profile` | 基准夹具与 profile/测试二进制 | 测试库、`tmp/bench/profiles/` | 基准结束后由测试二进制写出 profile | 非零退出，不生成报告轮次 | `tmp/` 内可能留下半成品，下次覆盖/手动清 |
| `go test -race ./internal/app` | goroutine 与内存状态 | 进程内存 | `build` → `drainLogs` → `close` → `goleak` | 测试失败并输出泄漏栈 | 测试进程退出回收资源 |

**三问结论**：

1. 谁先于谁：夹具在计时前完成，测量在清理前完成；`drainLogs`/`close` 先于 `goleak.VerifyNone`；否则会把建数据耗时计入基准或把退出中的 goroutine 误判为泄漏。
2. 一个成功一个失败：基准调用成功但清理失败时测试/脚本失败、不生成报告数字；报告只记录真实成功轮次，不补填失败轮次为通过。
3. 中途被 kill：测试进程退出断开连接，测试库可能残留夹具，由下一次清空覆盖；profile 半成品留在被忽略的 `tmp/bench/`，不污染仓库。

**不变量**：`setup(fixture)` happens-before 计时；测量 happens-before `cleanup`；`drainLogs && close` happens-before `goleak.VerifyNone`；bench/profile/report 不被 `make verify` 或 CI 调用。

- [x] 5.1 运行矩阵门禁与格式检查：`make check-matrix ALL=1`、`git diff --check`；验证：矩阵检查输出变更 `7/7` 且无占位或缺失测试名。
- [x] 5.2 运行影响面回归：`TEST_DATABASE_URL=... go test -race -count=1 ./service ./internal/app`，并执行 `make test`、`make check-tests`；验证：全部通过、无 race、无 goroutine 泄漏，包级测试门禁通过。
- [x] 5.3 边界审计：核对 `git diff --name-only` 仅包含本变更新增/更新文件（service 测试与辅助、`internal/app` 测试、`go.mod`/`go.sum`、脚本、`Makefile`、观测/报告文档）；确认未改产品 API、迁移、Compose/观测配置；确认 `verify`/CI 未调用 bench/profile、脚本无 `DATABASE_URL` 回退且无 Docker 操作、报告与日志无凭据或敏感信息；验证：上述 grep/差异检查有记录且无异常。

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 2.1、2.2、4.1：分别运行 `go test -run '^$' -bench '^BenchmarkGetPost$' -benchmem -count=3 ./service` 与 `go test -run '^$' -bench '^BenchmarkCreateComment$' -benchmem -count=3 ./service` 及 `make bench`，串行/并行子基准确有结果且含 `ns/op`、`allocs/op`、`p50-ms`、`p99-ms`、`qps`、连接池指标 |
| 反例 | 覆盖 | 任务 3.2、3.3：`scripts/bench-baseline.sh` 在缺少 `TEST_DATABASE_URL`、库名不以 `_test` 结尾时非零退出且不泄露密码；`scripts/bench-profile.sh` 拒绝非法 `PROFILE`/`TARGET` 并非零退出 |
| 并发 | 覆盖 | 任务 2.3：`TestGetPostBaselineConcurrent`、`TestCreateCommentBaselineConcurrent` 用 barrier 并发 50 goroutine，配合 `go test -race` 与 `parallel` 子基准验证无 race、结果与行数精确 |
| 异常故障 | 覆盖 | 任务 2.4、3.2：测试库不可达时脚本非零退出；`TestDepsCloseNoGoroutineLeak` 在 close 后残留 goroutine 时由 `goleak.VerifyNone` 失败并打印栈；基准调用返回错误即测试失败 |
| 生命周期 | 覆盖 | 任务 2.1、2.2、2.4：基准夹具 `t.Cleanup` 清空并关闭测试库连接，连续两次运行无冲突；`TestDepsCloseNoGoroutineLeak` 验证 build → drain → close → 无残留 goroutine |
| 数据量 | 覆盖 | 任务 1.2、4.1、4.2：`TestLatencyRecorderQuantiles` 覆盖 10,000 样本；默认 `-count=3 -benchtime=1s` 记录真实 `b.N`、三轮结果、连接池 `WaitCount`/`WaitDuration`，清理后评论行数归零且无未清理夹具 |
| 安全 | 覆盖 | 任务 3.2、5.3：脚本要求 `_test` 库、脱敏 DSN、不回退 `DATABASE_URL`；`git diff` 与 grep 核对不触碰共享容器/开发库/生产配置，报告与日志无密码/token/邮箱 |

## Workflow follow-up

- 实现完成并通过门禁后，再执行 OpenSpec 归档流程并同步主规格（本轮规划阶段不归档、不实现）。
