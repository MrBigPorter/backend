# Proposal

## Why

应用上线后目前只有日志，没有指标：QPS、错误率、延迟、数据库连接池压力和访问日志丢弃量都只能靠翻日志猜。进程是否存活、日志链路是否通畅，也没有可抓取的信号。迭代 6b-1 先补齐应用侧的 Prometheus 指标与运行心跳，为 6b-2 的抓取、看板和邮件告警提供数据源。

## What Changes

- 新增配置 `METRICS_ENABLED`（默认 true）与 `METRICS_BIND`（默认 `127.0.0.1:9091`）。开启时启动一个独立 HTTP server，只提供 `GET /metrics`；监听失败直接导致启动失败，不静默降级；与主服务共用优雅关闭。
- 主端口（8080）不注册 `/metrics`，保持 404；不改变任何业务路由。
- 新增指标：
  - `http_requests_total{method,route,status}`：`route` 使用 Gin 路由模板，未匹配路由记 `unmatched`，禁止原始路径或 ID 进标签。
  - `http_request_duration_seconds{method,route}` 直方图。
  - `http_inflight_requests` gauge。
  - `access_log_dropped_total`：读取现有 `logqueue.Queue.Dropped()` 累计值。
  - `db_pool_*`：来自底层 `sql.DB.Stats()` 的连接池指标。
  - 标准 Go 运行时与进程指标（`go_*`、`process_*`）。
- 每 5 分钟输出一条 `msg="heartbeat"` 的 Info 日志，供 6b-2 判断「进程还活着但日志链路断了」。
- 新增 `internal/metrics`、`middleware/metrics.go`、`internal/app/metrics.go`、`internal/app/heartbeat.go`；`go.mod` 引入 `prometheus/client_golang`。
- 文档同步：新增 `docs/observability.md`，更新 `docs/environment.md`、`docs/architecture.md`、`docs/testing.md`。
- 非破坏：不修改现有接口契约，不改数据库，不新增迁移，不改变现有日志字段。

## Capabilities

### New Capabilities

- `runtime-observability`: 应用侧指标端点、指标集合与标签规则、独立端口生命周期，以及用于判断日志链路存活的运行心跳。

### Modified Capabilities

（无：现有 `runtime-hardening` 与 `production-baseline` 的要求不变，本次只新增可观测性能力。）

## Impact

- 配置：`config/config.go`、`config/validate.go`、`config.dev.yaml`、`config.prod.yaml`。
- HTTP 装配：`router/router.go`、`middleware/metrics.go`。
- 进程生命周期：`internal/app/app.go`、`internal/app/build.go`、`internal/app/metrics.go`、`internal/app/heartbeat.go`。
- 依赖：`github.com/prometheus/client_golang`。
- 测试：`internal/metrics`、`middleware`、`router`、`config`、`internal/app`。
- 部署：本 change 只提供指标端口与配置项；Prometheus 抓取、Grafana 看板与告警在 6b-2 接入。
