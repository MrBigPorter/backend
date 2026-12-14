# 观测与告警本地演练记录（2026-12-14）

> 对应变更 `add-log-alerting` 任务 5.1–5.5。只做 Compose/观测配置与本地演练，未改 Go 代码。除特别说明外时间均为 UTC；本地时区为 UTC+8。

## 0. 环境与安全约束

- 仓库：`/Volumes/MySSD/work/study/backend/go/homework4`，分支 `main`，Docker 由 macOS Colima 提供。
- 宿主端口 `127.0.0.1:3000`、`127.0.0.1:9090`、`0.0.0.0:3100` 已被本机其它服务占用，本次统一覆盖回环端口：
  - `LOKI_PORT=13100`、`PROMETHEUS_PORT=19090`、`GRAFANA_PORT=13000`、`ALERTMANAGER_PORT=19093`。
  - api 保持 `127.0.0.1:8081`（业务）与 `127.0.0.1:9091`（指标）。
- 同 Compose project `homework4` 中已有共享容器 `blog-db`、`blog-redis`、`blog-kafka`、`blog-outbox-relay`、`blog-transcode-worker`，演练全程未停止、未重建；没有执行整项目 `docker compose down` / 普通 `up`，只用 `--no-deps` 拉起/重建本次观测服务，用显式服务名做停止与删除。
- 临时启动了演练用 Mailpit 容器 `hw4-drill-mailpit`（`axllent/mailpit:v1.21.8`），加入 `homework4_observability` 网络并设置网络别名 `mailpit`，Web/API 映射 `127.0.0.1:18025→8025`（容器内 SMTP `1025`）；未改动已有的 `blog-mailpit`：

  ```bash
  docker run -d --name hw4-drill-mailpit --network homework4_observability \
    --network-alias mailpit -p 127.0.0.1:18025:8025 axllent/mailpit:v1.21.8
  ```
- **Colima Docker socket 踩坑与修正**：最初按宿主机 CLI 的 socket 路径设置 `DOCKER_SOCK="$HOME/.colima/default/docker.sock"`，Alloy 报 `Cannot connect to the Docker daemon at unix:///var/run/docker.sock`。检查发现容器内 `/var/run/docker.sock` 被创建成了空目录：容器 bind 源由 Colima VM 内的 dockerd 解析，VM 中不存在宿主机该路径。改回默认 `/var/run/docker.sock` 后 Alloy 正常发现容器；相关文档与 `design.md` 已改为“Colima 保持默认挂载”。

## 1. 任务 5.1：起栈与端到端验证

启动命令（`--no-deps` 避免触碰共享容器）：

```bash
cd /Volumes/MySSD/work/study/backend/go/homework4
LOKI_PORT=13100 PROMETHEUS_PORT=19090 GRAFANA_PORT=13000 ALERTMANAGER_PORT=19093 \
  docker compose --profile observability up -d --no-deps --build \
  api loki alloy grafana prometheus alertmanager
```

健康与数据源检查结果：

| 检查 | 命令 | 结果 |
|---|---|---|
| api 健康 | `curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8081/healthz` | `200` |
| 独立指标端点 | `curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:9091/metrics` | `200` |
| Prometheus 就绪 | `curl -s http://127.0.0.1:19090/-/ready` | `200` |
| Prometheus target | `GET /api/v1/targets` | `blog-api` 为 `up`，无 lastError |
| Loki 就绪 | `curl -s http://127.0.0.1:13100/ready` | 启动约 20 秒后 `200` |
| Grafana 健康 | `curl -s http://127.0.0.1:13000/api/health` | `200` |
| Grafana 数据源 | `GET /api/datasources/uid/<uid>/health` | `Loki: OK`、`Prometheus: OK` |
| Grafana 看板 | `GET /api/search?type=dash-db` | 预置 `Blog API 总览`（`blog-api-overview`），7 个面板 |
| Alertmanager 就绪 | `curl -s http://127.0.0.1:19093/-/ready` | `OK` |
| Alloy 日志采集 | `GET /loki/api/v1/labels` | `container`、`project`、`service`、`service_name`；无路径/ID 标签 |
| Loki 日志查询 | `GET /loki/api/v1/query_range?query={service="api"}` | 返回 JSON 日志；`service="api"`、`container="homework4-api-1"`、`project="homework4"` |

看板 7 个面板表达式与发压后的实测结果（Prometheus/Loki 同源查询）：

| 面板 | 表达式 | 实测 |
|---|---|---|
| QPS | `sum(rate(http_requests_total[1m]))` | `0.2222` |
| 5xx 比例 | `sum(rate(http_requests_total{status=~"5.."}[5m])) / sum(rate(http_requests_total[5m]))` | 空（演练未产生 5xx 流量，符合预期） |
| p95 延迟 | `histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket[5m])))` | `0.00493` |
| Inflight 请求数 | `http_inflight_requests` | `0` |
| 数据库连接池 | `db_pool_open_connections` / `in_use` / `idle` | `10 / 0 / 10`（重启前后连接池稳定） |
| API 日志量 | `sum(count_over_time({service="api"}[1m]))` | `20` |
| 最近 5xx 日志 | `{service="api"} \| json \| status >= 500` | 空（无 5xx 日志，符合预期） |

Loki 3.3.2 ruler 规则接口确认：`GET http://127.0.0.1:13100/prometheus/api/v1/rules` 返回 `blog-api-logs` 组的 `ApiPanic`、`ApiLogSilence`；Prometheus `GET /api/v1/rules` 返回 `blog-api` 组的 `ApiHigh5xxRatio`、`ApiDown`、`AccessLogDropped`。

## 2. 任务 5.2：并发、基数与敏感信息

### 并发计数

```bash
# 发压前直接抓 /metrics：http_requests_total{method="GET",route="/healthz",status="200"} 1
seq 1 500 | xargs -P 50 -I{} \
  curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8081/healthz \
  | sort | uniq -c
```

结果：

- 500 个请求全部返回 `200`，耗时约 `0.953s`（`xargs -P 50`）。
- 发压后 `http_requests_total{method="GET",route="/healthz",status="200"}` 从 `1` 变为 `501`，增量正好 `500`。
- `http_inflight_requests` 回到 `0`。
- 等待 Prometheus 抓取后 `GET /api/v1/query?query=http_requests_total{route="/healthz",status="200"}` 返回 `501`。
- Loki `sum(count_over_time({service="api"} |= "http_request" |= "\"path\":\"/healthz\"" [10m]))` 返回 `501`，与请求数一致。

### 基数与敏感信息

```bash
curl -s -o /dev/null -w '%{http_code}\n' \
  http://127.0.0.1:8081/no-such-path/secret-id-12345
# 404
```

- 指标中该请求只落在 `route="unmatched", status="404"`，标签中无 `/no-such-path/secret-id-12345`、无原始 URL/ID；计数从 `1` 变为 `2`。
- Loki 标签仍只有 `container`、`project`、`service`、`service_name`（以及 Loki 自动识别的 `detected_level`），没有原始路径或请求 ID 标签；原始路径只作为访问日志 JSON 的 `path` 字段。
- 扫描 Loki 中 `{service="api"}` 的 552 行 JSON 日志，未发现 `password`/`token`/`secret`/`authorization` 的明文赋值；访问日志只包含 `request_id`、`user_id`、`method`、`path`、`status`、`latency`、`client_ip`、`size` 等字段。

## 3. 任务 5.3：故障演练（Alertmanager 与 Mailpit 实测）

本地 dev 规则把 `ApiDown`/`AccessLogDropped`/`ApiHigh5xxRatio` 的 `for` 缩短为 `10s`、抓取与规则评估间隔 `15s`；Alertmanager `group_wait: 10s`、`group_interval: 1m`、`group_by: ["alertname"]`、`send_resolved: true`。邮件通过根 compose 注入的 `mailpit:1025`（无 TLS）投递到 `ops@blog.local`。

### 3.1 ApiPanic（向容器 stdout 注入 panic recovered 日志）

不改代码，只向 api 容器 PID 1 的 stdout 写一条演练日志：

```bash
docker exec homework4-api-1 sh -c \
  'printf "%s\n" "{\"time\":\"2026-12-14T15:11:30Z\",\"level\":\"ERROR\",\"msg\":\"panic recovered\",\"component\":\"http\",\"panic\":\"observability drill injection\",\"request_id\":\"drill-panic\"}" > /proc/1/fd/1'
```

- Loki 随后可查到 `{service="api"} |= "panic recovered"`（1 条，`detected_level="error"`）。
- Loki ruler 评估：`15:11:58` 进入 firing；Alertmanager `/api/v2/alerts` 出现 `alertname=ApiPanic, severity=critical, service=api, state=active`。
- Mailpit `15:12:08` 收到 `[FIRING:1] ApiPanic (homework4-api-1 error homework4 api api critical)`。
- 注入日志滑出 1 分钟窗口后：`15:13:01` 查询 Alertmanager 已无该告警；`15:13:08` 收到 `[RESOLVED] ApiPanic (...)`。

邮件正文摘要（Mailpit `/api/v1/message/<id>` 的 `Text`）：

```text
1 alert for alertname=ApiPanic
[1] Firing
Labels
alertname = ApiPanic
container = homework4-api-1
service = api
severity = critical
Annotations
description = 最近 1 分钟 api 日志包含 panic recovered，检查进程状态与恢复堆栈。
runbook_url = docs/runbook.md#告警处置
summary = API 日志出现 panic recovered
```

### 3.2 ApiDown（停止 api 再恢复）

```bash
docker stop homework4-api-1      # 15:14:26
# ... 等告警与邮件 ...
docker start homework4-api-1     # 15:15:17；随后 healthz=200
```

- `15:14:26` 停止后，Prometheus 抓取失败；`15:15:02` Alertmanager 显示 `alertname=ApiDown, state=active`（规则表达式 `up{job="blog-api"} == 0`）。
- `15:15:09` Mailpit 收到 `[FIRING:1] ApiDown (api:9091 blog-api api critical)`。
- `15:15:17` 启动 api，`healthz=200`；`15:15:46` 告警已不在 active 列表；`15:16:09` 收到 `[RESOLVED] ApiDown (api:9091 blog-api api critical)`。
- 邮件摘要：`summary = API 指标抓取失败或进程不可用`，`description = Prometheus 无法抓取 api:9091。`，`runbook_url = docs/runbook.md#告警处置`。

### 3.3 AccessLogDropped（LOG_QUEUE_SIZE=1 并发打满队列）

用临时覆盖文件（不写入仓库）重建 api，只改容器环境 `LOG_QUEUE_SIZE=1`，其余 compose 配置不变：

```bash
cat > /tmp/hw4-logq-override.yml <<'EOF'
services:
  api:
    environment:
      LOG_QUEUE_SIZE: "1"
EOF
docker compose -f docker-compose.yml -f /tmp/hw4-logq-override.yml \
  --profile observability up -d --no-deps --force-recreate api
# 容器内 /proc/1/environ 确认 LOG_QUEUE_SIZE=1
seq 1 500 | xargs -P 50 -I{} \
  curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8081/healthz | sort | uniq -c
# 500 个 200
curl -s http://127.0.0.1:9091/metrics | grep '^access_log_dropped_total'
# 0 -> 32（后续 10 个并发请求再增加到 35）
```

- Prometheus `15:16:47` 规则 `AccessLogDropped` 进入 `pending`；`15:17:03` 进入 `firing`，Alertmanager 出现 `state=active`，标签含 `severity=warning, service=api`。
- `15:17:09` Mailpit 收到 `[FIRING:1] AccessLogDropped (api:9091 blog-api api warning)`。
- 邮件摘要：`summary = 访问日志队列已发生丢弃`，`description = 最近 5 分钟 access_log_dropped_total 有增长，检查日志队列容量与下游阻塞。`。
- `increase(access_log_dropped_total[5m])` 在 `15:22:31` 查询回到 `0`；`15:22:47` Alertmanager 无 active 告警；`15:23:09` 收到 `[RESOLVED] AccessLogDropped (api:9091 blog-api api warning)`。
- 演练后已用不带覆盖的 compose 正常重建 api，确认容器环境无 `LOG_QUEUE_SIZE`（恢复默认 1024），`healthz=200`。

### 3.4 ApiLogSilence

首次起栈时 Loki 尚无历史 heartbeat，规则 `absent_over_time({service="api"} |= "heartbeat" [10m])` 在 `15:08:58` 立即 firing，`15:09:08` 收到 `[FIRING:1] ApiLogSilence (api critical)`；api 运行时第 5 分钟输出首条 heartbeat（`15:13:45`，Loki 可查 `msg="heartbeat"`，`uptime=300000918038`，约 5 分钟），规则在 `15:14:02` 恢复，`15:14:08` 收到 `[RESOLVED] ApiLogSilence (api critical)`。

控制变量演练（只停日志链路、保持 api 运行）：

- `15:28:40.846` Loki 收到停链路前的最后一条 heartbeat（`uptime=300001958351`）；更早两条为 `15:13:45`、`15:21:17`。
- `15:29:01` 执行 `docker stop homework4-alloy-1` 断开日志链路；此时 `homework4-api-1` 仍在运行，`/healthz` 返回 `200`，Alertmanager 无 `ApiDown` 告警，排除 api 进程宕机。
- 10 分钟窗口到期后，Loki ruler 在 `15:38:58` 评估为 firing；Alertmanager `/api/v2/alerts` 出现 `alertname=ApiLogSilence, service=api, severity=critical, state=active`，`startsAt=2026-12-14T15:38:58.386Z`。
- `15:39:08` Mailpit 收到 `[FIRING:1] ApiLogSilence (api critical)`（消息 ID `MtPUrgr23yfjX5xYckd8GR`）。邮件摘要：`summary = API 超过 10 分钟没有 heartbeat 日志`，`description = 最近 10 分钟 Loki 未收到 api heartbeat，检查进程、Alloy 日志链路以及 LOG_LEVEL=info。`，`runbook_url = docs/runbook.md#告警处置`。
- `15:39:14` 执行 `docker start homework4-alloy-1` 恢复采集，`15:39:31` 查询确认 Loki 重新收到 api 日志；Alloy 回读停机期间的容器日志，Loki 中可查到 `15:38:40.845` 的 heartbeat（`uptime=900001448583`），说明 API 进程和心跳未中断，只是日志采集链路断开。
- `15:40:08` 查询 Alertmanager active 列表为空，Mailpit 收到 `[RESOLVED] ApiLogSilence (api critical)`（消息 ID `M4YTZvtSZSqfue2eEKFq9C`）；此时 api `/healthz=200`，Alloy 为 `running healthy`。

## 4. 任务 5.4：生命周期验证

为避免影响同项目共享容器，用“显式删除本次六个服务容器（不带 `-v`）”模拟 `down`，再用 `--no-deps` 拉起：

```bash
# 1) 优雅关闭 api（正常环境 LOG_QUEUE_SIZE 默认）
docker stop -t 30 homework4-api-1
# 2) 删除本次观测容器，保留命名卷与网络；共享容器不受影响
docker compose --profile observability rm -f --stop \
  api loki alloy grafana prometheus alertmanager
# 3) 确认共享容器仍在运行、卷仍在
docker ps --format '{{.Names}}\t{{.Status}}'
docker volume ls | grep -E 'homework4_(loki|prom|grafana|alertmanager)'
# 4) 重新拉起（保持自定义回环端口）
LOKI_PORT=13100 PROMETHEUS_PORT=19090 GRAFANA_PORT=13000 ALERTMANAGER_PORT=19093 \
  docker compose --profile observability up -d --no-deps \
  api loki alloy grafana prometheus alertmanager
```

结果：

- **优雅关闭**：`docker stop -t 30 homework4-api-1` 后退出码 `exit=0`、`oom=false`；api 日志尾部出现 `收到退出信号，开始优雅关闭`、`server 已退出`，未发现 panic/fatal 噪音（除演练注入的 `panic recovered` 字符串外）。
- **共享容器未受影响**：删除前后 `blog-db`、`blog-redis`、`blog-kafka`、`blog-outbox-relay`、`blog-transcode-worker` 均保持 `Up ...`。
- **数据卷保留**：`homework4_loki_data`、`homework4_prom_data`、`homework4_grafana_data`、`homework4_alertmanager_data` 仍在。
- **重起后数据仍在**：
  - Loki 查询 `sum(count_over_time({service="api"} |= "panic recovered" [1h]))` 仍返回 `1`；新请求日志也能继续进入 Loki。
  - Prometheus 历史查询 `time=1797261684`（15:21:24 UTC）的 `access_log_dropped_total` 仍返回 `35`（重启前采样值），证明 TSDB 卷数据保留；查询规则列表恢复为三条规则（均为 inactive）。
- **provisioning 与规则重载**：Grafana 数据源健康检查再次返回 Loki/Prometheus `OK`，看板 `Blog API 总览` 仍有 7 个面板；Prometheus 规则 3 条、Loki ruler 规则 2 条重新加载。
- **卷占用**：重起后 `du -sh` 为 Loki `/loki` `240K`（首次启动后曾 `592K`，compactor/文件整理后回落）、Prometheus `/prometheus` `104K`、Grafana `/var/lib/grafana` `14M`、Alertmanager `/alertmanager` `4K`。

## 5. 任务 5.5：数据量与保留

- **Prometheus**：
  - 容器启动参数 `docker inspect homework4-prometheus-1 --format '{{json .Args}}'` 含 `--storage.tsdb.retention.time=15d`。
  - `/api/v1/status/flags` 返回 `storage.tsdb.retention.time: 15d`、`storage.tsdb.retention.size: 0B`。
  - 最近 24 小时查询 `query_range(query=sum(http_requests_total), start=now-86400, step=3600)` 返回 `status success`、1 个点（历史刚启动，只有 `15:17` 附近样本 `501`）。
- **Loki**：
  - `curl -s http://127.0.0.1:13100/config` 中生效配置包含 `retention_period: 1w`（即 168h）、`retention_enabled: true`、`compaction_interval: 10m`、`delete_request_store: filesystem`、`alertmanager_url: http://alertmanager:9093`。
  - Loki 启动日志显示 `this instance has been chosen to run the compactor, starting compactor`、`waiting 10m0s for ring to stay stable...`。
  - 最近 24 小时日志查询 `GET /loki/api/v1/query_range?query={service="api"}&start=<now-24h>&limit=2` 返回 `status success`、2 个 stream、2 条日志。
  - 卷占用有上限由 7 天保留期 + compactor 清理约束（不是磁盘配额硬上限），需结合宿主磁盘监控；Prometheus 同理保留 15 天。

## 6. 失败与注意事项

1. **Colima socket 路径**：`DOCKER_SOCK="$HOME/.colima/default/docker.sock"` 不能用于容器 bind 源，必须保持默认 `/var/run/docker.sock`（本机 CLI 的 `DOCKER_HOST` 才指向 Colima socket）。已同步修正文档与设计记录。
2. **本机端口冲突**：3000/9090/3100 已被占用；演练使用环境变量覆盖宿主端口（13100/19090/13000/19093），回环绑定不变。
3. **共享容器保护**：同 project 已有 `blog-*` 容器，未执行整项目 `docker compose down`；用 `--no-deps` 与显式服务名操作。若在没有共享容器的独立环境，标准 `docker compose --profile observability down`（不带 `-v`）等价于本次显式删除容器；仍不要带 `-v`。
4. **`ApiLogSilence` 冷启动误报**：Loki 刚启动还没有 heartbeat 时，`absent_over_time(...[10m])` 会立即满足并告警；生产是长运行进程，首次部署时需知晓或等到心跳进入后自行恢复。
5. **5xx 面板空数据**：没有 5xx 流量时 `5xx 比例` 与 `最近 5xx 日志` 面板为空是 PromQL/LogQL 真实语义，不代表数据源故障。
6. **本地 api 日志含 Gin debug 行**：容器以 `CONFIG_ENV=dev` 运行，Gin 仍会打印路由调试行；不影响 JSON 访问日志、指标和 Loki 采集。
7. **本地测试与 9091 端口冲突**：观测栈 api 容器占用宿主 `127.0.0.1:9091` 时，`make check-tests` 的根包集成测试 `TestRunGracefulShutdownWithInFlightProfileWrites` 会因子进程无法绑定默认指标端口 9091 而报 `服务在健康检查前退出: exit status 1`。这是本地端口冲突，不是 Go 回归；移除 `homework4-api-1` 释放 9091 后重跑 `make check-tests` 通过（本次已验证），已同步写入 `docs/observability.md` 故障排查。

## 7. 收尾与清理

- 演练结束后执行以下清理，仅删除本次启动的容器（不删除卷与共享网络）：

  ```bash
  docker rm -f homework4-api-1 homework4-loki-1 homework4-alloy-1 \
    homework4-grafana-1 homework4-prometheus-1 homework4-alertmanager-1 \
    hw4-drill-mailpit
  ```

- 清理后确认：上述七个容器均已移除；既有 `blog-db`、`blog-redis`、`blog-kafka`、`blog-outbox-relay`、`blog-transcode-worker` 仍为 `Up`，既有 `blog-mailpit`、`blog-mail-worker`、`blog-kafka-init` 保持原停止状态，未被启动或删除；宿主 `127.0.0.1:9091` 已释放。
- 观测命名卷（`homework4_loki_data`、`homework4_prom_data`、`homework4_grafana_data`、`homework4_alertmanager_data`）未删除，保留演练数据供复查；如不再需要可由维护者确认后清理。
