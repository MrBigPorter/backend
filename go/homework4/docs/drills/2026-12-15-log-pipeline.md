# Kafka 日志缓冲隔离演练记录（2026-12-15）

> 对应变更 `add-log-pipeline` 任务 4.1–4.6。演练在独立 Compose 项目 `blog-log-pipeline` 中完成，未修改产品 Go 代码、共享根/观测 Compose、共享容器与卷。所有数字来自本次实际运行输出（`scripts/log-pipeline/run_drill.sh all`，退出码 0），诊断日志保留在被 `.gitignore` 忽略的 `tmp/log-pipeline/`。

## 0. 环境、隔离边界与镜像

- 宿主本机 macOS（Apple Silicon），Colima 4 CPU / 8 GiB：`Docker/Colima MemTotal=8307175424 bytes`（要求 ≥ `6442450944 bytes`）。
- 演练只使用独立项目网络 `blog-log-pipeline-net`、独立卷 `log_pipeline_*` 与回环端口：

  | 服务 | 宿主端口 |
  |---|---|
  | Kafka | `127.0.0.1:29092` |
  | Loki | `127.0.0.1:13100` |
  | Grafana | `127.0.0.1:13000` |

  Vector shipper/consumer、生成器、未带标签的噪声容器均不发布宿主端口；仅 `vector-shipper` 只读挂载 Docker socket。
- 固定镜像与 digest：

  | 镜像 | digest |
  |---|---|
  | `timberio/vector:0.64.0-debian` | `sha256:7082f74b3b403057f75fdde4233a61e91c665b3c94106cd1792b86c2a5042a63` |
  | `apache/kafka:3.9.1` | `sha256:4ceccc577f03f51f6af8dbfda55194d0d892f4fa7913ffbded567ce3895622ed` |
  | `grafana/loki:3.3.2` | `sha256:8af2de1abbdd7aa92b27c9bcc96f0f4140c9096b507c77921ffddf1c6ad6c48f` |
  | `grafana/grafana:11.4.0` | `sha256:d8ea37798ccc41061a62ab080f2676dda6bf7815558499f901bdb0f533a456fb` |
  | `python:3.12-alpine3.22` | `sha256:a190708a2dec1bd18b1decb539f8e8f5407abaa9bf39cacda583f7f8c11db322` |

- 生成器只向 stdout 输出模拟应用 JSON/控制样本，不带共享 `blog_logs` 标签；不生成、不记录任何真实密码、token、邮箱或敏感正文。Grafana 管理员密码只从本地环境变量注入演练栈，本记录不保存凭据值。
- **演练前环境操作（已获明确同意）**：本机 Lima hostagent 每 10s 可能把 Colima guest 时钟硬跳回 host 时间；为排除该环境时钟故障，演练前在 Colima VM 内临时执行 `colima ssh -- sudo systemctl stop systemd-timesyncd`，演练结束后执行 `colima ssh -- sudo systemctl start systemd-timesyncd` 并确认 `active`、`System clock synchronized: yes`、`NTP service: active`。演练脚本本身不会停止或启动该服务。

## 1. D0 前置、启动与基线

- 静态与离线验证全部通过：
  - `bash scripts/check-log-pipeline-config.sh`：通过（项目/网络/卷/回环端口/固定镜像/标签/Vector/Kafka/Loki/Grafana/凭据，含 `dedupe` transform 检查）。
  - `bash scripts/test-log-pipeline-config.sh`：17 个负例全部按预期非零退出且未改动工作区，包含 `missing_dedupe`（去重字段不全被拒绝）。
  - 生成器脚本测试 5 个通过；校验脚本离线自测 4 个通过。
- 隔离栈 `kafka-init` 创建并校验 topic：

  ```text
  Topic: app-logs  TopicId: X20Ni93SSAiizZVbwBlnhA  PartitionCount: 3  ReplicationFactor: 1
  Configs: min.insync.replicas=1,cleanup.policy=delete,segment.bytes=134217728,retention.ms=3600000,retention.bytes=1073741824
  Partition: 0/1/2  Leader: 1  Replicas: 1  Isr: 1
  ```

- 启动后资源快照（`docker stats`，非连续峰值采样）：Kafka `291.7MiB / 1.5GiB`，Loki `29.46MiB / 1GiB`，Grafana `58.8MiB / 512MiB`，Vector shipper `37.9MiB / 256MiB`，Vector consumer `36.94MiB / 256MiB`。清理前快照中观察到本轮最高值：Kafka `331MiB`、Loki `118.8MiB`、consumer `103.3MiB`、shipper `36.3MiB`、Grafana `52.23MiB`。
- 共享容器与共享卷基线（`shared-containers.before` 35 行、`shared-volumes.before` 71 行）全程只读记录；D5 清理后逐行 `diff` 为空。

## 2. D1 夹具、过滤与保序

- 固定夹具 manifest `expected_total=15`（6 个请求 + 11 个控制样本），topic 中实际 `records=16`（生成器 stderr 摘要本身作为一行容器日志也被管道收集，如 README 约定），`matched_lines=9 requests=6 controls=11 duplicates=0 partitions=2`；Loki 对应 `entries=16 matched_lines=9 requests=6 duplicates=0 controls=11`。
- 并发批次 `d1-batch`：manifest `expected_total=240`（60 请求 × 4 行）。Kafka 侧 `records=257 matched_lines=240 requests=60 controls=0 duplicates=0 partitions=3 batch_actual=240`（包含此前夹具 16 条和批次摘要 1 条）；Loki 侧 `entries=257 matched_lines=240 requests=60 duplicates=0 controls=0`。
- 校验结果：`trace-123` 的 `seq` 完整有序；同一 `request_id` 只落一个分区；3 个分区均有分布；非 JSON/畸形/缺失或非法 `request_id` 等控制样本全部保留且无非法 key；无标签噪声哨兵未进入 Kafka/Loki。

## 3. D2 缓冲、故障与恢复

| 场景 | 操作 | 实际结果 |
|---|---|---|
| 消费者积压 | 停 `vector-consumer`，生成 5,000 请求 × 4 行 = 20,000 条，观察 `kafka-consumer-groups` lag 后恢复 | `D2 backlog lag(before resume)=20001`；恢复后 Loki `entries=20258 matched_lines=20000 requests=5000 duplicates=0 controls=0` |
| Loki 停机 | 停 Loki 时发送 20 请求 × 4 行，检查 lag 后恢复 Loki | `D2 loki-down lag=81 expected>=80`；恢复后 Loki `entries=20339 matched_lines=80 requests=20 duplicates=0 controls=0`，offset 未越过未写记录 |
| 消费者 `kill -9` | 发送 1,000 请求 × 4 行期间强杀并重启消费者 | Loki `entries=24340 matched_lines=4000 requests=1000 duplicates=0 controls=0`；无丢失，实测重复 0（至少一次语义仍允许极端窗口重复） |
| shipper 磁盘缓冲 | 停 Kafka，生成 10 请求 × 2 行，`kill -9` shipper 后重启，再恢复 Kafka | Kafka `records=24361 matched_lines=20 requests=10 controls=0 duplicates=0 partitions=3`；Loki `entries=24361 matched_lines=20 requests=10 duplicates=0 controls=0` |
| 停机窗口边界 | 停 shipper 期间生成 2 条 `d2-shipper-gap` | 恢复后确认未补采（`d2-shipper-gap.txt` 记录缺失），符合 `docker_logs` 无 checkpoint 的已知边界 |

## 4. D3 `acks=0/1/all` 对比

固定 20,000 条/轮（5,000 请求 × 4 行），每轮独立 `batch_id`，实际进入 topic 条数与墙钟耗时见 `tmp/log-pipeline/state/d3-throughput.tsv`：

| acks | 轮次耗时（秒）/ records/s | 中位数 records/s | 3 轮合计 expected/actual/lost |
|---|---|---|---|
| `0` | 2.278 / 8779.6；3.155 / 6339.1；3.226 / 6199.6 | 6339.1 | 60000 / 60000 / 0 |
| `1` | 3.200 / 6250.0；3.300 / 6060.6；3.224 / 6203.5 | 6203.5 | 60000 / 60000 / 0 |
| `all` | 3.176 / 6297.2；3.202 / 6246.1；3.216 / 6218.9 | 6246.1 | 60000 / 60000 / 0 |

每轮 `verify_kafka_order.py --allow-duplicates --batch-total` 退出码均为 0，无丢失。

Broker 非优雅停机（等待约一半批次入 topic 后 `docker compose kill kafka`，让剩余日志进入 shipper 磁盘缓冲，再重启 Kafka 并等待追平）：

```text
acks	expected	actual	verifier_rc
0	20000	20000	0
1	20000	20000	0
all	20000	20000	0
```

结论边界：本轮是单 broker、RF=1、`min.insync.replicas=1`，`acks=all` 没有第二副本可等待，因此只证明在本机负载和该 broker 停机窗口下三者均未丢失、吞吐处于同一量级（约 6.2k–6.3k records/s，首轮 `acks=0` 略高），**不能**据此宣称验证了多副本高可用或生产容量结论。

## 5. D4 Loki/Grafana 查询与标签

- Grafana 仅预置唯一数据源：`Loki loki http://loki:3100 True`。
- 通过 Grafana 数据源代理执行 `{job="blog"} | json | request_id="trace-123"`：`Grafana trace query OK: seqs= [1, 2, 3, 4]`；每条日志含 `level`、`msg`、`component`、`time` 字段。Loki 毫秒时间戳截断时用应用微秒 `time` 还原顺序。
- 同一查询窗口内 Loki `verify_loki_batch.py` 结果：`entries=97245 matched_lines=9 requests=6 duplicates=0 controls=11`。
- Loki labels API 返回 `["job","service"]`，无 `request_id`/`user_id` 等高低基数标签或内部 shard 标签。

## 6. D5 保留、持久与清理

- `kafka-topics.sh --describe` 复核 `PartitionCount: 3`、`ReplicationFactor: 1`、`retention.ms=3600000`、`retention.bytes=1073741824`、`segment.bytes=134217728`、`min.insync.replicas=1`、`cleanup.policy=delete`。
- `docker compose stop kafka loki` 后 `start`：Kafka total offsets `before=264373 after=264373`；Loki 持久查询 `entries=244268 matched_lines=9 requests=6 duplicates=0 controls=11`。
- 短 TTL 过期验证：临时把 `KAFKA_RETENTION_CHECK_INTERVAL_MS=5000` 重建 Kafka，在临时 topic `app-logs-expiry` 设置 `retention.ms=6000`/`segment.ms=2000` 写入标记后轮询：`D5 short TTL expiry OK: marker expired after 23s (earliest_offset=1) and topic deleted`；随后还原默认 Kafka 配置。
- 显式清理：`docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml --env-file deploy/log-pipeline/.env.example --profile noise down -v --remove-orphans` 删除全部项目容器、6 个 `log_pipeline_*` 卷与 `blog-log-pipeline-net`；复查无项目残留。共享容器/卷基线与清理后 `diff` 为空（35/71 行一致）。未执行任何全局 prune。

## 7. 演练中发现问题与处理记录

1. **Loki 内部 `__stream_shard__` 标签**：高流量后 Loki 3.3 自动给流加内部标签，导致 labels 白名单失败。已在 `loki.yml` 设置 `limits_config.shard_streams.enabled: false`，静态检查/负例与文档同步。
2. **同一毫秒内 trace 顺序**：Loki 毫秒时间戳无法区分同一毫秒的多条日志，`seq` 顺序曾出现 `[1,3,4,2]`。校验脚本改为按 `(ts_ns, 应用 time 微秒)` 排序并要求字段完整，离线自测覆盖。
3. **D5 短 TTL 与匿名卷残留**：过期轮询改为以 `earliest_offset` 判定最多 60s；容器镜像声明目录用 tmpfs 覆盖避免匿名卷，静态检查与清理核对同步更新。
4. **生成器异步释放与限速**：`docker compose run --rm` 曾可能在 Vector 读完容器末行前移除容器。生成器增加 `RELEASE_PATH`/`RELEASE_TIMEOUT_SECONDS`、`RATE_LINES_PER_SEC=20000` 与 stderr 摘要，脚本按 `expected+1` 等待流尾；同步补充 5 个生成器测试。
5. **Lima/Colima 时钟回退导致 0.1s 日志块丢失**：D3 曾间歇少约 2080 条。定位为 Lima hostagent 检测 guest-host 漂移 >100ms 时硬跳 guest 时钟，macOS host 与 NTP 偏差约 +113ms 导致周期性回退约 100–125ms；Docker json-file 时间戳非单调，Vector `docker_logs` 静默丢弃早于上一条的记录。经用户明确同意临时停止 Colima VM 内 `systemd-timesyncd` 后复跑通过，演练结束已恢复并确认 NTP 同步；限制写入 README/design，作为采集源时钟异常不纳入管道不丢承诺。
6. **Vector `docker_logs` 容器退出重复末行**：D1 曾出现 `control-unknown-service` 的 `seq` 为 `[1,1]`。原始 `docker logs -f` 无重复，独立探测确认 Vector 0.64.0 `docker_logs` 在容器停止监听时重复上报最后一行，字段（含纳秒 `timestamp`）完全相同。已在四份 shipper 配置的 `docker_logs` 与 `parse` 之间增加 `dedupe` transform（`fields.match: [container_id, stream, message, timestamp]`、`cache.num_events: 10000`、`max_age_ms: 60000`），静态检查与 `missing_dedupe` 负例覆盖；复跑 D1–D3 均 `duplicates=0`。

## 8. 已知边界与非目标

- 至少一次语义：Loki 确认后才提交 Kafka offset，崩溃/超时窗口仍可能重复写同一条日志；本次 D2 实测重复 0，不构成“绝不重复”承诺。
- `docker_logs` 0.64.0 不支持 source acknowledgements 且无 checkpoint：shipper 停机窗口的新日志不补采（D2 `d2-shipper-gap` 已验证缺失）；时间戳回退时丢弃较早记录；退出重复由 shipper `dedupe` 抑制，不替代下游幂等。
- 单节点 Kafka/RF=1/`min.insync.replicas=1`：`acks=all` 与 `acks=1` 在本环境没有多副本持久性差异，仅在本次负载与故障窗口内比较；未验证多 broker、跨机房、长期归档、日志加密脱敏流水线或生产容量。
- 本次未修改 Go 产品代码、共享根/观测 Compose 与共享资源，未执行提交/归档；后续按用户确认处理。

## 9. 复现命令

```bash
cd /Volumes/MySSD/work/study/backend/go/homework4
make log-pipeline-config
bash scripts/test-log-pipeline-config.sh
make log-pipeline-test-scripts
bash scripts/log-pipeline/run_drill.sh all
# 如需独立复跑 D5 清理（仅在演练栈存在时）：
docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml \
  --env-file deploy/log-pipeline/.env.example --profile noise down -v --remove-orphans
```
