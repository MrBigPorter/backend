# Tasks

## 1. 依赖与配置

- [x] 1.1 在 `go.mod` 引入 `github.com/prometheus/client_golang`，运行 `go mod tidy` 后 `go build ./...` 通过
- [x] 1.2 在 `config/config.go` 增加 `metrics_enabled`（默认 true）与 `metrics_bind`（默认 `127.0.0.1:9091`），在 `config.dev.yaml`、`config.prod.yaml` 显式写出；`go test ./config` 覆盖默认值与 `TestValidateMetricsBindRejectsInvalid`（缺端口、端口越界、带 scheme 均失败）
- [x] 1.3 在 `config/validate.go` 增加绑定地址校验，关闭指标时允许空地址；`go test ./config -run TestValidateMetrics` 通过

## 2. 指标包与请求中间件

- [x] 2.1 新增 `internal/metrics`：独立 `Registry`，注册 `http_requests_total`、`http_request_duration_seconds`、`http_inflight_requests`、`access_log_dropped_total`、`db_pool_*` 与 Go/进程 collector；构造函数接收 `func() sql.DBStats` 与 `func() int64`；`go test ./internal/metrics` 通过 `TestMetricsRegistryExposesSeries`、`TestMetricsDroppedCounterFunc`
- [x] 2.2 新增 `middleware/metrics.go`：`route` 取 `c.FullPath()`，空值记 `unmatched`，inflight 在 `c.Next()` 前后加减；`go test ./middleware -run TestMetrics` 通过
- [x] 2.3 `router/router.go` 增加 `WithMetrics` option，把中间件挂在 `RequestID` 之后、`AccessLog` 之前；`go test ./router -run TestRouterMetricsNotExposedOnMainPort` 确认主端口 `/metrics` 为 404

## 3. 进程生命周期与心跳

- [x] 3.1 新增 `internal/app/metrics.go`：监听失败返回错误，成功后后台 `Serve`，提供 `Shutdown`；`go test ./internal/app -run 'TestStartMetricsServer|TestMetricsServerShutdown'` 覆盖启动、抓取与关闭
- [x] 3.2 在 `internal/app/build.go` 装配指标集合与 router option，在 `internal/app/app.go` 启动指标 server 并接入 defer 关闭链；`go test ./internal/app` 通过 `TestStartMetricsServerPortInUse`
- [x] 3.3 新增 `internal/app/heartbeat.go`，每 5 分钟输出 `msg="heartbeat"` 与 `uptime`，停止信号可退出；`go test ./internal/app -run TestHeartbeat` 通过

## 4. 文档

- [x] 4.1 新增 `docs/observability.md`：指标清单、标签规则、`METRICS_ENABLED`/`METRICS_BIND`、本地 `curl` 与故障排查；按文档命令实测 `curl http://127.0.0.1:9091/metrics` 返回 200
- [x] 4.2 更新 `docs/environment.md`（两个配置项）、`docs/architecture.md`（独立指标端口）、`docs/testing.md`（新增测试入口）；`grep -R "METRICS_BIND" docs/` 能找到三处说明

## 5. 集成验收与对抗性反查

- [x] 5.1 运行 `go test -race -count=1 ./internal/metrics ./middleware ./router ./config ./internal/app`，全部通过且无数据竞争
- [x] 5.2 运行 `METRICS_ENABLED=true go run .`，`curl -s http://127.0.0.1:9091/metrics | grep -E 'http_requests_total|http_inflight_requests|db_pool_'` 有输出；`curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/metrics` 为 404
- [x] 5.3 运行 `make check-matrix ALL=1`、`make check-tests`，矩阵与包级测试门禁通过
- [x] 5.4 填写下方测试矩阵，七行状态均为「覆盖」或「不适用」，验证列写明测试名或命令

### 测试矩阵

| 维度 | 状态 | 验证 |
|---|---|---|
| 正例 | 覆盖 | `TestMetricsMiddlewareRecordsRequest`：一次 200 请求后 `http_requests_total{route,status}` 增加；`TestMetricsHandlerServesRegistry`：`/metrics` 返回 200 且含 `http_requests_total` |
| 反例 | 覆盖 | `TestValidateMetricsBindRejectsInvalid`：缺端口/越界/带 scheme 启动失败；`TestMetricsDisabledNoListener`：关闭后端口不监听；`TestRouterMetricsNotExposedOnMainPort`：主端口 `/metrics` 404 |
| 并发 | 覆盖 | `TestMetricsMiddlewareConcurrentRequests`：100 并发请求后计数精确为 100、inflight 回 0，`-race` 通过 |
| 异常故障 | 覆盖 | `TestStartMetricsServerPortInUse`：先占用端口再启动返回错误；`TestMetricsRegistryExposesSeries` 在无数据库连接时仍可抓取 |
| 生命周期 | 覆盖 | `TestMetricsServerShutdown`：启动后 Shutdown，端口释放且 `Serve` 返回 `http.ErrServerClosed`；`TestHeartbeat`：停止信号后循环退出 |
| 数据量 | 覆盖 | `TestMetricsRouteLabelUsesTemplate`：1000 个不同文章 ID 请求后 `route` 只有 `/api/v1/posts/:id` 一个值 |
| 安全 | 覆盖 | `TestMetricsNoSensitiveLabels`：标签不含账号/邮箱/token/原始路径；`TestRouterMetricsNotExposedOnMainPort`：主端口扫不到指标端点 |

## Workflow follow-up

- 用户确认后提交并归档 `add-metrics`，同步 `runtime-observability` 主 spec。
- 归档后规划 6b-2 `add-log-alerting`。
