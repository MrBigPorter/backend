# performance-baseline Specification

## Purpose

为迭代 7 的并发与高负载优化建立可重复、可比较的性能基线：在改动前记录服务主路径的延迟、吞吐、分配与连接池占用，并验证并发正确性与 goroutine 生命周期，使后续优化有真实前后对照。

## Requirements

### Requirement: 可重复压测基线与固定口径
系统 SHALL 提供服务层 `BenchmarkGetPost` 与 `BenchmarkCreateComment` 基准，覆盖串行和 `RunParallel` 并发子基准。基准 MUST 只连接 `TEST_DATABASE_URL` 指向的独立测试库，执行正式迁移并准备确定性夹具，固定连接池最大连接 25、空闲连接 10；每次运行 MUST 输出 `ns/op`、`allocs/op`、p50/p99 延迟与 QPS，并在结束时清理夹具。

#### Scenario: 运行基准输出指标
- **WHEN** 以 `TEST_DATABASE_URL` 指向测试库执行 `go test -run '^$' -bench 'BenchmarkGetPost|BenchmarkCreateComment' -benchmem -count=3 ./service`
- **THEN** 两个基准的串行与并发子基准均输出 `ns/op`、`allocs/op`、p50、p99 与 QPS，命令退出码为 0

#### Scenario: 缺少测试库
- **WHEN** 未设置 `TEST_DATABASE_URL` 直接运行基准测试或通过压测脚本运行
- **THEN** 直接运行基准时以 Skip 明确跳过；脚本打印明确错误并非零退出，不连接任何数据库

#### Scenario: 夹具与数据库边界
- **WHEN** 基准执行完成
- **THEN** 测试夹具被清理；整个过程只使用 `TEST_DATABASE_URL`，不读取 `DATABASE_URL`、不写入开发库或其他非测试库

### Requirement: 并发正确性与 goroutine 泄漏检查
并发用例 MUST 在 `-race` 下覆盖公开文章详情读取与评论创建的并发调用，断言全部成功、结果数量正确且无数据竞争；应用装配并关闭限流清理、日志队列 worker 与数据库连接池后，MUST 用 goleak 断言不残留后台 goroutine。上述检查 MUST 作为常规测试运行，而不是仅存在于手工脚本。

#### Scenario: 并发读写无竞态
- **WHEN** 在 `go test -race` 下用屏障同时放行多个 goroutine 调用详情读取与评论创建
- **THEN** 全部调用成功，评论数量与调用次数一致，测试通过且无数据竞争报告

#### Scenario: 关闭后无 goroutine 泄漏
- **WHEN** 构造启用限流器、异步日志队列与数据库连接池的应用依赖，执行排空并关闭
- **THEN** goleak 不报告应用遗留的后台 goroutine，测试通过

#### Scenario: 泄漏会阻断测试
- **WHEN** 关闭流程后仍有属于应用的后台 goroutine 存活
- **THEN** 生命周期测试失败并输出泄漏 goroutine 栈信息

### Requirement: pprof 采样与连接池观测
系统 MUST 提供按需 pprof 采样入口，支持 `cpu`、`heap`、`block`、`mutex` 四类 profile，默认把产物写入被忽略的 `tmp/bench/` 并输出可供 `go tool pprof -top` 查看的摘要或命令；采样 MUST NOT 在 CI 或 `make verify` 中执行。压测报告 MUST 记录连接池的 `MaxOpenConnections`、`Open`、`InUse`、`Idle`、`WaitCount` 与 `WaitDuration`。

#### Scenario: 四类 profile 可生成
- **WHEN** 对指定基准依次以 `PROFILE=cpu`、`heap`、`block`、`mutex` 运行采样入口
- **THEN** 每次退出码为 0，`tmp/bench/` 下生成对应非空 profile 文件，并打印 pprof 查看命令或 top 摘要

#### Scenario: 非法 profile 参数拒绝
- **WHEN** `PROFILE` 不在四类白名单内
- **THEN** 命令非零退出，不生成文件，也不执行基准负载

#### Scenario: 连接池口径可核对
- **WHEN** 基准执行结束打印连接池统计
- **THEN** 最大连接为 25、空闲为 10，`Open`、`InUse`、`Idle`、`WaitCount`、`WaitDuration` 均有数值并写入基线报告

### Requirement: 基线报告与对比口径
基线结果 MUST 写入 `docs/benchmarks/YYYY-MM-DD-iteration7-baseline.md`，包含实际日期、环境（提交、Go 与 PostgreSQL 版本、CPU/内存）、夹具规模、固定命令、原始输出摘要、`ns/op`、`allocs/op`、p50/p99、QPS、连接池统计、`-race`/goleak 结果与 pprof 热点摘要。数字 MUST 来自真实运行，不得预填；未测量项 MUST 标注原因；报告 MUST 说明单机测试库结论不代表生产容量。

#### Scenario: 报告内容可复核
- **WHEN** 按报告中的固定命令重新运行基准与 profile
- **THEN** 使用与报告相同的夹具、连接池配置和指标口径，报告中的摘要数字可对应到原始输出

#### Scenario: 未测量不伪造
- **WHEN** 某项 profile 或环境数据未采集
- **THEN** 报告明确标注未测量及原因，不填写估算值

#### Scenario: 单机边界
- **WHEN** 报告给出基线结论
- **THEN** 明确说明结果来自单机测试库且不在 CI 中运行，不代表生产 QPS 或 p99 容量承诺

### Requirement: 隔离、失败与 CI 边界
基线脚本、profile 与报告 MUST NOT 进入 CI 或 `make verify`；常规测试门禁 MUST 运行 `-race` 与 goleak 用例。脚本 MUST 在 `TEST_DATABASE_URL` 缺失、数据库不可连接或基准失败时非零退出；MUST NOT 自动启停共享容器、清理非测试库或读取生产连接配置。

#### Scenario: 缺配置或数据库失败
- **WHEN** 未设置 `TEST_DATABASE_URL` 或测试数据库不可连接时运行压测脚本
- **THEN** 脚本非零退出并提示需要目标测试库，不创建或清理其他数据库

#### Scenario: 不进入 CI 与 verify
- **WHEN** 检查 CI workflow 与 Makefile 的 `verify` 目标
- **THEN** 不包含压测、profile 或报告生成命令；CI 的 `go test -race` 包含并发与 goleak 用例

#### Scenario: 不触碰共享环境
- **WHEN** 执行压测或 profile 入口
- **THEN** 不调用 Docker、Compose、共享数据库或观测栈，只使用显式测试库连接与本地 `tmp/` 目录
