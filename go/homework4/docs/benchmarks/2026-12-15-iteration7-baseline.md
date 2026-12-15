# 迭代 7 压测与观测基线（2026-12-15）

本报告记录迭代 7 第 0 项「压测与观测基线」的真实运行结果，作为后续变更热帖计数、详情聚合、缓存击穿等优化的对照基线。所有数字均来自本次实际命令输出，原始日志保存在被 `.gitignore` 忽略的 `tmp/bench/`。最终同口径复测见 [2026-12-15-iteration7-final.md](2026-12-15-iteration7-final.md)。

## 一、环境

| 项目 | 实际值 |
|---|---|
| 代码提交 | `e53ee1ceb341293f813f4c5d8151f14d255cc489`（基线代码未改产品业务逻辑） |
| 主机 | Apple M3，8 核，内存 16 GiB（`sysctl hw.memsize` = 17179869184） |
| 操作系统 | darwin/arm64（Darwin 25.6.0） |
| Go | `go1.27.4 darwin/arm64` |
| PostgreSQL 服务端 | PostgreSQL 18.7（aarch64-unknown-linux-musl，Alpine 15.2.0 编译） |
| PostgreSQL 客户端 | psql 18.4 |
| 测试库 | 独立 `blog_test`，仅监听 `127.0.0.1:55433`；临时隔离实例，未连接或修改共享容器/开发库，运行结束后已停止并删除 |

说明：任务 4.1 的验证文字要求不启动或停止共享 Docker 服务；本机没有可直接启动的 PostgreSQL 服务端二进制（仅有 libpq 客户端工具），因此本次基线使用仅服务本任务的临时隔离 PostgreSQL 18.7 容器提供 `blog_test`，未操作任何共享容器、共享网络或共享卷，结束后只删除该临时实例。该实例版本高于日常 Compose 的 PostgreSQL 17 规划版本，报告中按实际版本记录。

## 二、口径与夹具

- 基准入口：`service/post_bench_test.go` 的 `BenchmarkGetPost`、`service/comment_bench_test.go` 的 `BenchmarkCreateComment`，各自包含 `serial` 与 `parallel` 子基准。
- 夹具：固定 1 个用户 + 1 篇已发布文章；`BenchmarkGetPost` 读取该文章，`BenchmarkCreateComment` 每次迭代创建正文固定的合法评论并校验评论 ID/文章 ID，结束后校验评论行数等于 `b.N`。测试通过 `t.Cleanup` 清空夹具并关闭连接，运行后核查 `users=0 posts=0 comments=0`。
- 服务配置：默认 `Noop` 缓存，不接计数器、布隆过滤器或异步日志。
- 数据库连接池：`SetMaxOpenConns(25)`、`SetMaxIdleConns(10)`，固定配置。
- 运行参数：`make bench` 默认 `COUNT=3`、`BENCHTIME=1s`，输出使用 `-benchmem`；`GOMAXPROCS=8`（基准名后缀 `-8`）。
- 指标定义：
  - `ns/op`：Go `testing.B` 标准结果。
  - `p50-ms`、`p99-ms`：每次迭代记录单次调用耗时；串行按 `b.N` 预分配数组顺序写入，并行用原子游标写入同一数组；结束后排序并按最近秩 `ceil(p*n)-1` 取分位数。
  - `qps`：`b.N / b.Elapsed().Seconds()`。
  - `B/op`、`allocs/op`：`b.ReportAllocs()`。
  - `pool-*`：`b.StopTimer()` 后读取 `sql.DB.Stats()` 并 `b.ReportMetric`；同时以日志记录配置的 `max_open=25 max_idle=10`。`pool-wait-ms` 来自 `WaitDuration`。
- 插桩开销：每次调用增加了 `time.Now`/`time.Since` 与一次延迟写入，并行路径还有原子递增；分位数与池统计在计时停止后汇总，但单次计时插桩本身仍计入结果，因此数字用于同一口径下的前后对比，不应直接当作生产延迟。

## 三、原始命令与产物

实际命令（测试库 DSN 密码已脱敏；本机实际运行端口为 55433）：

```bash
export TEST_DATABASE_URL='postgres://blog:***@127.0.0.1:55433/blog_test?sslmode=disable'
make bench
PROFILE=cpu make bench-profile
PROFILE=heap make bench-profile
PROFILE=block make bench-profile
PROFILE=mutex make bench-profile
```

原始输出：

- 基线三轮：`tmp/bench/baseline-20261215-160005.log`
- pprof 输出日志：`tmp/bench/profiles/{cpu,heap,block,mutex}-BenchmarkGetPost.log`
- profile 文件：`tmp/bench/profiles/{cpu,mem,block,mutex}.pprof`（均非空，测试二进制为 `tmp/bench/profiles/service.test`）

四次 `bench-profile` 均默认 `TARGET=BenchmarkGetPost`、`BENCHTIME=1s`。依据 `go help testflag` 与 Go 1.27 testing 源码：设置 `-blockprofile` 时默认 `runtime.SetBlockProfileRate(1)`，设置 `-mutexprofile` 时默认 `runtime.SetMutexProfileFraction(1)`，无需脚本额外传采样率参数。

## 四、基线结果

### 4.1 三轮原始结果

| 基准 | 轮次 | b.N | ns/op | p50-ms | p99-ms | qps | B/op | allocs/op | pool-open / idle / inuse / wait-count / wait-ms |
|---|---|---:|---:|---:|---:|---:|---:|---:|---|
| GetPost/serial | 1 | 1858 | 647433 | 0.6438 | 0.8032 | 1545 | 24829 | 297 | 1 / 1 / 0 / 0 / 0 |
| GetPost/serial | 2 | 1940 | 641711 | 0.6387 | 0.8101 | 1558 | 24824 | 297 | 1 / 1 / 0 / 0 / 0 |
| GetPost/serial | 3 | 1902 | 645476 | 0.6432 | 0.8377 | 1549 | 24831 | 297 | 1 / 1 / 0 / 0 / 0 |
| GetPost/parallel | 1 | 14530 | 102994 | 0.6523 | 4.347 | 9709 | 3381 | 40 | 1 / 1 / 0 / 0 / 0 |
| GetPost/parallel | 2 | 12276 | 81642 | 0.6433 | 0.9838 | 12249 | 3381 | 40 | 1 / 1 / 0 / 0 / 0 |
| GetPost/parallel | 3 | 14793 | 85269 | 0.6445 | 0.9817 | 11728 | 3383 | 40 | 1 / 1 / 0 / 0 / 0 |
| CreateComment/serial | 1 | 722 | 1566156 | 1.517 | 2.008 | 638.5 | 49741 | 610 | 1 / 1 / 0 / 0 / 0 |
| CreateComment/serial | 2 | 744 | 1534043 | 1.502 | 1.911 | 651.9 | 49730 | 610 | 1 / 1 / 0 / 0 / 0 |
| CreateComment/serial | 3 | 793 | 1643228 | 1.505 | 3.501 | 608.6 | 49745 | 611 | 1 / 1 / 0 / 0 / 0 |
| CreateComment/parallel | 1 | 2328 | 517304 | 4.041 | 5.601 | 1933 | 50334 | 615 | 8 / 8 / 0 / 0 / 0 |
| CreateComment/parallel | 2 | 2312 | 500876 | 3.869 | 6.164 | 1997 | 50314 | 615 | 8 / 8 / 0 / 0 / 0 |
| CreateComment/parallel | 3 | 2005 | 527431 | 3.912 | 6.897 | 1896 | 50309 | 615 | 8 / 8 / 0 / 0 / 0 |

所有轮次连接池固定配置为 `max_open=25`、`max_idle=10`；`pool-max` 输出均为 25、`pool-max-idle` 均为 10、`pool-wait-count`/`pool-wait-ms` 均为 0。串行基准连接池最终 `open=1 idle=1 inuse=0`，CreateComment 并行基准最终 `open=8 idle=8 inuse=0`（8 个并行 goroutine 各自建立连接后回到空闲池）。

### 4.2 三轮中位数

| 基准 | ns/op | p50-ms | p99-ms | qps | B/op | allocs/op | pool-open / idle |
|---|---:|---:|---:|---:|---:|---:|---|
| GetPost/serial | 645476 | 0.6432 | 0.8101 | 1549 | 24829 | 297 | 1 / 1 |
| GetPost/parallel | 85269 | 0.6445 | 0.9838 | 11728 | 3381 | 40 | 1 / 1 |
| CreateComment/serial | 1566156 | 1.505 | 2.008 | 638.5 | 49741 | 610 | 1 / 1 |
| CreateComment/parallel | 517304 | 3.912 | 6.164 | 1933 | 50314 | 615 | 8 / 8 |

观察（仅基于本机口径，不作生产容量结论）：

- GetPost 并行吞吐约为串行的 7.6 倍，单请求分配由 24829 B/297 次降到 3381 B/40 次；但首轮并行 p99 出现 4.347 ms 抖动，后两轮 p99 约 0.98 ms。
- CreateComment 并行吞吐约为串行的 3.0 倍，但并行单请求 p50/p99（中位数 3.912/6.164 ms）高于串行（1.505/2.008 ms），每次写操作分配约 49–50 KB、约 610–615 次，是后续优化重点。
- 本次所有轮次没有连接池等待（`WaitCount=0`），25/10 配置下 8 核并发尚未打满连接池。

## 五、并发正确性与生命周期检查

实际命令：

```bash
export TEST_DATABASE_URL='postgres://blog:***@127.0.0.1:55433/blog_test?sslmode=disable'
go test -race -run 'TestGetPostBaselineConcurrent|TestCreateCommentBaselineConcurrent' -count=1 -v ./service
go test -race -run TestDepsCloseNoGoroutineLeak -count=1 -v ./internal/app
```

结果：

- `TestGetPostBaselineConcurrent`：50 个 goroutine 经 barrier 同时调用 `Get`，全部成功且返回 ID 匹配，无 race；该命令整体 `PASS`（`blog/service 2.232s`）。
- `TestCreateCommentBaselineConcurrent`：50 个 goroutine 经 barrier 同时创建评论，全部成功且评论行数精确为 50，无 race。
- `TestDepsCloseNoGoroutineLeak`：开启限流清理、异步日志队列与数据库池构建后确认后台 goroutine 增加，调用 `drainLogs` 与 `close` 后 `goleak.VerifyNone(t)` 通过，无残留 goroutine；`TestDepsCloseStopsBackgroundGoroutines` 同时通过（`blog/internal/app 2.613s`）。

## 六、pprof top 摘要

以下摘要来自 `make bench-profile PROFILE=...` 输出的 `go tool pprof -top -nodecount=15`，完整内容见 `tmp/bench/profiles/*-BenchmarkGetPost.log`。

| profile | 样本概况 | 主要热点（按实际输出） |
|---|---|---|
| CPU (`cpu.pprof`) | Duration 3.60s，Total samples 470ms（13.04%） | flat：`runtime.kevent` 160ms/34.04%、`runtime.pthread_cond_signal` 110ms/23.40%、`syscall.rawsyscalln` 70ms/14.89%、`runtime.pthread_cond_wait` 60ms/12.77%；cum：`PostService.Get` 120ms/25.53%，其中 `FindPublishedByID` 110ms/23.40%，`gorm.(*DB).First` 110ms/23.40% |
| Heap (`mem.pprof`，alloc_space) | 总计 135.63MB，top 节点合计 97.60MB（71.96%） | flat：`gorm.(*Statement).clone` 21.51MB/15.86%、`gorm.(*Statement).AddClause` 18.01MB/13.28%、`gorm.Scan` 7MB/5.16%；cum：`PostService.Get` 130.54MB/96.24%，`gorm.(*DB).Session` 25.51MB/18.81%，`pgx/stdlib.(*Conn).QueryContext` 9.50MB/7.01% |
| Block (`block.pprof`) | delay 总计 26.63s | flat：`sync.(*WaitGroup).Wait` 16.01s/60.13%、`runtime.chanrecv1` 7.05s/26.46%、`runtime.selectgo` 3.57s/13.41%；cum：`PostService.Get` 13.99s/52.55%，其中 `singleflight.(*Group).Do` 13.99s/52.55%，`database/sql.(*DB).connectionOpener` 3.57s/13.40%。包含测试并发调度/等待与连接打开等待，不能全部归因于业务锁 |
| Mutex (`mutex.pprof`) | delay 总计 889.10us | flat：`runtime.unlock` 601.39us/67.64%、`sync.(*Mutex).Unlock` 282.66us/31.79%；cum：`PostService.Get` 289.62us/32.57%，`repository.(*postRepository).FindPublishedByID` 6.96us/0.78%。业务代码自身锁竞争很小 |

采样限制：CPU profile 采用默认 100Hz 采样，1 秒基准加测试启动只得到 470ms 样本；heap 使用默认 `runtime.MemProfileRate`（512KB）；block/mutex 由 `go test` flag 默认启用全量记录（rate/fraction=1），会带来额外运行开销。

## 七、已知边界与未测项

- 单机、单进程、独立测试库结果，只适合同口径前后对比，**不代表生产容量或 SLA**。
- 测试库是临时隔离 PostgreSQL 18.7，磁盘/网络/CPU 与生产不同；跨机网络延迟、连接池争用、真实缓存命中率均未覆盖。
- 基准使用 `Noop` 缓存，未包含 Redis 网络延迟与缓存击穿场景；这些在迭代 7 第 3 项单独验证。
- 基准包含延迟记录插桩与每次调用计时本身，绝对值有开销；报告以三轮中位数呈现以降低抖动影响。
- `BenchmarkCreateComment` 每轮向测试库真实写入 `b.N` 行评论（本轮记录的串行三轮共 722+744+793 次、并行三轮共 2328+2312+2005 次），测试清理已清空；未测试更高写入量下的磁盘与 WAL 压力。
- 尚未测试 HTTP 层端到端吞吐与 P99、限流中间件开销、日志队列背压等内容，按迭代 7 后续条目补充。
- 本基线脚本与报告属于按需验收材料，未接入 `make verify`、`make test` 或 CI。
