# Tasks

## 1. 并发聚合工具与 repository 拆分

- [x] 1.1 新建 `service/detail_parallel.go`：实现 `detailQueryTimeout = 300ms`、`parallelTask`、`runParallelTasks`；必选任务失败返回首个错误并取消其余任务，可选任务失败返回 nil 并保留零值；验证：`go test -race ./service -run 'Parallel|Detail' -count=1`。
- [x] 1.2 在 `repository/post.go` 的 `PostRepository` 接口与实现中增加 `FindPublishedWithAuthor`（一条 JOIN 取文章+作者公开资料，不可公开返回 `ErrNotFound`）和 `FindPostTags`（无标签返回空切片）；验证：`go test -race ./repository -run 'FindPublishedWithAuthor|FindPostTags' -count=1` 通过（使用独立测试库）。
- [x] 1.3 新增 `repository/post_detail_test.go`：覆盖已发布文章返回作者、无标签返回空切片、草稿/已删/不存在返回 `ErrNotFound`、查询取消返回错误；验证：`go test -race ./repository -run 'FindPublishedWithAuthor|FindPostTags' -count=1` 通过。

## 2. 公开详情接入并发查询

- [x] 2.1 修改 `service/post.go`：缓存未命中的 `singleflight` 闭包内用 `runParallelTasks` 并发执行 `FindPublishedWithAuthor` 和 `FindPostTags`，成功合并 `Tags` 后保持原有缓存回填逻辑；失败保持 `ErrNotFound → ErrPostNotFound` 及其他错误映射；验证：`go test -race ./service -run 'TestPublicGet|TestGet' -count=1` 通过。
- [x] 2.2 新增 `service/detail_parallel_test.go`：四任务各 100ms 总耗时 <250ms；单任务卡住 300ms 返回错误并取消其他任务；必选失败取消其余任务；可选失败降级；上游 context 取消传导；使用 fake repository 验证缓存未命中详情约 100ms 返回且 tags/author 正确；验证：`go test -race ./service -run 'Parallel|Detail' -count=1` 通过。
- [x] 2.3 运行既有详情、缓存、单飞、浏览量测试回归，确认缓存命中仍走 `FindPublishedMeta`、负缓存/回填/12 字段契约不变；验证：`go test -race ./service ./repository -count=1` 通过（需要 `TEST_DATABASE_URL` 指向独立测试库）。

## 3. 文档与验收

- [x] 3.1 更新 `docs/testing.md` 迭代 7 场景表第 2 项与测试说明，补并发聚合测试名与运行命令；更新 `docs/roadmap.md` 第 2 项状态为已规划并记录方案；验证：文档测试名与代码一致。
- [x] 3.2 运行门禁：`go test -race ./service ./repository -count=1`、`make check-matrix ALL=1`、`make check-tests`、`git diff --check`；验证：全部通过，`git diff --name-only` 仅包含本变更文件，不改迁移、路由、配置默认值或响应字段。

## 4. 集成验收与对抗性反查

### 跨层副作用表与三问结论

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| 公开详情缓存命中 | 浏览量 +1 | 进程内存 counter | 读快照 → 查 meta → 计数 | 保持原有降级/错误处理 | 未落库计数按 flush 周期处理 |
| 公开详情缓存未命中 | 查文章+作者、标签；回填缓存 | 数据库读 → Redis 缓存写 | 两查询并发，全部成功后再回填；负缓存只写不存在 | 必选失败取消另一查询，不写正常缓存；可选失败降级 | 未回填缓存下次重新查库 |
| `runParallelTasks` | 无持久化写入 | 进程内 goroutine | 必选失败或超时/取消传播到全部子任务 | 返回首个错误；可选错误忽略 | 进程退出 goroutine 随 context 结束 |

**三问结论**：

1. 谁先于谁：两个查询都成功后才合并标签并回填缓存；任一步失败不写正常缓存；`singleflight` 等待者共享同一次结果。
2. 一个成功一个失败：必选失败取消另一个并返回错误；可选失败保留零值返回成功；不存在文章按原逻辑写负缓存并返回 404。
3. 中途被 kill：内存中的聚合 goroutine 无持久化副作用，仅在读库和缓存写；进程退出自然回收。

**不变量**：并发结果与串行结果字段一致；超时/取消信号到达全部子任务；缓存命中不触发聚合；响应仍只含契约规定的 12 个字段。

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 2.2：`TestRunParallelTasksFourDependencies`、`TestGetDetailParallelQueries` 验证并发结果正确且 tags/author 完整 |
| 反例 | 覆盖 | 任务 1.3、2.2：草稿/已删/不存在返回 `ErrNotFound`；必选查询失败返回错误且取消其他查询 |
| 并发 | 覆盖 | 任务 2.2：`-race` 下并发任务读写各自结果，无 data race；既有并发详情测试通过 |
| 异常故障 | 覆盖 | 任务 2.2：单任务阻塞 300ms 超时返回；可选依赖失败降级；必选失败取消其他任务 |
| 生命周期 | 覆盖 | 任务 2.2：上游 context 取消传导，子任务检查 `ctx.Err()` 并退出，goleak 无残留 |
| 数据量 | 覆盖 | 任务 2.2：四依赖 100ms 并发总耗时接近 100ms；既有大数据量/分页测试回归 |
| 安全 | 覆盖 | 任务 1.3、2.1：错误不泄露 SQL/DSN，响应字段仍只含 12 个契约字段；不引入外部输入或敏感日志 |

## Workflow follow-up

- 实现并通过门禁后，按 OpenSpec 流程归档本 change 并同步 `openspec/specs/posts/spec.md`。
