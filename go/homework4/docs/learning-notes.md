# 迭代 2–4.5 基础设施学习笔记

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
