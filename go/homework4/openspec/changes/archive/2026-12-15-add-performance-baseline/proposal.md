# Proposal

## Why

迭代 7 准备加固并发与高负载能力，但仓库目前只有 middleware 的少量 Benchmark，缺少文章详情读取与评论创建两条主路径的压测基线、pprof 采样、连接池口径和 goroutine 泄漏检查。没有改动前的真实数字，后续优化无法判断是否提速，也容易把并发回归或泄漏带进代码。

## What Changes

- 新增可重复执行的压测基线：`BenchmarkGetPost` 与 `BenchmarkCreateComment`，覆盖串行与并发场景，固定测试库、夹具、连接池和命令口径。
- 基准结果记录 `ns/op`、`allocs/op`、p50/p99 延迟、QPS 与 `sql.DBStats` 连接池统计。
- 引入 `goleak` 生命周期检查，并补充 `-race` 下的并发读取/写入用例。
- 提供按需 pprof 采样脚本与 Makefile 入口，覆盖 CPU、heap、block、mutex，输出到被忽略的 `tmp/bench/`。
- 在 `docs/benchmarks/` 写入一份带真实数字的迭代 7 基线报告；压测、profile 与报告不进入 CI 或 `make verify`。

## Capabilities

### New Capabilities

- `performance-baseline`: 定义可重复的服务层压测基线与指标口径、并发正确性与 goroutine 泄漏检查、pprof/连接池观测以及实测报告要求。

### Modified Capabilities

无。本次只新增性能基线能力，不改变现有 HTTP API、业务语义、数据库结构或观测栈行为。

## Impact

- 代码与测试：`service/` 下的基准和测试辅助、`internal/app/` 生命周期测试、`go.uber.org/goleak` 依赖。
- 脚本与入口：`scripts/` 新增压测与 profile 脚本，`Makefile` 增加显式按需目标。
- 文档：新增 `docs/benchmarks/` 基线报告，更新 `docs/testing.md` 与 `docs/roadmap.md` 的实施状态。
- 运行环境：只使用 `TEST_DATABASE_URL` 指向的独立测试库；不改产品接口、迁移、Compose、共享容器或观测栈。
