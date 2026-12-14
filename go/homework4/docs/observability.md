# 可观测性：Prometheus 指标

应用通过独立端口暴露 Prometheus 文本格式指标（迭代 6b-1 `add-metrics`），主端口不提供 `/metrics`。

## 1. 配置

| 配置 / 环境变量 | 默认 | 说明 |
|---|---|---|
| `METRICS_ENABLED` / `metrics_enabled` | `true` | 是否启动指标 server；`false` 时完全不监听 |
| `METRICS_BIND` / `metrics_bind` | `127.0.0.1:9091` | 指标监听地址，必须是 `host:port`；不能带 `http://` 前缀，端口 1–65535 |

- 配置校验在启动阶段完成（`config/validate.go` 的 `validateMetrics`），非法值在连库前退出。
- `METRICS_ENABLED=false` 时跳过绑定地址校验，允许地址留空。
- 指标开启后监听失败（例如端口被占用）会使进程启动失败，不静默降级。
- 指标 server 只提供 `GET /metrics`：其它路径返回 404，其它方法返回 405。

## 2. 指标清单

| 指标 | 类型 | 标签 | 来源 |
|---|---|---|---|
| `http_requests_total` | Counter | `method`, `route`, `status` | Gin 指标中间件 |
| `http_request_duration_seconds` | Histogram | `method`, `route` | 桶边界：5ms、10ms、25ms、50ms、100ms、250ms、500ms、1s、2.5s、5s、10s |
| `http_inflight_requests` | Gauge | 无 | 请求进入 +1，结束 -1 |
| `access_log_dropped_total` | CounterFunc | 无 | `logqueue.Queue.Dropped()`，抓取时读取累计值 |
| `db_pool_open_connections` | GaugeFunc | 无 | `sql.DB.Stats().OpenConnections` |
| `db_pool_in_use_connections` | GaugeFunc | 无 | `sql.DB.Stats().InUse` |
| `db_pool_idle_connections` | GaugeFunc | 无 | `sql.DB.Stats().Idle` |
| `db_pool_wait_count_total` | CounterFunc | 无 | `sql.DB.Stats().WaitCount` |
| `db_pool_wait_duration_seconds_total` | CounterFunc | 无 | `sql.DB.Stats().WaitDuration` |
| `go_*` / `process_*` | 标准 collectors | 无 | `client_golang` Go / Process collector |

### 标签规则

- `route` 取 Gin 的 `c.FullPath()` 路由模板（如 `/api/v1/posts/:id`）；未匹配路由记 `unmatched`。
- 禁止使用原始 URL、文章 ID、查询参数、账号、邮箱、token 或请求体作为标签值，避免基数爆炸与敏感信息泄漏。
- 中间件顺序：`RequestID` → `Metrics` → `AccessLog` → `Recovery`；`Metrics` 在 `c.Next()` 返回后读取最终状态码（panic 按 500 记录）。
- 访问日志队列丢弃的 5 秒 `reportDroppedLogs` 日志上报仍保留，与指标并存。

## 3. 本地验证

```bash
cd go/homework4
go run .
```

另开终端：

```bash
# 抓取指标
curl -s http://127.0.0.1:9091/metrics | grep -E '^(http_requests_total|http_request_duration_seconds_count|http_inflight_requests|db_pool_|access_log_dropped_total|go_goroutines)'

# 主端口不暴露指标（应为 404）
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/metrics

# 打一个业务请求后重新抓取，计数应增加
curl -s -o /dev/null http://127.0.0.1:8080/api/v1/posts?limit=1
curl -s http://127.0.0.1:9091/metrics | grep 'http_requests_total'
```

关闭指标：

```bash
METRICS_ENABLED=false go run .
# 此时 127.0.0.1:9091 不监听，主服务正常
```

## 4. 运行心跳

- 应用每 5 分钟输出一条 `level=INFO msg=heartbeat uptime=<时长>`。
- 心跳只包含运行时长，不包含账号、邮箱、token 或请求数据。
- 6b-2 会用「10 分钟没有 heartbeat」判断进程或日志链路断流（`ApiLogSilence`）。

## 5. 故障排查

| 现象 | 排查 |
|---|---|
| 启动报 `监听指标地址 ... 失败` | 端口被占用：`lsof -nP -iTCP:9091`，停掉占用进程或改 `METRICS_BIND` |
| 启动报 `metrics_bind ...` 配置错误 | 检查格式必须是 `host:port`，不带 `http://`，端口 1–65535 |
| 主端口 `/metrics` 返回 404 | 预期行为；指标只在 `METRICS_BIND` 上 |
| `/metrics` 里没有 `http_requests_total` | 还没有请求进入中间件；先打一个业务请求 |
| `db_pool_*` 全为 0 | 连接池当前没有连接 / 没有等待，属于正常快照 |
| 关闭时出现 `指标服务优雅关闭超时` | 有慢客户端占着指标连接；进程仍会在超时后强制关闭退出 |

## 6. 相关文件

- 指标实现：`internal/metrics/metrics.go`
- Gin 中间件：`middleware/metrics.go`
- 独立 server 与开关：`internal/app/metrics.go`
- 心跳：`internal/app/heartbeat.go`
- 配置与校验：`config/config.go`、`config/validate.go`
