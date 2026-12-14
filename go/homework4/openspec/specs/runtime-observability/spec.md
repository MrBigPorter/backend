# runtime-observability Specification

## Purpose

让运行中的应用自己产生可抓取的 Prometheus 指标与存活心跳，使 QPS、错误率、延迟、数据库连接池和日志队列状态可以被外部监控系统观察。

## Requirements

### Requirement: 指标端点与开关

应用 SHALL 通过 `metrics_enabled`（默认 true）和 `metrics_bind`（默认 `127.0.0.1:9091`）控制指标端点。启用时 MUST 启动独立 HTTP server，只提供 `GET /metrics`，返回 Prometheus 文本格式；`metrics_bind` MUST 在启动监听前校验为合法 `host:port`。监听失败 MUST 使进程启动失败。主端口 MUST NOT 提供 `/metrics`。

#### Scenario: 默认配置可抓取

- **WHEN** 使用默认配置启动应用并请求 `http://127.0.0.1:9091/metrics`
- **THEN** 返回 200，响应体包含 `# HELP http_requests_total` 等 Prometheus 文本

#### Scenario: 关闭指标不监听

- **WHEN** 设置 `METRICS_ENABLED=false` 启动应用
- **THEN** 指标端口没有监听，连接被拒绝，主服务仍正常提供接口

#### Scenario: 非法绑定地址启动失败

- **WHEN** 设置 `METRICS_BIND=9091`、端口越界或带 `http://` 前缀启动
- **THEN** 进程在监听主端口前以非零状态退出，并输出可定位的配置错误

#### Scenario: 主端口不暴露指标

- **WHEN** 请求主端口 `GET http://127.0.0.1:8080/metrics`
- **THEN** 返回 404 与 `code=40400`，主端口路由表中没有指标路由

### Requirement: HTTP 请求指标

应用 MUST 记录 `http_requests_total{method,route,status}`、`http_request_duration_seconds{method,route}` 直方图和 `http_inflight_requests` gauge。`route` MUST 使用 Gin 路由模板；未匹配路由 MUST 记为 `unmatched`。MUST NOT 使用原始路径、文章 ID 或查询参数作为标签值。请求开始 MUST 使 inflight 加一，请求结束 MUST 减一。

#### Scenario: 不同文章 ID 只产生一个路由标签

- **WHEN** 依次请求 `/api/v1/posts/123` 与 `/api/v1/posts/456`
- **THEN** `http_requests_total` 只有 `route="/api/v1/posts/:id"` 一个标签值，series 数不随 ID 增长

#### Scenario: 未匹配路由记为 unmatched

- **WHEN** 请求不存在的路径 `/no-such-route`
- **THEN** 指标中 `route="unmatched"`，`status="404"`，标签里不出现原始路径

#### Scenario: 状态码与延迟被记录

- **WHEN** 请求依次返回 200 与 500
- **THEN** `http_requests_total` 分别出现 `status="200"` 与 `status="500"`，直方图样本数同步增加

#### Scenario: 并发结束后 inflight 归零

- **WHEN** 100 个并发请求全部结束
- **THEN** `http_inflight_requests` 回到 0，请求计数精确增加 100

### Requirement: 运行时依赖指标

指标 MUST 包含 `access_log_dropped_total`、`db_pool_open_connections`、`db_pool_in_use_connections`、`db_pool_idle_connections`、`db_pool_wait_count_total`、`db_pool_wait_duration_seconds_total`，以及标准 Go 运行时与进程指标。值 MUST 在抓取时反映当前状态。指标标签 MUST NOT 包含账号、邮箱、token、SQL 文本或请求体。

#### Scenario: 访问日志丢弃数可见

- **WHEN** 访问日志队列累计丢弃 7 条后抓取 `/metrics`
- **THEN** `access_log_dropped_total` 的值为 7，且不出现具体日志内容

#### Scenario: 连接池状态可见

- **WHEN** 数据库连接池处于若干打开、使用中与空闲连接状态
- **THEN** 三个连接池 gauge 与两个等待累计值反映同一时刻的 `sql.DB.Stats()`

#### Scenario: 指标不含敏感数据

- **WHEN** 抓取 `/metrics` 并搜索邮箱、`Authorization`、`token` 或密码字段名
- **THEN** 结果只包含指标名、标签和数值，不包含上述敏感内容

### Requirement: 指标服务生命周期

指标 server MUST 与主 HTTP 服务共用优雅关闭：主服务退出后 MUST 关闭指标 server，且 MUST NOT 阻塞进程退出。指标端口被占用或监听失败时 MUST 返回启动错误，MUST NOT 静默跳过。指标 server 运行期异常退出 MUST 记录 error 日志，MUST NOT 让主服务停止处理请求。

#### Scenario: 关闭信号同时停止两个 server

- **WHEN** 应用收到 SIGTERM 并完成主服务优雅关闭
- **THEN** 指标端口不再接受连接，进程在既有超时内退出

#### Scenario: 端口被占用时启动失败

- **WHEN** 目标指标端口已被其他进程占用后启动应用
- **THEN** 启动返回明确错误并以非零状态退出，不继续提供主服务

### Requirement: 运行心跳日志

应用 MUST 每 5 分钟输出一条 `msg="heartbeat"` 的 Info 日志，包含进程已运行时长。心跳 MUST NOT 包含账号、邮箱、token 或请求数据。收到停止信号后心跳循环 MUST 退出。

#### Scenario: 按周期输出心跳

- **WHEN** 心跳循环运行满一个周期
- **THEN** 日志出现一条 `msg="heartbeat"` 且带 `uptime` 字段的 Info 记录

#### Scenario: 停止后不再输出

- **WHEN** 关闭心跳停止信号
- **THEN** 循环退出，之后不再产生心跳日志
