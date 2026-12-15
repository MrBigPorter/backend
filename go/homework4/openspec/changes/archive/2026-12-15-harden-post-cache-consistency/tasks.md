# Tasks

## 1. 缓存版本号与回填保护

- [x] 1.1 在 `service/post.go` 的 `PostService` 增加 `cacheMu sync.Mutex`、`cacheEpoch uint64` 和快照/校验辅助逻辑；验证：`go test -race ./service -run 'TestCache' -count=1` 编译通过。
- [x] 1.2 修改 `invalidatePostCache`：写操作成功后先递增 `cacheEpoch`，再删除 detail 与 miss key，删除失败保持原有告警；验证：`TestInvalidationDeletesBothKeys`、`TestCacheDelErrorDoesNotFailUpdate` 通过。
- [x] 1.3 修改 `Get` 缓存未命中路径：在 `singleflight` 闭包查库前记录 `cacheEpoch`，详情回填和负缓存回填写完后校验版本，变化则删除刚写入的 key；验证：`TestDetailBackfillSkippedAfterUpdate`、`TestNegativeCacheBackfillSkippedAfterPublish` 通过。

## 2. 并发与一致性测试

- [x] 2.1 在 `service/post_cache_invalidation_test.go` 用可控阻塞的 repository 包装器新增 `TestDetailBackfillSkippedAfterUpdate`（旧标题读回填遇更新后不残留）与 `TestNegativeCacheBackfillSkippedAfterPublish`（草稿负缓存回填遇发布后不残留）；验证：`go test -race ./service -run 'TestDetailBackfillSkippedAfterUpdate|TestNegativeCacheBackfillSkippedAfterPublish' -count=1` 通过。
- [x] 2.2 在 `service/post_cache_penetration_burst_test.go` 新增 `TestCacheBreakdown1000ConcurrentOneSource`：用 fake repository 计数与 fakeCache 信号确保 1000 个请求全部在回填前到达，断言 `FindPublishedWithAuthor` 与 `FindPostTags` 各调用 1 次、所有请求标题/作者/标签正确；同时修正过期注释；验证：`go test -race ./service -run TestCacheBreakdown1000ConcurrentOneSource -count=1` 通过。
- [x] 2.3 将 `TestCacheConcurrentReadsAndUpdate` 的 `time.Sleep` 改为屏障/信号控制更新时机，并新增 `TestCacheEpochConcurrentInvalidateAndFill` 在 `-race` 下并发回填与失效断言无 data race、无残留旧快照；验证：`go test -race ./service -run 'TestCacheConcurrentReadsAndUpdate|TestCacheEpochConcurrentInvalidateAndFill' -count=1` 通过。

## 3. 回归、文档与门禁

- [x] 3.1 运行既有缓存、单飞、浏览量、并发与降级测试，确认缓存命中仍走 `FindPublishedMeta`、负缓存/回填/12 字段契约/Redis 降级不变；验证：`go test -race ./service ./repository -count=1` 通过（需要 `TEST_DATABASE_URL` 指向独立测试库）。
- [x] 3.2 更新 `docs/testing.md` 迭代 7 第 3 项测试说明与命令，更新 `docs/roadmap.md` 第 3 项状态与方案；验证：文档测试名与代码一致。
- [x] 3.3 运行门禁：`go test -race ./service ./repository -count=1`、`make check-matrix ALL=1`、`make check-tests`、`git diff --check`；验证：全部通过，不改迁移、路由、配置默认值或响应字段。

## 4. 集成验收与对抗性反查

### 跨层副作用表与三问结论

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| 公开详情缓存未命中 | 详情快照或负缓存 | Redis | 查库前记录 epoch → 查库 → Set → 校验 epoch 决定补偿删除 | Redis 写/删失败只告警并返回 DB 数据 | 未回填则下次重新查库；最多短时缓存 |
| Update/Delete/Publish 成功 | 删除 detail/miss key | Redis | 先递增 cacheEpoch，再删除两个 key | 删除失败只告警，旧缓存由 TTL 过期 | 未删除时旧缓存最长 TTL 后恢复 |
| 单飞回填 | 无持久化写入 | 进程内 singleflight | 同 ID 并发只执行一个闭包 | 领头失败时等待者共享错误 | 随请求结束 |

**三问结论**：

1. 谁先于谁：查库读先记录 epoch，回填后校验；写操作先递增 epoch 再删 key，保证旧读至少触发一次补偿删除或被写删除。
2. 一个成功一个失败：缓存 Set/Del 失败不影响本次响应，继续 DB 降级并告警；版本变化只跳过/删除回填，不影响本次查询结果返回。
3. 中途被 kill：只影响进程内并发协作，不写数据库；Redis 中可能的旧快照由 TTL 过期恢复，无新增 goroutine 或持久状态。

**不变量**：缓存命中不写缓存；同一 ID 并发 miss 只回源一次；响应仍只含 12 个契约字段；缓存故障响应 200 且日志不含标题/正文。

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 2.2：`TestCacheBreakdown1000ConcurrentOneSource` 验证 1000 并发只回源一次且详情正确；任务 2.1 验证正常回填仍工作 |
| 反例 | 覆盖 | 任务 1.3、2.1：`TestDetailBackfillSkippedAfterUpdate`、`TestNegativeCacheBackfillSkippedAfterPublish` 验证版本变化不回填旧详情/负缓存 |
| 并发 | 覆盖 | 任务 2.2、2.3：`-race` 下 1000 并发 miss、`TestCacheEpochConcurrentInvalidateAndFill` 并发读写版本无竞争 |
| 异常故障 | 覆盖 | 任务 3.1：既有 `TestCacheDownDegradesToDatabase`、`TestCacheErrorNotFoundStillNotFound`、`TestCacheDelErrorDoesNotFailUpdate` 回归 |
| 生命周期 | 覆盖 | 任务 1.1、3.1：版本号是单个 `uint64`，不新增 goroutine 或 map；既有 goleak/并发测试回归通过 |
| 数据量 | 覆盖 | 任务 1.1、2.2：版本状态 O(1) 内存；1000 并发请求只触发一次文章/标签查询 |
| 安全 | 覆盖 | 任务 3.1：`TestCacheWarnHasNoContent` 回归，告警日志只含操作、文章 ID 与错误，不含标题/正文或 Redis 敏感信息 |

## Workflow follow-up

- 实现并通过门禁后，按 OpenSpec 流程归档本 change 并同步 `openspec/specs/posts/spec.md`。
