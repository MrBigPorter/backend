# 迭代 7 最终压测报告与并发测试归档（2026-12-15）

本报告记录迭代 7 收尾验收「最终压测与并发测试归档」的真实运行结果，与 [2026-12-15-iteration7-baseline.md](2026-12-15-iteration7-baseline.md) 使用同一套夹具与口径，用于同口径前后对比。所有数字均来自本次实际命令输出；原始日志与 pprof 文件保存在被 `.gitignore` 忽略的 `tmp/bench/`，按需压测与报告不进入 CI。

## 一、环境

| 项目 | 实际值 |
|---|---|
| 代码提交 | `77a626a27bc3a5242ae3ffc82c43f5ed39ae5ff7`（迭代 7 第 0–6 项及日志链路已完成） |
| 主机 | Apple M3，8 核，内存 16 GiB（`sysctl hw.memsize` = 17179869184） |
| 操作系统 | darwin/arm64（Darwin 25.6.0） |
| Go | `go1.27.4 darwin/arm64` |
| PostgreSQL 服务端 | PostgreSQL 18.7（aarch64-unknown-linux-musl，Alpine 15.2.0 编译） |
| PostgreSQL 客户端 | psql 18.4 |
| 测试库 | 独立 `blog_test`，仅监听 `127.0.0.1:55442`；临时隔离实例，未连接或修改共享容器/开发库，运行结束后已停止并删除 |

说明：与基线相同，本机没有可直接启动的 PostgreSQL 服务端二进制（仅有 libpq 客户端工具），因此使用仅服务本任务的临时隔离 PostgreSQL 18.7 容器提供 `blog_test`，未操作任何共享容器、共享网络或共享卷，结束后只删除该临时实例。

## 二、口径与夹具

- 基准入口：`service/post_bench_test.go` 的 `BenchmarkGetPost`、`service/comment_bench_test.go` 的 `BenchmarkCreateComment`，各自包含 `serial` 与 `parallel` 子基准；参数与采集逻辑与基线完全相同。
- 夹具：固定 1 个用户 + 1 篇已发布文章；`BenchmarkGetPost` 读取该文章，`BenchmarkCreateComment` 每次迭代创建正文固定的合法评论并校验评论 ID/文章 ID，结束后校验评论行数等于 `b.N`。测试通过 `t.Cleanup` 清空夹具并关闭连接。
- 服务配置：默认 `Noop` 缓存，不接计数器、布隆过滤器或异步日志（与基线一致）。
- 数据库连接池：`SetMaxOpenConns(25)`、`SetMaxIdleConns(10)`，固定配置。
- 运行参数：`make bench` 默认 `COUNT=3`、`BENCHTIME=1s`，输出使用 `-benchmem`；`GOMAXPROCS=8`（基准名后缀 `-8`）。
- 指标定义：`ns/op`、`p50-ms`、`p99-ms`（每次迭代计时后按最近秩 `ceil(p*n)-1` 取分位数）、`qps = b.N / b.Elapsed().Seconds()`、`B/op`、`allocs/op`、`pool-*`（`sql.DB.Stats()`）与基线一致；单次计时插桩开销仍计入结果，绝对值不直接当作生产延迟。
- pprof：四次 `make bench-profile` 默认 `TARGET=BenchmarkGetPost`、`BENCHTIME=1s`；Go 1.27 下 `-blockprofile`/`-mutexprofile` 默认采样率/比例设为 1。

## 三、原始命令与产物

实际命令（测试库 DSN 密码已脱敏；本机实际运行端口为 55442）：

```bash
export TEST_DATABASE_URL='postgres://blog:***@127.0.0.1:55442/blog_test?sslmode=disable'
make bench
PROFILE=cpu make bench-profile
PROFILE=heap make bench-profile
PROFILE=block make bench-profile
PROFILE=mutex make bench-profile
go test -race -p 1 ./... -count=1
```

原始输出：

- 最终三轮：`tmp/bench/baseline-20261215-225031.log`
- pprof 控制台与 top 摘要：`tmp/bench/profile-final-{cpu,heap,block,mutex}-console.log`
- pprof 脚本日志：`tmp/bench/profiles/{cpu,heap,block,mutex}-BenchmarkGetPost.log`
- profile 文件：`tmp/bench/profiles/{cpu,mem,block,mutex}.pprof`（均非空，测试二进制为 `tmp/bench/profiles/service.test`）
- 全量 `-race` 日志：`tmp/bench/final-race-p1-20261215.log`

## 四、最终结果

### 4.1 三轮原始结果

| 基准 | 轮次 | b.N | ns/op | p50-ms | p99-ms | qps | B/op | allocs/op | pool-open / idle / inuse / wait-count / wait-ms |
|---|---|---:|---:|---:|---:|---:|---:|---:|---|
| GetPost/serial | 1 | 3986 | 260494 | 0.2408 | 0.6975 | 3839 | 18748 | 248 | 2 / 2 / 0 / 0 / 0 |
| GetPost/serial | 2 | 4486 | 266033 | 0.2537 | 0.4983 | 3759 | 18731 | 248 | 2 / 2 / 0 / 0 / 0 |
| GetPost/serial | 3 | 4492 | 249584 | 0.2423 | 0.4430 | 4007 | 18733 | 248 | 2 / 2 / 0 / 0 / 0 |
| GetPost/parallel | 1 | 35058 | 30951 | 0.2415 | 0.4282 | 32309 | 2619 | 34 | 2 / 2 / 0 / 0 / 0 |
| GetPost/parallel | 2 | 37659 | 31365 | 0.2424 | 0.4644 | 31882 | 2620 | 34 | 2 / 2 / 0 / 0 / 0 |
| GetPost/parallel | 3 | 36536 | 31981 | 0.2450 | 0.5120 | 31269 | 2619 | 34 | 2 / 2 / 0 / 0 / 0 |
| CreateComment/serial | 1 | 680 | 1586760 | 1.511 | 3.059 | 630.2 | 49871 | 614 | 1 / 1 / 0 / 0 / 0 |
| CreateComment/serial | 2 | 763 | 1543410 | 1.497 | 2.465 | 647.9 | 49868 | 614 | 1 / 1 / 0 / 0 / 0 |
| CreateComment/serial | 3 | 787 | 1543715 | 1.504 | 2.162 | 647.8 | 49839 | 614 | 1 / 1 / 0 / 0 / 0 |
| CreateComment/parallel | 1 | 2312 | 572450 | 4.075 | 12.43 | 1747 | 50519 | 619 | 8 / 8 / 0 / 0 / 0 |
| CreateComment/parallel | 2 | 2386 | 502398 | 3.922 | 5.663 | 1990 | 50436 | 618 | 8 / 8 / 0 / 0 / 0 |
| CreateComment/parallel | 3 | 2390 | 507731 | 3.946 | 5.817 | 1970 | 50439 | 618 | 8 / 8 / 0 / 0 / 0 |

所有轮次连接池固定配置为 `max_open=25`、`max_idle=10`；`pool-max` 均为 25、`pool-max-idle` 均为 10、`pool-wait-count`/`pool-wait-ms` 均为 0。与基线相比，GetPost 串行基准连接池最终为 `open=2 idle=2 inuse=0`（详情并发路径同时持有两个查询连接），CreateComment 并行基准仍为 `open=8 idle=8 inuse=0`。

### 4.2 三轮中位数

| 基准 | ns/op | p50-ms | p99-ms | qps | B/op | allocs/op | pool-open / idle |
|---|---:|---:|---:|---:|---:|---:|---|
| GetPost/serial | 260494 | 0.2423 | 0.4983 | 3839 | 18733 | 248 | 2 / 2 |
| GetPost/parallel | 31365 | 0.2424 | 0.4644 | 31882 | 2619 | 34 | 2 / 2 |
| CreateComment/serial | 1543715 | 1.504 | 2.465 | 647.8 | 49868 | 614 | 1 / 1 |
| CreateComment/parallel | 507731 | 3.946 | 5.817 | 1970 | 50439 | 618 | 8 / 8 |

### 4.3 与基线对比（三轮中位数）

| 基准 | 基线 ns/op | 最终 ns/op | 变化 | p50-ms（基线 → 最终） | p99-ms（基线 → 最终） | qps（基线 → 最终） | B/op 变化 | allocs/op 变化 |
|---|---:|---:|---:|---|---|---|---:|---:|
| GetPost/serial | 645476 | 260494 | -59.6%（约 2.48 倍） | 0.6432 → 0.2423 | 0.8101 → 0.4983 | 1549 → 3839（+147.8%） | 24829 → 18733（-24.6%） | 297 → 248（-16.5%） |
| GetPost/parallel | 85269 | 31365 | -63.2%（约 2.72 倍） | 0.6445 → 0.2424 | 0.9838 → 0.4644 | 11728 → 31882（+171.8%） | 3381 → 2619（-22.5%） | 40 → 34（-15.0%） |
| CreateComment/serial | 1566156 | 1543715 | -1.4% | 1.505 → 1.504 | 2.008 → 2.465 | 638.5 → 647.8（+1.5%） | 49741 → 49868（+0.3%） | 610 → 614（+0.7%） |
| CreateComment/parallel | 517304 | 507731 | -1.9% | 3.912 → 3.946 | 6.164 → 5.817 | 1933 → 1970（+1.9%） | 50314 → 50439（+0.2%） | 615 → 618（+0.5%） |

观察（仅基于本机口径，不作生产容量结论）：

- GetPost 串行/并行中位数约为基线的 2.5–2.7 倍速度，p50/p99 与分配均明显下降；最终详情未命中路径在 `singleflight` 闭包内并发执行 `FindPublishedWithAuthor`（posts JOIN users 一条 SQL）与 `FindPostTags`，连接池同时使用 2 个连接且无等待。
- CreateComment 中位数与基线基本持平（约 ±2% 内），创建评论不是迭代 7 的优化目标；串行 p99 在 2.008 → 2.465 ms 间抖动，单次写操作仍分配约 50 KB、614–618 次。
- 所有基准轮次 `WaitCount=0`、`WaitDuration=0`，25/10 连接池配置在本次 8 核压测口径下未出现排队。

## 五、并发正确性与生命周期归档

### 5.1 全量 `-race` 结果

验收命令（测试库 DSN 脱敏）：

```bash
TEST_DATABASE_URL='postgres://blog:***@127.0.0.1:55442/blog_test?sslmode=disable' \
  go test -race -p 1 ./... -count=1
```

结果：`PASS`，日志中 32 个包级 `ok`（含根包 `blog`），无 `FAIL`、无 `WARNING: DATA RACE`；耗时较重的包为 `blog/handlers` 188.556s、`blog/service` 86.692s、`blog/repository` 33.377s。

包级串行（`-p 1`）执行说明：首次按默认包级并发运行 `go test -race ./...` 时，`blog/service.TestCachePenetrationManyDistinctIDs` 因 1000 个不同 ID 各触发 2 条详情 SQL、和其他重包并行争抢 CPU 后触达详情聚合 300ms 超时，报 `context deadline exceeded`。该用例单独执行 `go test -race ./service -run '^TestCachePenetrationManyDistinctIDs$' -count=1 -v` 通过（0.34s），全量改为 `-p 1` 后所有包通过；日志无数据竞争报告。该既有基线用例在高负载下对 300ms 超时敏感，后续在默认并行包跑法中仍需留意。

### 5.2 迭代 7 并发/生命周期用例覆盖（均包含在本次全量 `-race` 中）

| 范围 | 代表性用例 |
|---|---|
| 基线基准并发 | `TestGetPostBaselineConcurrent`、`TestCreateCommentBaselineConcurrent` |
| 浏览量分片与 flush | `TestCounterConcurrentInc`、`TestCounterConcurrent10000`、`TestCounterConcurrentTakeBatchNoLoss`、`TestPublicGetConcurrent100CountsExactly`、`TestPostServiceFlushViewsBatchesManyRequests`、`TestFlushViewsFailureRequeuesBatch`、`TestFlushAllViewsDrainsEverything` |
| 详情并发聚合 | `TestRunParallelTasksFourDependencies`、`TestRunParallelTasksTimeoutCancelsAll`、`TestRunParallelTasksRequiredErrorCancelsOthers`、`TestRunParallelTasksOptionalFailureDegrades`、`TestRunParallelTasksParentCancelPropagates`、`TestGetDetailParallelQueries` |
| 缓存击穿与回填一致性 | `TestCacheBreakdown1000ConcurrentOneSource`、`TestCacheEpochConcurrentInvalidateAndFill`、`TestDetailBackfillSkippedAfterUpdate`、`TestNegativeCacheBackfillSkippedAfterPublish`、`TestCacheConcurrentReadsAndUpdate`、`TestCachePenetrationConcurrentSameID` |
| 限流器加固 | `TestRateLimiterBurstPlusManyConcurrent`、`TestRateLimiterConcurrentAllow`、`TestRateLimiterMaxEntriesConcurrent`、`TestRateLimiterCloseTwice`、`TestRateLimiterCloseWaitsNoLeak` |
| 异步事件队列 | `TestQueueConcurrentSubmit`、`TestQueueConcurrentDuplicateKey`、`TestQueueCloseDrains`、`TestQueueCloseTimeoutCancels`、`TestQueueCloseIdempotent`、`TestQueueNoGoroutineLeak` |
| 日志异步队列 | `TestQueueConcurrentEnqueue`、`TestQueueCloseTimeoutDrains`、`TestQueueCloseTimeoutReturnsFalseWhenWorkerStuck`、`TestAccessLogDroppedWhenQueueFull` |
| 点赞分片与幂等 | `TestLikeRepositoryAddIsIdempotent`、`TestLikeRepositoryAddConcurrentSameUser`、`TestLikeConcurrentSameUserCountsOnce`、`TestLikeConcurrentDistinctUsersNoLoss`、`TestLikeConcurrentWithFlushNoLoss`、`TestFlushLikesFailureRequeuesBatch`、`TestFlushAllLikesDrainsEverything`、`TestLikePostHandlerConcurrentSameUser` |
| 应用生命周期 | `TestDepsCloseNoGoroutineLeak`、`TestDepsCloseStopsBackgroundGoroutines`、`TestDepsCloseTwiceNoPanic`、`TestRunLikeFlushTicksAndStops` |

## 六、pprof top 摘要

以下摘要来自 `make bench-profile PROFILE=...` 输出的 `go tool pprof -top -nodecount=15`，完整内容见 `tmp/bench/profile-final-*-console.log`。

| profile | 样本概况 | 主要热点（按实际输出） |
|---|---|---|
| CPU (`cpu.pprof`) | Duration 4.11s，Total samples 1.05s（25.58%） | flat：`syscall.rawsyscalln` 0.37s/35.24%、`runtime.pthread_cond_wait` 0.22s/20.95%、`runtime.kevent` 0.19s/18.10%、`runtime.pthread_cond_signal` 0.09s/8.57%、`runtime.usleep` 0.07s/6.67%；cum：`FindPostTags` 0.28s/26.67%、`FindPublishedWithAuthor` 0.23s/21.90% |
| Heap (`mem.pprof`，alloc_space) | 总计 274.68MB，top 节点合计 172.06MB（62.64%） | flat：`gorm.(*Statement).AddClause` 36.03MB/13.12%（cum 40.53MB/14.75%）、`gorm.(*Statement).clone` 29.51MB/10.74%、`PostService.Get` 15MB/5.46%（cum 37.01MB/13.47%）、`pgx Rows.Next` 12.50MB/4.55%、`BuildQuerySQL` 10.50MB/3.82%（cum 48.51MB/17.66%）、`gorm.Scan` 8MB/2.91%（cum 41.51MB/15.11%） |
| Block (`block.pprof`) | delay 总计 27.35s | flat：`sync.(*WaitGroup).Wait` 15.39s/56.27%、`runtime.chanrecv1` 7.94s/29.02%、`runtime.selectgo` 4.02s/14.71%；cum：`PostService.Get` 13.87s/50.70%，`Get.func1` 3.46s/12.64%、`runParallelTasks` 3.46s/12.64%。包含测试并发调度/等待与连接打开等待，不能全部归因于业务锁 |
| Mutex (`mutex.pprof`) | delay 总计 4.79ms | flat：`runtime.unlock` 4.01ms/83.75%、`sync.(*Mutex).Unlock` 0.65ms/13.62%、`runtime._LostContendedRuntimeLock` 0.13ms/2.63%；cum：`PostService.Get` 0.48ms/10.04%、`FindPostTags` 0.18ms/3.70%、`FindPublishedWithAuthor` 0.05ms/1.02%。业务代码自身锁竞争很小 |

采样限制：CPU profile 默认 100Hz，1 秒基准加测试启动只得到 1.05s 样本；heap 使用默认 `runtime.MemProfileRate`（512KB）；block/mutex 由 `go test` flag 默认启用全量记录，会带来额外运行开销。与基线相比，GetPost 仍然主要耗时在数据库访问与 GORM SQL 构建/扫描，详情并发聚合新增的 context/errgroup 调度开销在 mutex profile 中很小。

## 七、迭代 7 验收结论与变更摘要

- 第 0 项：完成压测基线脚本与基线报告 [2026-12-15-iteration7-baseline.md](2026-12-15-iteration7-baseline.md)。
- 第 1 项：浏览量计数改为每篇文章 16 分片 `atomic.Int64`，ticker 批量落库、失败回加、停机 `FlushAllViews`。
- 第 2 项：公开详情缓存未命中时并发查询文章+作者与标签，整体 300ms 超时、错误取消其余任务。
- 第 3 项：缓存回填增加 `cacheEpoch` 版本保护与写后双删，`singleflight` 合并同 ID 回源，负缓存保留。
- 第 4 项：限流器记录数增加 `rate_limit_max_entries` 硬上限并淘汰最旧 key，`Close()` 等待清理任务退出。
- 第 5 项：新增有界异步事件队列 `pkg/eventqueue`，支持幂等、重试、退避、panic 恢复、超时关闭与指标，审核成功异步提交审计事件。
- 第 6 项：新增文章点赞与分片计数、幂等点赞接口与批量落库（流程 5s 默认、失败回加、停机排空）。
- 日志链路：Kafka 日志缓冲链路已实现、演练并归档（主规格 `log-buffering`）。

本次最终结果为 `PASS`：全量 `-race -p 1 ./...` 无失败、无数据竞争；压测与 pprof 在相同夹具下取得可对比数据；GetPost 明显改善，CreateComment 基本持平。

## 八、已知边界与未测项

- 单机、单进程、独立测试库结果，只适合同口径前后对比，**不代表生产容量或 SLA**。
- 测试库是临时隔离 PostgreSQL 18.7，磁盘/网络/CPU 与生产不同；跨机网络延迟、真实 Redis 缓存命中率与 Redis 网络延迟未覆盖。
- 基准使用 `Noop` 缓存，不包含缓存命中路径、Redis 故障降级、布隆过滤器、限流中间件与异步日志队列的 HTTP 端到端开销；这些按迭代 7 各条目测试与日志演练分别验证。
- 基准包含延迟记录插桩与每次调用计时本身，绝对值有开销；报告以三轮中位数呈现以降低抖动影响。
- `BenchmarkCreateComment` 每轮向测试库真实写入 `b.N` 行评论，测试清理已清空；未测试更高写入量下的磁盘与 WAL 压力。
- 默认包级并发执行 `go test -race ./...` 时，既有 `TestCachePenetrationManyDistinctIDs` 在重负载下可能触达 300ms 详情超时；验收使用 `-p 1`，后续可评估该用例是否改为避免依赖固定超时。
- 本报告、压测脚本与 profile 属于按需验收材料，未接入 `make verify`、`make test` 或 CI。
