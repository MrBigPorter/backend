# Worker / Kafka / 邮件可观测性隔离演练记录（2026-12-15）

> 对应变更 `add-worker-observability` 任务 6.1–6.5。演练在独立 Compose 项目 `hw4obsdrill` 中完成，未停止、重建或修改共享 `homework4` 容器与卷。除特别说明外时间均为 UTC；本地日期为 UTC+8 的 2026-12-15。

## 0. 隔离环境与安全约束

- 演练目录：`/Volumes/MySSD/work/.hw4-obs-drill`（临时副本，演练后已删除）。
- 临时 Compose 项目名：`hw4obsdrill`；临时容器名统一改为 `hw4obsdrill-*`，未复用共享 `blog-*` 容器名。
- 临时端口全部避开默认值与共享端口：

  | 服务 | 临时宿主端口 |
  |---|---|
  | API 业务 / 指标 | `127.0.0.1:18080` / `127.0.0.1:19091` |
  | PostgreSQL | `15433` |
  | Redis | `16380` |
  | Kafka | `19094` |
  | Mailpit SMTP / Web | `11025` / `18025` |
  | Loki / Prometheus / Grafana / Alertmanager | `13101` / `19095` / `13001` / `19093` |

- 临时环境变量均为演练假值（`CONFIG_ENV=dev`、`R2_*` 为 `drillfake`/`drill-*` 占位、Grafana 密码为临时假值），不读取也不写入真实凭据；演练记录不保存任何真实密钥。
- 临时副本只改容器名、build context、宿主端口与 Kafka `advertised.listeners`；另在临时 `alloy.alloy` 增加 `com.docker.compose.project=hw4obsdrill` 过滤条件，避免采集共享项目日志（仓库内 Alloy 配置不变）。
- 隔离库 `blog` 由 `./migrate up` 迁移到 `version=10 dirty=false`，然后执行 `kafka-init` 建 topic。
- 共享容器对照：演练全程只执行只读查询；清理临时项目后 `docker ps` 与清理前（剔除 `hw4obsdrill-*`）对比一致，共享 `blog-db`、`blog-redis`、`blog-kafka`、`blog-outbox-relay`、`blog-transcode-worker` 均保持运行。
- **环境踩坑与修正**：
  1. 最初把演练目录放在 `/tmp`，Colima VM 无法 bind mount 宿主机文件（Loki/Alloy 挂载点被当成目录），改放到共享目录 `/Volumes/MySSD/work/.hw4-obs-drill` 解决。
  2. 并行 `docker compose build api outbox-relay transcode-worker mail-worker` 导致 Docker VM OOM（Go 编译被 `signal: killed`）；改为按 Dockerfile stage（`api`/`relay`/`worker`/`mail-worker`）串行 `docker build` 后有缓存且成功。
  3. API 指标与 Prometheus 初始都占用 `19091`，冲突导致 api 首次启动失败且只挂到默认网络；改 `PROMETHEUS_PORT=19095` 并 `--force-recreate api` 后，Prometheus 五个目标全部 `up`。
  4. Alloy 启动早于部分容器创建，初次只发现 relay；栈全部就绪后重启 Alloy，确认 `api`/`relay`/`transcode-worker`/`mail-worker` 四个 service 的 Loki 流都存在。
  5. 演练开始阶段曾出现 API 自身 `ApiLogSilence`（栈重建后尚未到首个 5 分钟 heartbeat），API heartbeat 日志进入 Loki 后自动解除；期间未改 API 配置或代码。

## 1. 任务 6.1：起栈与可观测基线

- 隔离栈启动并完成迁移后检查：
  - 四个服务 `/metrics` 均返回 200 且包含 `worker_*`/积压 gauge/Go/process/DB 指标。
  - Prometheus `GET /api/v1/targets`：`blog-api`、`relay`、`transcode-worker`、`mail-worker`、`kafka-exporter` 全部 `up`、无 lastError。
  - Loki `GET /loki/api/v1/label/service/values` 返回 `api`、`relay`、`transcode-worker`、`mail-worker`；日志带 `service`、`project="hw4obsdrill"`、`container="hw4obsdrill-*"`。
  - Grafana `GET /api/search?type=dash-db` 返回两块预置看板：`Blog API 总览`（`blog-api-overview`）与 `Blog Worker Pipeline`（`blog-worker-pipeline`）。
  - Alertmanager `/ready` 为 `OK`。

## 2. 任务 6.2：正常链路

1. `POST /api/v1/register` 注册演练用户（`drilluser1` / `drill1@example.com`，密码为演练随机假值，不记录）。
2. 结果：
   - 返回 `201`；Mailpit 收到主题 `验证你的邮箱`，收件人为演练邮箱，正文含验证链接（token 未打印、未写入记录）。
   - Prometheus：`worker_processed_total{job="relay",outcome="success"}` 从 `0→1`；`worker_processed_total{job="mail-worker",outcome="success"}` 从 `0→1`；`outbox_*` / `mail_deliveries_*` 积压为 `0`；`kafka_consumergroup_lag{consumergroup="mail-workers",topic="notification.email"}` 聚合为 `0`。
   - 结构化日志可查：
     - relay：`event=outbox_publish outcome=success outbox_id=... topic=notification.email`
     - mail-worker：`event=mail_sent outcome=success delivery_id=... event_type=register_verify attempt=1`
   - Loki 全量扫描原始测试邮箱命中 `0` 行；GORM INFO SQL 日志只有 SQL 文本与参数占位，无邮件正文/收件地址。

## 3. 任务 6.3：故障演练

### 3.1 积压 + WorkerDown + Kafka lag + Alertmanager 抑制

1. 保持 `mail-worker` 运行，向隔离库直接插入 101 条 `status='pending'`、`next_run_at=now()-3min` 的投递（不写 outbox，模拟消息未触发导致的后台积压）：
   - `mail_deliveries_due_count=101`、`mail_deliveries_pending_count=101`、`mail_deliveries_oldest_due_age_seconds≈216`。
   - `MailDeliveryBacklogStuck`（`due > 100`）在 Prometheus `firing`，Alertmanager 为 `active`。
2. 停止隔离 `mail-worker`（`docker stop hw4obsdrill-mail-worker`），再注入剩余 1000 条投递及 1101 条对应 outbox 行，并追加 1100 条指向不存在 delivery_id 的 outbox 行（验证重复消息 outcome）：
   - Prometheus `up{job="mail-worker"}==0` → `WorkerDown mail-worker firing`，Alertmanager `active`。
   - 注意：目标被抓取失败后其业务 series 变 stale，`MailDeliveryBacklogStuck` 随 Prometheus 规则转为非 firing，并非通过持久陈旧值误报；这符合“采样器挂掉时由 `WorkerDown` 兜底”的设计。
   - 为验证抑制规则，使用 Alertmanager `/api/v2/alerts` 推送一对 40 秒后过期的同 `service="mail-worker"` 合成告警（`WorkerDown` + `MailDeliveryBacklogStuck`）：`WorkerDown` 为 `active`，`MailDeliveryBacklogStuck` 为 `suppressed`，`inhibitedBy=["229e7914c4a5940d"]`；`amtool config show` 确认了相同配置。
   - Kafka lag：`notification.email` 三个分区中已提交 offset 的 p0 lag 增长到 `1465`（`>1000`）后 `KafkaConsumerLagHigh`（`service="kafka"`）在 Prometheus `firing`、Alertmanager `active`，确认 **不被 `WorkerDown` 抑制**。
3. **Kafka exporter 已知限制（演练发现）**：停止 worker 后首次把消息发到此前从未提交过 offset 的 p1/p2 时，`kafka_exporter` 对未提交 offset 分区返回 `lag=-1`，聚合值只统计已有提交 offset 的分区，导致 734 条 p2 消息未计入 `KafkaConsumerLagHigh`；让 worker 实际消费提交过 p1/p2 offset 后，三分区均能正常报告 lag。已在 `docs/runbook.md#kafkaconsumerlaghigh` 补充该限制与排查方法。
4. 重启 `mail-worker` 后恢复：
   - 处理 1101 条有效投递 + 1100 条重复消息：`outcome="success"` 累加 1101、`outcome="duplicate"` 累加 1100（重启后计数器从 0 开始）。
   - Mailpit 总数从 `9` 增至 `1110`（净增 1101 封投递），`mail_deliveries_pending_count/due_count/processing_count` 回到 `0`，`kafka_consumergroup_lag` 三分区回到 `0`。
   - `WorkerDown`、`MailDeliveryBacklogStuck`、`KafkaConsumerLagHigh` 均已 resolved（期间用于抑制验证的合成告警按 40 秒 `endsAt` 自动过期）。

### 3.2 SMTP 阻断：retry → DLQ

1. 用临时覆盖文件仅重建隔离 `mail-worker`，把 `SMTP_PORT` 指向未监听端口、`MAIL_RETRY_BACKOFF=1s,1s,1s`、`MAIL_SEND_TIMEOUT=1s`；插入 1 条 `login_alert` 投递与 outbox。
2. 结果：
   - 日志 3 次 `event=mail_failed outcome=retry attempt=1..3 backoff=1000000000`，第 4 次 `outcome=dlq attempt=4`；`reason="连接 SMTP ... connect: connection refused"` 经脱敏且不含邮箱/token/密码。
   - Prometheus `worker_processed_total{job="mail-worker",outcome="retry"}` 从 `0→3`，`outcome="dlq"` 从 `0→1`；数据库该投递 `status='failed', attempts=4`；`notification.email.dlq` 分区 0 的 end offset=`1`。
   - `WorkerDlqAdded mail-worker` 在 Prometheus/Alertmanager `firing/active`（`increase(...[10m]) > 0`，会随 10 分钟窗口滑出自然恢复）。
3. 用原隔离 Compose（不带临时覆盖）重建 `mail-worker`，确认 `SMTP_PORT=1025`、`MAIL_RETRY_BACKOFF` 恢复默认，目标重新 `up`；临时覆盖文件随后随演练目录清理。

## 4. 任务 6.4：并发、采样失败与生命周期

### 4.1 并发触发

- 并发（8 路）调用 `POST /api/v1/register` 注册 8 个不同的演练用户，全部返回 `201`（未触发 dev 限流 burst）。
- `mail-worker` 处理结果：`outcome="success"` 增加 `8`，数据库 `register_verify` 已发送记录由 1 增至 9；relay 直抓 `/metrics` 的 `worker_processed_total{outcome="success"}` 从 `2207→2215`；`worker_inflight` 在处理完成后回到 `0`。
- 多 worker 自身并发由各自 job/instance 区分（Prometheus 标签 `job`、`service`、`instance`），未产生跨服务串扰。

### 4.2 采样 SQL 失败/超时

- 对隔离库 `video_transcodes` 持有 `ACCESS EXCLUSIVE` 锁 20 秒，使 `transcode-worker` 的下一次 15 秒采样在 2 秒超时后失败：
  - `worker_backlog_sample_errors_total{scope="transcode"}` 从 `0→1`。
  - 五个 `transcode_jobs_*` gauge 全部变为 `NaN`；Prometheus 查询返回 `NaN`，比较规则 `> 120` 不匹配，未产生误报。
  - `worker_backlog_sample_timestamp_seconds{scope="transcode"}` 保留上次成功采样时间戳（失败不更新）。
  - 日志：`ERROR msg="积压采样失败" scope="transcode" err="查询转码任务积压: timeout: context deadline exceeded"`，worker 进程保持存活。
  - 锁持有时抓取 `/metrics` 延迟：容器内 `wget` 总耗时约 `0.050s`（含 `docker exec` 开销）；Prometheus `scrape_duration_seconds{job="transcode-worker"}` 为 `0.0023–0.0028s`，与基线 `0.004s` 同级，证明 scrape 不查库、不被慢 SQL 阻塞。
- 释放锁并重启 worker 后，`worker_backlog_sample_errors_total` 重置为 0、gauge 恢复为 0、采样时间戳更新。

### 4.3 生命周期（SIGTERM）

- `docker stop hw4obsdrill-transcode-worker` 完成耗时约 `0.278s`，容器退出码 `0`；日志出现：
  - `收到退出信号，停止拉取新任务`
  - `所有 worker 已退出`
- `docker start` 后日志出现 `指标服务启动 addr="[::]:9091"` 与 worker 启动日志；直接抓取 `/metrics` 可见 sampler 立即采样（`transcode_jobs_queued_count 0`、`worker_backlog_sample_timestamp_seconds` 更新）。
- API 回归：Prometheus 13 条告警规则名称齐全（原 API 三条 + worker/Kafka 十条），Grafana 两块看板都存在，`/healthz` 返回 `200`，`up{job="blog-api"}=1`。

## 5. 任务 6.5：数据量、标签与安全检查

### 5.1 多分区 lag 与积压 gauge

- 再次停止 `mail-worker`，注入 1350 条不同 partition_key 的 outbox（key `0..8` 各 150 条）并等待 relay 发布：
  - `kafka-get-offsets` 分区 end offset 增量：p0=`600`、p1=`300`、p2=`450`（三个分区均有消息）。
  - `kafka_exporter` 分区 lag：`p0=600, p1=300, p2=450`，`kafka_consumergroup_lag_sum=1350`；聚合 `>1000` 使 `KafkaConsumerLagHigh` 再次 `firing`。
  - 重启 `mail-worker` 后 1350 条全部按 `outcome="duplicate"` 处理完（无真实投递），三分区 lag 归 `0`，告警 resolved。
- 向隔离库插入 5500 条未来到期的未发布 outbox（`available_at=now()+1h`，`attempts=2`）：
  - `outbox_pending_count=5500`、`outbox_due_count=0`、`outbox_oldest_due_age_seconds=0`、`outbox_max_pending_attempts=2`；未到期积压不触发 `OutboxBacklogStuck`。
- `EXPLAIN (COSTS OFF)` 结果：
  - `notification_deliveries` 采样 SQL：`Index Only Scan using idx_notification_deliveries_claim` + `Index Only Scan using idx_notification_deliveries_stale`。
  - `video_transcodes` 采样 SQL：`Index Scan using idx_video_transcodes_status_updated` + `Index Only Scan using idx_video_transcodes_locked`。
  - `outbox` 采样 SQL：在约 9000 行（5500 未发布）规模下仍为 `Seq Scan on outbox`；由于采样聚合需要 `max(attempts)`，现有部分索引 `idx_outbox_pending(available_at,id)` 非覆盖索引，规划器选择顺序扫描。relay 拉取 SQL 使用 `Index Scan using idx_outbox_pending`（`available_at <= now()` 条件）。当前 outbox 为短队列，9k 行扫描耗时可接受；若未来长期积压再评估覆盖索引或只读库聚合，不在本变更改迁移。

### 5.2 指标标签与敏感扫描

- 对四个服务及 `kafka-exporter` 的 `/metrics` 抓取文本扫描测试邮箱、密码、R2/Grafana 假凭据、`delivery_id=`/`file_id=`/`user_id=`/`email=`/`token=`/`password=`/`secret=` 等模式：全部命中 `0`。
- worker 指标标签键去重后仅出现：`kind`、`le`、`outcome`、`quantile`、`scope`、`stage`、`version`（Prometheus 侧额外由抓取配置附加 `job`/`instance`/`service`）；没有按业务 ID/邮箱/话题内容生成的 series。
- Loki 扫描 `{service=~"api|relay|transcode-worker|mail-worker"}` 最近 1 小时日志：测试邮箱、演练密码、`drillfake`、Grafana 假密码等全部命中 `0`；四个 service 均有日志流，且均能查到 `heartbeat` 日志（api/relay/transcode-worker/mail-worker 分别为 9/11/11/8 条）。
- 静态检查：
  - `bash scripts/check-observability-config.sh`：通过（六观测服务与 profile、回环端口、exporter 网络/过滤/无宿主端口、worker 标签/网络/指标环境、Prometheus 目标、13 条告警与抑制、worker 看板、Alloy 通用标签规则、无明文凭据）。
  - `bash scripts/test-observability-config.sh`：14 个负例全部按预期非零退出，未改动工作区。

## 6. 清理

```bash
cd /Volumes/MySSD/work/.hw4-obs-drill
LOKI_PORT=13101 PROMETHEUS_PORT=19095 GRAFANA_PORT=13001 ALERTMANAGER_PORT=19093 \
GRAFANA_ADMIN_PASSWORD=<临时假值> R2_ACCOUNT_ID=drillfake R2_ACCESS_KEY_ID=drillfake \
R2_SECRET_ACCESS_KEY=<临时假值> R2_PRIVATE_BUCKET=drill-private \
R2_PUBLIC_BUCKET=drill-public R2_PUBLIC_BASE_URL=https://public.drill.invalid \
docker compose -p hw4obsdrill -f docker-compose.yml --profile observability down -v
docker rmi hw4obsdrill-api:latest hw4obsdrill-outbox-relay:latest \
  hw4obsdrill-transcode-worker:latest hw4obsdrill-mail-worker:latest
rm -rf /Volumes/MySSD/work/.hw4-obs-drill /tmp/hw4-drill-reg-*.json /tmp/h4drill-register.json
```

- 清理后确认：无 `hw4obsdrill` 容器、网络、卷、镜像；临时目录已删除；共享容器列表与清理前一致。
- 结论：worker/Kafka/邮件的正常链路、积压/宕机/DLQ 告警、抑制、恢复、并发、采样失败、SIGTERM 生命周期、数据量、敏感信息与静态配置检查均通过；已登记 2 条演练观察（Kafka exporter 未提交 offset 分区 `lag=-1` 的漏报限制，已补入 runbook；outbox 采样聚合在当前规模走 Seq Scan 的取舍）。
