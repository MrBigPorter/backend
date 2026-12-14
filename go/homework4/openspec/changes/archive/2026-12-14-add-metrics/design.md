# Design

## Context

见 `proposal.md` 的 Why。当前应用只在 `/healthz` 暴露一次数据库连通性检查；请求计数、延迟、访问日志丢弃与连接池状态都没有出口。进程生命周期集中在 `internal/app.Run`：配置 → 日志 → `build` 装配 → `serve` 主 HTTP → defer 链收尾。`build` 已经持有 `*sql.DB` 和可选的 `*logqueue.Queue`，适合在这里创建指标集合并注入 router。

## Goals / Non-Goals

**Goals:**

- 指标与业务路由解耦：独立端口、独立 registry、独立 server。
- 指标标签有界：只允许路由模板、方法、状态码三个维度。
- 关闭行为与主服务一致：SIGTERM 后不留下悬挂监听或 goroutine。
- 指标包可在没有数据库、没有 HTTP server 的单元测试里用假数据验证。

**Non-Goals:**

- 不在本 change 接入 Prometheus、Grafana、Loki 或告警（属 6b-2）。
- 不做分布式追踪、不采集请求体、不记录用户标识。
- 不改变主端口任何现有路由或错误码。

## Decisions

### 使用独立 registry，不用 `prometheus.DefaultRegisterer`

新建 `prometheus.NewRegistry()`，显式注册 Go/进程 collector 与业务 collector。理由：默认 registry 是进程全局单例，测试里多次构造会重复注册 panic，也容易把测试指标带进生产输出。备选方案是使用默认 registry + `prometheus.Unregister`，但清理顺序脆弱。

### 指标中间件放在 `RequestID` 之后、`AccessLog` 之前

`middleware.Metrics` 先 `c.Next()`，返回后读取 `c.Writer.Status()` 与耗时。放在链首附近才能覆盖后续所有中间件产生的状态码（含 404/405/429/504）。`route` 取 `c.FullPath()`：Gin 只在匹配到路由后返回值，未匹配为空，统一映射为 `unmatched`。绝不使用 `c.Request.URL.Path`，否则文章 ID、验证 token 会进入标签造成基数爆炸和敏感信息泄漏。

### 指标 server 用独立 `http.Server`，与主 server 分开关闭

`internal/app` 新增 `startMetricsServer`：`net.Listen` 失败直接返回错误（fail fast），成功后 `go srv.Serve(ln)`。`Run` 在主 `serve` 之前启动，`serve` 返回后按现有 defer 链调用 `Shutdown`。不复用 `serve` 函数，因为它的日志文案（“服务器启动”“收到退出信号”）只适合主服务，混用会让日志无法区分两个端口。指标 server 沿用 `newServer` 的超时设置，保证慢客户端不能占住连接。

### `access_log_dropped_total` 用 `CounterFunc`，`db_pool_*` 用 `GaugeFunc`

`logqueue.Queue.Dropped()` 与 `sql.DB.Stats()` 都是即时读取的累计值，用函数型 collector 每次抓取时读取，不需要额外 ticker，也不会与 `reportDroppedLogs` 的日志上报重复。`CounterFunc` 要求返回值单调不减；`Dropped()` 本身只增，满足约束。测试时注入返回固定值的假函数即可验证。

### 心跳日志由 `internal/app` 自己发，间隔作为参数

`runHeartbeat(stop, interval, log)` 每 `interval` 输出 `msg="heartbeat"` 与 `uptime`，`Run` 传 5 分钟并 `defer close(stop)`。间隔做成参数是为了测试只跑一个 tick，而不是等 5 分钟。心跳只含时长，不碰请求上下文，避免把用户数据写进日志。

### 配置校验在 `config` 层完成

`metrics_bind` 用 `net.SplitHostPort` + 端口范围校验；`METRICS_ENABLED=false` 时跳过绑定地址校验（允许留空）。这样错误在 `config.Load` 阶段暴露，`Run` 不用重复判断。默认值写在 `SetDefault` 与 `config.dev.yaml` / `config.prod.yaml`，三处一致。

## Risks / Trade-offs

- [指标端口被本机其他进程占用] → 启动失败并输出端口，用户改 `METRICS_BIND` 或关掉占用进程；测试覆盖占用场景。
- [`CounterFunc` 被误用成可下降的值] → 当前只接 `Dropped()`，代码注释写明单调约束；测试断言固定值。
- [未匹配路由全部记 `unmatched`，无法区分扫描路径] → 这是有意的：原始路径既不安全也无统计价值；需要看原始路径时查访问日志。
- [`metrics_enabled` 默认 true，本机同时跑两个实例会冲突] → 单实例部署假设；本地 `go run .` 前先停旧进程，容器场景由 compose 端口映射隔离。
- [心跳每 5 分钟一条，长期运行增加少量日志] → 每天 288 条，相对访问日志可忽略；换来日志链路存活信号。

## Migration Plan

1. 合并后默认开启指标；现有部署无需改配置即可在 `127.0.0.1:9091/metrics` 抓取。
2. 6b-2 在容器内把 `METRICS_BIND` 设为 `0.0.0.0:9091`，宿主只发布回环端口，Prometheus 走 compose 内部网络。
3. 回滚：设置 `METRICS_ENABLED=false` 重启即可，无数据库变更、无数据迁移。

## Open Questions

无。
