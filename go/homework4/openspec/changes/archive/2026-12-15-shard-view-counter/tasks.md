# Tasks

## 1. 分片计数器实现

- [x] 1.1 修改 `pkg/counter/counter.go`：新增固定 16 分片的 `postCounter`；`Inc` 命中文章走 `RLock` + 随机分片 `Add(1)`，未命中再升级写锁二次检查创建；保留 `Add` 回加与只接受正数行为；验证：`go test -race ./pkg/counter -count=1` 通过。
- [x] 1.2 修改 `Pending` 与 `TakeBatch` 汇总/清空全部 16 片：`Pending` 在 `RLock` 下 `Load` 求和，`TakeBatch` 在写锁下对每片 `Swap(0)` 求和并在总量大于 0 时返回并删除 key；保持 `limit<=0` 返回空 map、取空后再取为空；验证：`go test -race ./pkg/counter -count=1` 通过。

## 2. 并发与批量落库测试

- [x] 2.1 在 `pkg/counter/counter_test.go` 增加 1 万个 goroutine 并发对同一篇文章各 `Inc` 一次的测试，断言 `Pending == 10000` 且 `TakeBatch` 取走 10000、之后 `Pending == 0`；验证：`go test -race ./pkg/counter -count=1` 通过。
- [x] 2.2 在 `pkg/counter/counter_test.go` 补并发 `Inc` 与 `TakeBatch` 无丢失用例（多轮取走累加后总和精确），覆盖分片清空与新 key 重建交错；验证：`go test -race ./pkg/counter -count=1` 通过。
- [x] 2.3 在 `service/post_views_test.go` 增加批量落库断言：用包装 `repository.PostRepository` 统计 `BatchIncrementViewCount` 调用次数，同一篇文章累计 1000 次浏览量后调用一次 `FlushViews`，断言写库调用 1 次、数据库 `view_count` 增加 1000，再 flush 为 0 次且不重复累加；验证：`go test -race ./service -run 'View|PublicGet' -count=1` 通过（需要 `TEST_DATABASE_URL` 指向独立测试库）。

## 3. 文档与验收

- [x] 3.1 更新 `docs/testing.md` 的浏览量测试说明，补充 1 万并发、分片汇总与批量写库断言测试名；更新 `docs/roadmap.md` 第 1 项状态为已规划，说明采用固定 16 分片、保留 ticker/停机 flush；验证：文档中的测试名与代码一致，`docs/roadmap.md` 不再把第 1 项列为未规划。
- [x] 3.2 运行回归门禁：`go test -race ./pkg/counter ./service -count=1`、`make check-matrix ALL=1`、`make check-tests`、`git diff --check`；验证：全部通过，`git diff --name-only` 仅包含本变更文件，不改迁移、路由、配置默认值或外部依赖。

## 4. 集成验收与对抗性反查

### 跨层副作用表与三问结论

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| 公开详情成功返回 | 当前文章一个分片 +1 | 进程内存 `Counter` | `RLock` 查表/加数；首次建 key 用写锁 | 不写数据库，响应仍带 pending | 未落库增量丢失，重启后最多回退一个 flush 周期 |
| 后台 ticker / 停机 flush | 取走 16 片汇总值并清空 | 进程内存 → `posts.view_count` | 写锁内 `TakeBatch`；ticker 停后 `FlushAllViews` | 写库失败整批 `Add` 回内存，下轮重试 | 已成功 UPDATE 的保留，未落库的按周期/停机策略处理 |
| 服务启动 | 创建空 `Counter` map | 进程内存 | 装配 `PostService.WithCounter` 后启动 ticker | 无副作用 | 进程退出内存回收 |

**三问结论**：

1. 谁先于谁：请求处理先完成 `Inc` 并返回；后台 ticker 与停机 `FlushAllViews` 在读写锁约束下取走计数；进程关闭先停 ticker 再 flush 剩余。
2. 一个成功一个失败：`Inc` 只改内存不影响数据库；写库失败通过 `Add` 回加整批，不会丢也不会重复；软删文章被 UPDATE 条件跳过且不回加。
3. 中途被 kill：内存计数最多丢失当前 flush 周期的未落库部分（符合既有 SIGKILL 语义）；已成功落库的数据不回退。

**不变量**：每篇文章 pending 等于 16 片之和；`TakeBatch` 返回并清空后 `Pending` 为 0；并发 `Inc` 与 `TakeBatch` 的总守恒；批量写库次数与请求次数解耦。

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 1.1、2.3：`TestCounterIncAndPending`、`TestFlushViewsWritesPendingToDB`、`TestPostServiceFlushViewsBatchesManyRequests` 验证加减与批量落库正确 |
| 反例 | 覆盖 | 任务 1.2：`TestCounterTakeBatchNonPositiveLimit`、`TestCounterTakeBatch` 验证非法 limit 返回空且不扣减、取走后 Pending 为 0 |
| 并发 | 覆盖 | 任务 2.1、2.2：`TestCounterConcurrent10000`、`TestCounterConcurrentTakeBatchNoLoss` 与既有 `TestPublicGetConcurrent100CountsExactly` 在 `-race` 下验证不丢失、无 data race |
| 异常故障 | 覆盖 | 任务 2.3 及既有 `TestFlushViewsFailureRequeuesBatch`、`TestFlushViewsContextCanceledRequeues`：写库失败/取消后整批回加，下次成功不丢不重 |
| 生命周期 | 覆盖 | 既有 `TestFlushAllViewsDrainsEverything` 与停机 flush 测试：ticker 停止后剩余计数落库，重启不丢 |
| 数据量 | 覆盖 | 任务 2.1、2.3：1 万 goroutine 并发同一文章精确；1000 次浏览一次 flush 只写库 1 次，写库次数远小于请求数 |
| 安全 | 覆盖 | 任务 1.1、1.2：`Add` 忽略非正数、计数永不为负；不引入外部输入、日志或敏感数据路径 |

## Workflow follow-up

- 实现并通过门禁后，按 OpenSpec 流程归档本 change 并同步 `openspec/specs/posts/spec.md`。
