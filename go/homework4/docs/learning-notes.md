# 迭代 2–7 基础设施学习笔记

每个任务三行：**解决什么 / 怎么做 / 被问到怎么讲**。照着复习，不用重看代码。

## 5.1 浏览量计数器 `pkg/counter`

- **解决什么**：热点文章每次访问都 `UPDATE posts SET view_count = view_count + 1` 会抢同一行锁，并发一高就排队。先在内存里攒，再定时批量落库。
- **怎么做**：`map[uint]*atomic.Int64` 存每篇文章的待落库增量，`sync.RWMutex` 保护 map；`Inc` 查不到就新建；`Pending` 只读不扣；`TakeBatch` 用 `Swap(0)` 读出并清零、再删 key；`Add` 只接受正数，用于 flush 失败回加。
- **被问到怎么讲**：两级并发安全——map 结构用读写锁（读读并发、读写互斥），计数值用原子操作；flush 失败整批 `Add` 回去，所以不丢不重；进程被 `kill -9` 最多丢一个 flush 周期（≤5s），计数是近似值。

## 5.2 浏览量接入（`Get` + `FlushViews` + ticker）

> 全链路脑图与四张时序图（Get 计数、哪些接口不计数、定时批量落库、停机清空）见 [views-flow.md](views-flow.md)。

- **解决什么**：请求线程不能每读一次就写库（行锁 + 写放大），所以「请求只加内存，后台批量落库」；停机时再把剩余增量写完。
- **怎么做**：`PostService` 加可选字段 `views *counter.Counter`，`WithCounter` 在启动时注入；公开 `Get` 成功查库后 `Inc`，返回 `DB 值 + Pending`；`FlushViews` 用 `TakeBatch` 取走一批，调 `BatchIncrementViewCount`，失败整批 `Add` 回加；`FlushAllViews` 循环到取空；`internal/app` 的 `runViewFlush` 每 5s 调一次（2s 超时），停机时先停 ticker 再 `FlushAllViews`，最后关库。
- **被问到怎么讲**：为什么响应要加 `Pending`——刚 Inc 的还没落库，不加会看到计数「先退后跳」；为什么先 `TakeBatch` 再写——`Swap(0)` 原子取走，写库期间新来的浏览落在新计数上，不会被误清净；为什么失败要 `Add` 回去——值已从内存删除，不回加就丢；代价是最多丢一个 flush 周期（≤5s）。

数据流（两篇都接了 counter）：

```text
t=0s  Get p1 → counter{p1:1}，DB=0，响应 1
t=1s  Get p1 → counter{p1:2}，DB=0，响应 2
t=5s  ticker → TakeBatch → UPDATE view_count += 2 → DB=2，counter{}
t=6s  Get p1 → DB 2 + pending 1 → 响应 3
```

代码锚点：`service/post.go` 的 `WithCounter`/`Get`/`FlushViews`/`FlushAllViews`；`internal/app/app.go` 的 `runViewFlush`；行为由 `service/post_views_test.go` 固定。

## 5.8 请求超时与后台批处理配置

- **解决什么**：超时、flush 周期、批量大小、日志队列容量这些「运维参数」不能写死在代码里，要能按环境调整。
- **怎么做**：`Config` 加 5 个字段 + `SetDefault`（3s/5s/2s/500/1024）+ 启动校验（`RequestTimeout` 必须在 `(0, 10s)`，其余 `> 0`）；Viper 的 `AutomaticEnv` + 下划线替换让 `REQUEST_TIMEOUT` 覆盖 yaml。
- **被问到怎么讲**：为什么 `RequestTimeout` 必须小于 10s——进程优雅关闭最多等 10s，请求超时比它还长就等不到 504 写回；为什么小于 15s 是次要条件——10s 更严格，校验它即可。非法值在启动时失败，而不是运行中才出问题。

## 5.4 异步日志队列 `pkg/logqueue`

> 全链路时序图（请求 → 队列 → worker → stdout、5xx 同步、关闭顺序）见 [logging-flow.md](logging-flow.md)。

- **解决什么**：访问日志同步写会拖慢请求；改成「请求只入队、worker 后台写」，队列有界，满了丢弃并计数，保证请求延迟稳定。
- **怎么做**：`chan func()` 容量来自 `log_queue_size`；`Enqueue` 用 `select` 非阻塞投递，`default` 分支 `dropped+1`；单 worker `for f := range ch { f() }`；`Close` 先 `close(ch)` 再 `<-done`，等剩余任务全部执行完。
- **被问到怎么讲**：两个 channel 各管一件事——`ch` 传任务（请求 → worker），`done` 传退出信号（worker → Close）；为什么丢弃而不是阻塞/无限扩容——访问日志可放弃，宁可少日志也不能让请求变慢或内存爆掉，丢弃计数暴露给监控。

### 5.4 全流程图解

```
                        ┌──────────── 进程启动 ────────────┐
                        │ New(1024)                        │
                        │   ch   = make(chan func(), 1024) │
                        │   done = make(chan struct{})     │
                        │   go worker() ───────────┐       │
                        └──────────────────────────│───────┘
                                                   ▼
每个请求 goroutine                        ┌─────────────────────┐
┌──────────────────┐    Enqueue(f)        │  worker goroutine   │
│ AccessLog 中间件  │ ───────────────────► │  for f := range ch {│
└──────────────────┘   select 非阻塞       │      f()            │ ← 真正写日志
        │                                 │  }                  │
        │ 队列满（default）                 │  close(done)        │
        ▼                                 └──────────┬──────────┘
  dropped.Add(1)                                   │ 退出
  立即返回，不等待                                  │
                                                   │
┌──────────────────┐    close(ch)                  │
│ 关闭流程 Close()  │ ──────────────────────────────┘
│  <-done 等退出    │ ◄──────── done 关闭 ──────────┘
└──────────────────┘
```

按时间顺序：

1. **启动**：`New` 建好 `ch`、`done`，起一个 worker；worker 阻塞在 `range` 上等任务
2. **请求来**：`Enqueue` 的 `select` 命中 `case q.ch <- f`，函数进队列，请求立刻继续
3. **队列满**：`select` 走 `default`，`dropped + 1`，函数丢弃，请求照样立刻返回
4. **消费**：worker 从 `ch` 取到 `f`，执行 `f()` 写日志
5. **关闭**：`Close` 先 `close(ch)`，worker 把剩余任务执行完、`range` 结束、`close(done)`，`Close` 的 `<-done` 返回

两个 channel 的分工：`ch` 搬运任务，`done` 通知「worker 已经下班」。

## 5.7 GORM 请求级日志 `db/ctxLogger`

- **解决什么**：SQL 日志由 `gorm.Open` 时的全局 logger 打，拿不到请求的 `request_id`；线上慢查询没法归到具体请求。同时查询必须挂 `WithContext`，否则超时/断开也取消不了 SQL。
- **怎么做**：用 `ctxLogger` 包一层 `gormlogger.Interface`；`Trace` 里 `logger.FromContextIfPresent(ctx)` 有请求 logger 就 `NewSlogLogger(req.With("component","gorm"), cfg)` 重打，没有就回退 base；额外实现 `ParamsFilter` 转发给 base；所有仓储/鉴权查询显式 `db.WithContext(ctx)`。
- **被问到怎么讲**：GORM 的 logger 在 `gorm.Open` 时固定，context 是唯一「按请求变化」的通道；`ParamsFilter` 不在 `Interface` 里，GORM 用类型断言找它，漏实现就会把真实参数值拼进 SQL；`WithContext` 既传 logger 又是查询取消的入口。

## 5.5 异步访问日志

- **解决什么**：访问日志写 stdout 被采集器读，磁盘慢时同步写会拖住每个请求；日志是可观测性，不能反过来打垮可用性。
- **怎么做**：`AccessLog(base, q)` 在 `c.Next()` 后先把 gin.Context 上的字段拷成局部变量（Context 会池化复用，闭包晚执行不能再碰它），5xx/panic 同步写，其余 `q.Enqueue`；`q` 满了由 `Queue` 内部 `dropped+1`，`reportDroppedLogs` 每 5s 打累计值；关闭顺序是 HTTP Shutdown → `queue.Close()` 排空 → 关库。
- **被问到怎么讲**：异步的代价是丢日志，所以故障日志不同步就「看不见故障」；拷贝字段是防数据竞争的关键；`Close` 必须在停止收请求之后，否则 send on closed channel panic。

## 4.5b Redis 重发冷却 `cache.Store.SetNX`

- **解决什么**：重发验证邮件要限流「同一用户 60 秒只能发一封」。数据库「先查 `created_at` 再签发」两步之间有缝，两个并发请求会同时通过；Redis `SET NX EX 60` 把「判断 key 是否存在 + 写入 + 设过期」合成一条命令，只有一个请求能抢到。
- **怎么做**：`Store` 接口加 `SetNX(ctx, key, value, ttl) (bool, error)`；`Redis` 直接调 `client.SetNX(...).Result()`；`Noop` 返回 `true`（缓存关闭时不限流，正确性由数据库 `FindLatestTokenByUser` 兜底）；key 用 `cache.VerifyCooldownKey(userID)`，前缀 `blog:v1:auth:verify-cooldown:`。service 顺序：先查库冷却 → 再 `SetNX` 防并发；Redis 报错时放行，不让缓存故障挡住重发。
- **被问到怎么讲**：为什么原子——Redis 单线程执行命令，`SET NX` 的「看+写」不会被打断，并发请求排队，只会有一个 `true`；为什么不只用数据库——查库能挡住常规重复点击，但挡不住并发漏判，Redis 补的就是这个缝；为什么 Noop 返回 `true`——缓存是可选加速层，关了不能把所有人挡在门外。

数据流（同一个用户 7）：

```text
t=0s    点重发 → DB 无记录（或 >60s）→ SETNX verify-cooldown:7 NX EX 60 → true  → 发信
t=30s   再点   → DB 上次签发 <60s → 直接拒绝（走不到 Redis）
t=61s   再点   → key 已过期自动删除 → SETNX → true → 发信
```

代码锚点：`pkg/cache/cache.go`（接口、`Noop.SetNX`、`VerifyCooldownKey`）、`pkg/cache/redis.go`（`Redis.SetNX`）。

## 6b-1 应用指标 Prometheus（`add-metrics`）

- **解决什么**：线上需要知道 QPS、错误率、延迟、在途请求、连接池和日志丢弃情况；不能把监控逻辑塞进每个 handler，也不能把指标暴露在业务端口上（增加攻击面、混在一起不好隔离）。
- **怎么做**：
  - `internal/metrics/metrics.go`：独立 `prometheus.NewRegistry()`，注册 `http_requests_total{method,route,status}`（CounterVec）、`http_request_duration_seconds{method,route}`（HistogramVec）、`http_inflight_requests`（Gauge）、`access_log_dropped_total`（CounterFunc）和 `db_pool_*`（GaugeFunc/CounterFunc），外加 Go / 进程 collector。
  - `middleware/metrics.go`：挂在 `RequestID` 之后、`AccessLog` 之前；请求开始 `InflightInc` + `defer InflightDec`，`c.Next()` 后取 `c.FullPath()`（空则 `unmatched`）和最终状态码（panic 记 500），调 `ObserveRequest`。
  - `internal/app/build.go`：把现成的 `sqlDB.Stats()` 和 `logQueue.Dropped()` 包成回调传给 `metrics.New`；`router.WithMetrics(m)` 注入中间件。
  - `internal/app/metrics.go` + `app.go`：`METRICS_ENABLED=true` 时在主服务监听前另起 `http.Server` 监听 `127.0.0.1:9091`，只挂 `GET /metrics`；失败直接启动失败；退出时 `defer ms.Shutdown` 关闭；每 5 分钟 `runHeartbeat` 输出 `msg=heartbeat`。
- **被问到怎么讲**：为什么用独立 registry——全局默认 registry 在测试里重复注册会 panic 且互相污染；为什么 `route` 用模板而不是原始 URL——标签基数会随文章 ID 无限增长，且会把 token/邮箱等敏感值带进监控；为什么 `CounterFunc/GaugeFunc`——连接池和丢弃数在别处维护，抓取时才现读即可，无需额外 goroutine；为什么单独端口——主端口少一个入口、可只绑回环/内网，关掉不影响业务；为什么心跳——给 Loki 的「10 分钟没有 heartbeat」告警当探针，区分「进程挂了」和「进程活着但日志链路断了」。

数据流：

```text
请求 → RequestID → Metrics → AccessLog → Recovery → handler
                  │ Inc inflight            │
                  └─ c.Next() 后：FullPath/status/耗时 → ObserveRequest
抓取 GET /metrics → mux → promhttp → registry
                  ├─ 内存里的 CounterVec / HistogramVec / Gauge
                  ├─ 回调 dropped() / sqlDB.Stats() 现读
                  └─ Go / process collector
```

代码锚点：`internal/metrics/metrics.go`、`middleware/metrics.go`、`router/router.go` 的 `WithMetrics`、`internal/app/build.go`、`internal/app/metrics.go`、`internal/app/heartbeat.go`；文档见 [observability.md](observability.md)。

## 6d worker/消息链路可观测（`add-worker-observability`）

- **解决什么**：之前只有 API 有指标；outbox → Kafka → 转码/邮件 worker 出问题只能翻日志，看不到积压、消费 lag、重试/DLQ/重复、心跳和 worker 存活。目标是把三个 worker 纳入统一观测标准，新增 worker 也能照抄。
- **怎么做**：
  - **共享指标 server**：`internal/metrics/server.go` 抽离 `StartServer` / `StartServerIfEnabled` / `Shutdown`，API 和 worker 共用；只挂 `GET /metrics`（其他路径 404/405），监听失败启动失败，后台 goroutine 跑 `srv.Serve(ln)`，`Shutdown` 等 `done` 退出并处理超时。
  - **共享 worker 观测库** `internal/workerobs`：
    - `runtime.go`：`StartRuntime` 总装配——建 `Metrics` → 启 `/metrics` → 调 `NewSampler` 建积压采样器（失败则关 server）→ 起心跳和采样两个 goroutine；`Shutdown` 取消 `ctx` → `wg.Wait()` → 关 server，`sync.Once` 可重复调。
    - `metrics.go`：独立 registry + Go/process + `db_pool_*`；标准指标 `worker_processed_total{outcome}`（success/retry/dlq/duplicate/skipped/failed）、`worker_processing_duration_seconds`、`worker_inflight`、`worker_loop_errors_total{stage}`、`worker_stale_recovered_total{kind}`、`worker_heartbeat_timestamp_seconds`、`worker_backlog_sample_timestamp_seconds{scope}`、`worker_backlog_sample_errors_total{scope}`；所有枚举预置 0，非法值忽略。
    - `heartbeat.go`：启动立即写时间戳，之后每 15s 更新；每 5 分钟打 `msg=heartbeat` 日志（给 Loki 兜底探针）。
    - `sampler.go`：通用 `BacklogSampler`，默认 15s 采样、单次 2s 超时；启动立即查一次，之后同步循环不重叠；失败置全部 gauge 为 NaN、递增错误计数、日志最多每分钟一条、保留上次成功时间戳；父 ctx 取消不算故障。
    - `backlog.go`：三个 scope 的 SQL（outbox / notification_deliveries / video_transcodes）和 gauge 列表；只读状态/时间/attempts，不读 payload/正文/邮箱；全部用数据库 `now()`。
  - **三个 worker 接入**：`main.go` 调 `StartRuntime` 后把 `obsRuntime.Metrics` 传给 worker，业务成功/失败点调用 `RecordOutcome` / `ObserveProcessing` / `InflightInc/Dec` / `RecordLoopError` / `AddStaleRecovered`；`defer obsRuntime.Shutdown()` 管退出。
  - **部署与观测栈**：`kafka-exporter:v1.7.0` 采消费组 lag（无宿主端口，只在观测网络，broker 网络由 include 侧加入）、Alloy 改 `blog_logs=<service>` 通用标签、Prometheus 加 relay/transcode-worker/mail-worker/kafka-exporter 目标、13 条告警（API 3 + worker/Kafka 10）、`WorkerDown` 按 service 抑制心跳/积压告警但不抑制 Kafka 告警、Grafana 增加 `worker-pipeline.json`（18 面板）、runbook 与静态校验脚本扩展。
- **数据流**：

```text
worker 业务循环 ──处理成功/失败──► Metrics(内存 registry)
worker 采样 goroutine ──每15s查库──► Metrics(outbox_*/mail_*/transcode_* gauge)
worker 心跳 goroutine ──每15s──► Metrics(heartbeat 时间戳)
                                        │
Prometheus 每15s GET :9091/metrics ◄────┘ （只读内存 registry，不查库）
        │
        ├─ 存时间序列 → Grafana 看板
        └─ 算告警规则 → Alertmanager（抑制/通知）

kafka-exporter :9308/metrics ──► Prometheus（consumer group lag）
Alloy 读容器日志（blog_logs=<service>）──► Loki
```

- **被问到怎么讲（复习背诵清单）**：
  1. **Prometheus 是 pull**：抓各进程 `/metrics`；worker 进程各自监听容器内 `9091`（独立网络命名空间所以不冲突，无宿主端口映射），API 另有业务 `:8080` 和指标 `:9091`；同一机器裸跑多个进程要改不同 `METRICS_BIND`。
  2. **指标类型**：`CounterVec` 记累计结果/错误；`Gauge` 记当前在途/积压/心跳时间戳；`Histogram` 记耗时分布；`CounterFunc/GaugeFunc` 抓取时现读回调（连接池、丢弃数）。
  3. **标签基数与安全**：标签只用白名单低基数值（outcome/stage/kind/scope），绝不放 user_id、delivery_id、file_id、邮箱、token、密码；Prometheus 用 `job`/`service` 区分实例；指标文本与日志都脱敏。
  4. **为什么后台采样不在 scrape 时查库**：scrape 要快且稳定，慢 SQL 会拖垮抓取甚至告警；15s 周期 + 2s 超时 + 单循环不重叠；失败 NaN + 错误计数 + 保留旧时间戳，告警用 `WorkerBacklogSampleStale` 发现采样失效。
  5. **outcome 语义**：relay 发布成功/失败；transcode/mail 的 success/retry/dlq/duplicate/skipped/failed 覆盖正常、重试、死信、重复消息、无需处理、永久失败；stale 回收是另一类计数。
  6. **告警与抑制**：`WorkerDown`（`up==0`）是根因告警，按 service 抑制同类心跳/积压告警，Kafka 告警不抑制；Prometheus target 失联后派生 series 会 stale，所以 worker 挂了积压告警可能自动 resolve，以 `WorkerDown` 为准。
  7. **Kafka lag 已知限制**：新消费组/新分区还没提交 offset 时 exporter 返回 `lag=-1`，不计入 `_sum` 聚合，告警可能漏报；先消费提交一次或查 `kafka-consumer-groups`。
  8. **Go 并发与生命周期**：HTTP `Serve` 阻塞所以放 goroutine，`StartServer` 同步 `Listen` 让端口错误能立即返回；退出用 `ctx` + `WaitGroup`，defer 后进先出（先用 shutdown 停循环/关指标 server，再关 DB）；`serveErr` 的 mutex 是给公开 `ServeErr()` 的防御性保护（现有测试都只在 Shutdown 后读）；真正必须锁的是多 goroutine 共享读写（如 `inflightN`）；`go test -race` 可抓 data race。
  9. **排查与恢复套路**：看 `up`/心跳 → 看积压与最老年龄 → 看 Kafka lag → 看 `worker_loop_errors_total`/日志 → 查 DLQ 与重试 → 重启/退避恢复后验证计数回落、lag=0、告警 resolved。
- **代码锚点**：`internal/metrics/server.go`、`internal/metrics/register.go`、`internal/workerobs/{runtime,metrics,heartbeat,sampler,backlog}.go`、三个 `cmd/*/main.go` 与 `worker.go`、`deploy/observability/`、`scripts/check-observability-config.sh`；文档见 [observability.md](observability.md)、[observability-flow.md](observability-flow.md)、[runbook.md](runbook.md)、演练记录 [drills/2026-12-15-worker-observability.md](drills/2026-12-15-worker-observability.md)。

## 7 日志缓冲演练（`add-log-pipeline`）

- **解决什么**：应用仍只写 stdout，但日志不直接进 Loki，而是在中间加 Kafka 缓冲，验证高并发、下游故障和进程被杀时日志不丢、同请求日志可保序、可回放。
- **怎么做**：独立 Compose 项目 `blog-log-pipeline`（不碰共享栈）：
  1. `log-generator` 只打印 JSON/控制样本到 stdout，写 manifest 记录期望 `batch_id`/`request_id`/`seq`；
  2. `vector-shipper` 用 `docker_logs` 按 `log_pipeline=drill` 采集，`dedupe` 去容器退出重复末行，合法 `request_id` 做 Kafka key，非 JSON 包装 `parse_error` 不丢，Kafka sink 带确认与磁盘 buffer；
  3. Kafka 单节点 KRaft，topic `app-logs` 3 分区、RF=1、`min.insync.replicas=1`、`retention.ms=1h`、`retention.bytes=1GB`、`segment.bytes=128MB`；
  4. `vector-consumer` 固定消费组读 Kafka 写 Loki，端到端 ack 保证 **Loki 确认后才提交 offset**；Loki 只加低基数标签 `job`/`service`，关闭 `discover_service_name` 与 `shard_streams`；Grafana 只配一个 Loki 数据源；
  5. `scripts/log-pipeline/run_drill.sh` 串 D0–D5，校验脚本按 manifest 对比 Kafka/Loki 的缺失、重复、分区与 `seq` 顺序；结束显式 `down -v --remove-orphans` 并核对共享基线。
- **被问到怎么讲**：
  1. **为什么加 Kafka**：削峰缓冲、下游故障时先排队、支持回放；小规模直接 Alloy/Vector 写 Loki 也可以。代价是组件多、得处理重复与分区顺序。
  2. **为什么 `request_id` 做 key**：同 key 同分区，单请求内有序；跨请求/跨分区不保证全局顺序；缺失/非法 key 不设 key 但不丢日志。
  3. **offset 什么时候提交**：Loki 写入成功之后。Kafka source + Loki sink 开启端到端 acknowledgements，避免“先提交 offset 再写 Loki 失败”造成丢失。
  4. **至少一次**：保证尽量不丢，但崩溃重放可能重复。D2 强杀实测重复 0 条，不代表永远不重复；查询端要能容忍重复或做幂等。
  5. **`acks=0/1/all`**：0 不等、1 等 leader、all 等 ISR。本演练单 broker/RF=1，`all` 与 `1` 持久性近似，不能宣称多副本高可用；实测三者吞吐同一量级（中位数约 6.2k–6.3k records/s），broker 非优雅停机三组均 20000/20000。
  6. **`docker_logs` 的坑**：没有 checkpoint，shipper 停机窗口新日志不补采；不处理时间戳回退；容器退出会重复上报最后一行（原始 Docker 无重复），用 `dedupe` 按原始四字段在 60s/1 万事件窗口去重。
  7. **怎么验不丢**：manifest 给期望值；导出 Kafka key/partition/value 验证同请求单分区和 `seq` 顺序；Loki 分页拉全量对比缺失/重复，覆盖正常、积压、停 Loki、强杀、broker 停机和短 TTL 过期。
  8. **Loki 标签为什么不能放 `request_id`**：高基数会生成大量 stream/index；放 JSON 正文用 `{job="blog"} | json | request_id="trace-123"` 查，labels 只能有低基数 `job`/`service`。

数据流：

```text
应用/生成器 stdout ──► Docker 日志 ──► Vector shipper ──key=request_id──► Kafka app-logs
                                                                              │
Grafana ◄── Loki ◄── Vector consumer（Loki 2xx 后才提交 offset）◄────────────┘
```

代码与文档锚点：`deploy/log-pipeline/`（compose、Vector 四份 acks 配置、Loki、Grafana、生成器）、`scripts/log-pipeline/`、`scripts/check-log-pipeline-config.sh`、`scripts/test-log-pipeline-config.sh`、`Makefile` 的 `log-pipeline-*` 入口；说明见 [deploy/log-pipeline/README.md](../deploy/log-pipeline/README.md)，真实演练与排障见 [drills/2026-12-15-log-pipeline.md](drills/2026-12-15-log-pipeline.md)，踩坑记录见 [bugs.md](bugs.md)。

## 8 进程内有界异步事件队列（`add-async-event-queue`）

- **解决什么**：审核评论成功后要写审计日志，但这不是主流程；不能让日志、通知等非关键副作用拖慢或拖垮审核请求。用进程内有界队列做背压、幂等、重试和优雅退出。它**不替代** outbox/Kafka 的可靠投递，进程强杀或关停超时放弃的审计事件允许丢失，这是明确边界。
- **怎么做**：
  - **有界队列 + worker pool** `pkg/eventqueue`：`chan queuedEvent` 缓冲默认 `event_queue_size=256`，固定 `event_queue_workers=4`；提交用非阻塞 `select { case ch <- ev: ...; default: return ErrFull }`，满了立即拒绝并记录 `rejected_total{reason="full"}`，绝不阻塞调用方。
  - **幂等去重**：提交时在锁内查 `dedup map[string]time.Time`，同一 key 在 10 分钟 TTL 内重复提交返回 `ErrDuplicate` 并增加 `duplicates_total`；去重表最多 10000 条，满时清理过期项，仍满则淘汰最早过期项，避免内存无限增长。
  - **重试与故障隔离**：handler 返回错误时指数退避 100ms → 200ms → 400ms（上限 1s），最多 3 次；第 3 次仍失败计入 `failed_total` 并打错误日志。`callHandler` 用 `recover()` 把 panic 转成 error，worker 不会被打死。
  - **优雅关闭**：`Close(ctx)` 用 `sync.Once` 停止接收并关闭 channel（重复/并发调用安全）；worker 处理完已接受事件后 `wg.Wait()` 返回 nil。ctx 超时则取消 handler 的 ctx、等待 worker 退出，把剩余事件计入 `abandoned_total` 并返回 ctx 错误。
  - **可观测**：`Stats()` 返回累计计数和实时 `Pending`/`Inflight`；`internal/metrics` 暴露 `event_queue_enqueued_total`、`processed_total`、`retries_total`、`failed_total`、`duplicates_total`、`rejected_total{reason}`、`abandoned_total`、`pending`、`inflight`。日志和指标标签只放 kind/key/非敏感 ID，不放 payload。
  - **业务接入**：管理员审核成功（`approved`/`rejected`，条件更新命中 1 行）后，`CommentService` 用幂等键 `comment_moderation:<comment_id>:<status>` 非阻塞提交 `comment_moderation_audit` 事件，payload 只有 `comment_id`、`post_id`、`status`；提交失败只影响审计队列指标，不改变审核 HTTP 响应、数据库事务和既有 outbox 通知。handler 只写一条结构化审计日志。
  - **停机顺序**：`internal/app` 在 HTTP 停止接收新请求后、关闭限流器/缓存/数据库之前，用 10 秒超时关闭事件队列，确保排空期间 handler 还能用依赖。
- **数据流**：

```text
管理员审核评论 ──► CommentService.ReviewComment
                         │ 审核成功（DB 条件更新 + outbox 通知）
                         ▼
              Submit(key, Event) ──非阻塞──► 有界 channel
                         │ 满/关闭/重复：拒绝计数 + 告警日志，不影响审核响应
                         ▼
                 worker pool（默认 4 个）
                         │ handler 错误：指数退避最多 3 次；panic → recover
                         ▼
               ModerationAuditHandler ──► 结构化审计日志（脱敏）
```

- **被问到怎么讲（面试复习清单）**：
  1. **为什么用 channel 队列而不是直接开 goroutine**：直接 `go handle()` 无上限，流量突增会堆积 goroutine、打满内存；有界队列 + 固定 worker 把并发和积压封顶，满了立刻拒绝，形成背压。
  2. **队列满了怎么办**：本场景审计不是主链路，选择非阻塞立即返回 `ErrFull` + 指标/日志告警，保证请求不卡；如果是支付等关键任务不能丢，应走 outbox/Kafka 或同步失败重试，不能用“满了就丢”的模型。
  3. **`select` 为什么能判断满**：`case q.ch <- ev` 只有在 buffer 有空位且立即能发送时才就绪；`default` 做非阻塞兜底，所以满时会走 default，而不是报错或阻塞。
  4. **为什么提交要加锁，发送 channel 本身不是并发安全吗**：channel 发送并发安全，但 `closed` 标志、`dedup` map 和“检查关闭后发送”需要原子；锁保证不会向已关闭 channel 发送导致 panic，也保护去重表。
  5. **幂等键怎么设计，去重表会不会泄漏**：键要由业务唯一事实组成（评论 ID + 状态），TTL 10 分钟防短时间重复投递；map 设 10000 条上限并淘汰最早过期项，保证内存有界。
  6. **重试策略与毒消息**：指数退避避免失败时打爆下游；最多 3 次防止无限重试占住 worker；第 3 次失败记录后丢弃并计入 failed。handler panic 被 recover，否则一个 panic 会让 worker goroutine 直接退出。
  7. **`Close(ctx)` 如何做到不丢不卡**：先停止接收并关闭 channel，worker 把已入队事件处理完；正常排空返回 nil。ctx 到期则取消 handler ctx、等 worker 退出，未处理事件计 abandoned 并返回错误；`sync.Once` 保证重复关闭安全，`goleak` 验证无残留 goroutine。
  8. **为什么不用 Kafka 也做这个**：进程内队列零外部依赖、低延迟，适合非关键审计/旁路任务；代价是进程崩溃会丢、不能跨实例消费。可靠通知继续用 outbox → Kafka，两者互补而不是二选一。
  9. **怎么观测和处理异常**：看 `pending`/`inflight` 判断积压，看 `rejected_total{reason}` 区分满/关闭，看 `duplicates_total`、`retries_total`、`failed_total`、`abandoned_total` 判断重复、下游错误、重试耗尽和关停丢弃；告警日志只带 kind/key/ID，不带评论正文、邮箱、token 或密码。
- **代码与规格锚点**：`pkg/eventqueue/eventqueue.go`、`pkg/eventqueue/eventqueue_test.go`、`service/comment_moderation_event.go`、`service/comment.go`、`internal/metrics/metrics.go`、`internal/app/build.go`；规格 [openspec/specs/async-event-queue/spec.md](../openspec/specs/async-event-queue/spec.md)，归档 change [2026-12-15-add-async-event-queue](../openspec/changes/archive/2026-12-15-add-async-event-queue/)，测试说明见 [testing.md](testing.md)。
