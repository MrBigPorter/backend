# 隔离日志缓冲演练栈（Kafka → Vector → Loki）

本目录只用于本机隔离演练 `add-log-pipeline`，证明：

`应用/生成器 stdout → Docker 日志 → Vector shipper → Kafka app-logs（key=request_id）→ Vector consumer → Loki → Grafana`

演练不修改产品 Go 代码、共享根 `docker-compose.yml`、`deploy/observability`、共享容器或共享卷。应用仍然只写 stdout，不在应用内引入 Kafka producer。

## 拓扑与配置

- Compose 项目：`blog-log-pipeline`（独立网络 `blog-log-pipeline-net`，独立卷 `log_pipeline_*`，与根项目/观测栈无 `include` 或共享资源）。
- 宿主端口只绑定 `127.0.0.1`，默认：
  - Kafka `29092`
  - Loki `13100`
  - Grafana `13000`
  - Vector shipper/consumer、生成器、噪声容器不发布宿主端口。
- 日志源：
  - `log-generator` 带 `log_pipeline=drill` 标签，只向 stdout 打印单行 JSON/控制样本。生成器支持 `HOLD_SECONDS` 固定保活，或 `RELEASE_PATH`/`RELEASE_TIMEOUT_SECONDS` 异步释放文件（启动时删除旧 release，写完 manifest 后在 stderr 输出一行摘要并等待 release 文件，脚本确认 topic 条数后再 touch 释放）；`RATE_LINES_PER_SEC`（演练默认 20000）按总行数节奏输出，便于固定窗口测量。这样 `docker compose run --rm` 容器不会在 Vector `docker_logs` 读完最后几行前被移除。注意 stderr 摘要本身也是一行容器日志，会被 shipper 包装为带 `parse_error` 的 JSON 进入 topic，因此异步批次的 topic 目标是 `expected + 1`（如 20,000 条批次等待 20,001 条作为流尾标记）。
  - `unlabeled-noise` 位于 `noise` profile，**不带**演练标签，只输出哨兵用于负例验证。
  - 两者都不带共享 `blog_logs` 标签，避免被现有 Alloy 误采。
- Vector 0.64.0 两段配置：
  - `vector-shipper.yaml`（及仅 `acks` 不同的 `.acks-0.yaml` / `.acks-1.yaml` / `.acks-all.yaml`）：`docker_logs` 按 `include_labels: ["log_pipeline=drill"]` 过滤并排除自身与噪声容器；先经 `dedupe` transform 按原始事件全字段（`container_id`/`stream`/`message`/`timestamp`）抑制容器退出时 Vector `docker_logs` 重复上报的最后一行（实测每个容器停止会重复末行一次，60s/10000 事件窗口内精确去重），再解析 JSON，畸形/非 JSON 包装为带 `parse_error` 的 JSON 不丢；合法 `request_id` 作为 Kafka key（`^[A-Za-z0-9._-]{1,64}$`），缺失/非法不设 key；Kafka sink 写入 `app-logs`，开启 `acknowledgements.enabled: true` 与有界磁盘 buffer（`max_size: 268435488`，`when_full: block`）。
  - `vector-consumer.yaml`：固定消费组 `blog-log-pipeline` 读取 `app-logs`；Kafka source 清空 `key_field/topic_key/partition_key/offset_key/headers_key`，VRL 删除 `.source_type`；Loki sink 使用基地址 `http://loki:3100`，开启 `acknowledgements.enabled: true`，保证 **Loki 接受写入后才提交 Kafka offset**（至少一次语义）；`remove_label_fields: true` 把标签字段从正文移除，正文仍保留业务 JSON 字段；Loki 只加低基数标签 `job="blog"` 和经白名单校验的 `service`（`api`/`worker`/`synthetic`/`unknown`）。
- Kafka：单节点 KRaft `apache/kafka:3.9.1`，`KAFKA_HEAP_OPTS="-Xmx512m -Xms256m"`；compose 用 tmpfs 覆盖镜像声明的 `/etc/kafka/secrets`、`/mnt/shared/config`（`kafka-init` 另加 `/var/lib/kafka/data`），避免 Docker 创建匿名卷残留；`kafka-init.sh` 幂等创建并校验 topic `app-logs`：
  - `partitions=3`、`replication-factor=1`、`min.insync.replicas=1`
  - `retention.ms=3600000`（1h）、`retention.bytes=1073741824`（每分区 1GB）、`segment.bytes=134217728`、`cleanup.policy=delete`
- Loki：`grafana/loki:3.3.2`，filesystem + tsdb，保留 24h；`limits_config.discover_service_name: []` 关闭 Loki 3.3 自动发现 `service_name` 标签，`limits_config.shard_streams.enabled: false` 关闭自动 stream sharding，避免 Loki 追加内部标签 `__stream_shard__`，保持 labels 仅 `job`/`service`。
- Grafana：`grafana/grafana:11.4.0`，只 provision 唯一 Loki 数据源 `uid: loki`、`url: http://loki:3100`；管理员密码只从环境变量 `GRAFANA_ADMIN_PASSWORD` 读取，仓库仅有标注的本地假值。

### 固定镜像版本与 digest（2026-12-15 本机实测）

| 镜像 | digest |
|---|---|
| `timberio/vector:0.64.0-debian` | `sha256:7082f74b3b403057f75fdde4233a61e91c665b3c94106cd1792b86c2a5042a63`（运行输出 `vector 0.64.0`，revision `04f8806 2026-12-14`） |
| `apache/kafka:3.9.1` | `sha256:4ceccc577f03f51f6af8dbfda55194d0d892f4fa7913ffbded567ce3895622ed` |
| `grafana/loki:3.3.2` | `sha256:8af2de1abbdd7aa92b27c9bcc96f0f4140c9096b507c77921ffddf1c6ad6c48f` |
| `grafana/grafana:11.4.0` | `sha256:d8ea37798ccc41061a62ab080f2676dda6bf7815558499f901bdb0f533a456fb` |
| `python:3.12-alpine3.22` | `sha256:a190708a2dec1bd18b1decb539f8e8f5407abaa9bf39cacda583f7f8c11db322`（`Python 3.12.13`） |

向量配置字段已在固定镜像上实测：`acks` 使用 `librdkafka_options.acks`（字符串 `"0"`/`"1"`/`"all"`）并显式 `enable.idempotence: "false"`；Loki sink endpoint 必须是基地址（填完整 `/loki/api/v1/push` 会 404 且不提交 offset）；Kafka source + Loki sink 的端到端 ack 在 0.64.0 可用；`docker_logs` 源不支持端到端 ack（`vector validate` 会给出 warning），且没有持久 source checkpoint。

## 前置检查

- Docker 与 Compose（实测 Compose 5.3.1）。
- Docker/Colima 内存 **至少 6 GiB**（`docker info --format '{{.MemTotal}}'` ≥ `6442450944`）。`run_drill.sh d0` 会检查，不足时直接失败并提示先调整 Colima 内存，**不会自动修改全局 Colima 配置**。
- 本机 Python 3（静态校验使用 PyYAML）、`curl`。
- 默认宿主端口 `29092`/`13100`/`13000` 空闲；如修改端口，复制 `.env.example` 为 `.env` 调整回环端口（不得改绑公网地址）。
- **Colima/Lima 时钟稳定前置条件（本机实测问题）**：Lima hostagent 每 10s 检查 guest 与 host 时钟漂移，超过 100ms 会把 guest 时钟硬跳到 host 时间（可能回退约 100–125ms）。macOS host 与 NTP 有约 +113ms 偏差时，guest 内 `systemd-timesyncd` 跟 NTP 走，hostagent 周期性把 guest 往回跳；Docker json-file 里相邻日志时间戳出现回退，Vector 0.64.0 `docker_logs` 会丢弃时间戳早于上一条的记录，表现为约 0.1s 连续日志块丢失（D3 吞吐校验会失败）。演练前确认时钟稳定：可查看 `/Users/porter/.colima/_lima/colima/ha.stderr.log` 是否频繁出现 `guest clock adjusted`；需要时由操作者**明确同意后临时**在 Colima VM 内停止 `systemd-timesyncd`（`colima ssh -- sudo systemctl stop systemd-timesyncd`，演练结束用 `start` 恢复；该操作影响共享 VM 内所有容器，演练脚本不会自动执行），或换到不会发生 host-guest 时间跳变的 Docker 环境。该时间回退属于采集源时钟异常，不写入“不丢”承诺。
- 运行静态校验（不启动容器）：

```bash
make log-pipeline-config
make log-pipeline-test-config
make log-pipeline-test-scripts
```

## 启动与停止

演练脚本按阶段检查并启动；手工启动示例（所有命令都显式限定项目 `blog-log-pipeline` 与本目录 compose）：

```bash
cd /Volumes/MySSD/work/study/backend/go/homework4

docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml \
  --env-file deploy/log-pipeline/.env.example up -d kafka loki grafana

docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml \
  --env-file deploy/log-pipeline/.env.example run --rm --no-deps kafka-init

docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml \
  --env-file deploy/log-pipeline/.env.example up -d vector-shipper vector-consumer

docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml ps
```

停止但保留数据卷：

```bash
docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml stop
```

## 演练命令（D0–D5）

```bash
# 静态校验 + 前置检查 + 隔离栈启动（要求 Colima >= 6GB、项目资源干净）
bash scripts/log-pipeline/run_drill.sh d0

# D1 夹具、无标签噪声负例、控制样本、分区与请求内保序
bash scripts/log-pipeline/run_drill.sh d1

# D2 消费者停机积压 20,000 条、停 Loki、kill -9 消费者、shipper 磁盘缓冲与停机不补采边界
bash scripts/log-pipeline/run_drill.sh d2

# D3 acks=0/1/all 固定 20,000 条 × 3 轮吞吐 + broker kill 丢失对比
bash scripts/log-pipeline/run_drill.sh d3

# D4 Grafana/Loki 查询 trace-123、labels 白名单
bash scripts/log-pipeline/run_drill.sh d4

# D5 保留参数、stop/start 持久、短 TTL 过期、显式清理与共享资源基线核对
bash scripts/log-pipeline/run_drill.sh d5

# 全流程
bash scripts/log-pipeline/run_drill.sh all
# 或 make log-pipeline-drill STAGE=d1 / make log-pipeline-drill
```

约定：

- `d0` 要求项目资源干净；若上次演练失败留下资源，先按下方“显式清理”命令清理后重跑。不会自动清理共享资源。
- 任一阶段失败立即非零退出，不自动清理现场；诊断日志和 state 保存在 `tmp/log-pipeline/logs/` 与 `tmp/log-pipeline/state/`（已被 `.gitignore` 忽略）。
- 脚本只操作项目 `blog-log-pipeline`；不会启动、停止或改动根项目/观测栈/共享容器与卷。
- `d0` 会记录共享容器/卷基线，`d5` 清理后再次比对，任何共享资源变化都会失败。

### 切换 acks

默认 `VECTOR_SHIPPER_CONFIG=vector-shipper.acks-all.yaml`。手动切换示例：

```bash
VECTOR_SHIPPER_CONFIG=vector-shipper.acks-0.yaml \
  docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml \
  --env-file deploy/log-pipeline/.env.example up -d --force-recreate --no-deps vector-shipper
```

可用变体：`vector-shipper.acks-0.yaml`、`vector-shipper.acks-1.yaml`、`vector-shipper.acks-all.yaml`；三份除 `sinks.kafka.librdkafka_options.acks` 外完全一致，由 `scripts/check-log-pipeline-config.sh` 断言。

## 显式清理与禁止事项

清理只允许针对本项目的显式命令（删除项目容器、网络与自有卷）：

```bash
docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml \
  --profile noise down -v --remove-orphans
```

禁止：

- `docker system prune` / `docker volume prune` 等全局清理命令。
- 对根 `docker-compose.yml` 或 `deploy/observability` 执行 `down -v` 或删除共享容器/卷（如 `blog-db`、`blog-redis`、`blog-kafka`、`blog-outbox-relay`、`blog-transcode-worker`、`infra-*`、`lesson12-*`、`homework4_*` 等）。
- 将宿主端口绑定到 `0.0.0.0`/公网地址；把 `request_id`、用户标识、正文等高基数字段加到 Loki labels。
- 在仓库或报告中写入真实 SMTP/Grafana 密码、token 或敏感日志；`.env` 仅本地使用且不入库。

## 语义与失败边界（必须如实理解）

- **至少一次**：Kafka source + Loki sink 开启端到端 acknowledgements，Loki 确认后才提交 offset；消费者崩溃（`kill -9`）或 Loki 写成功但 offset 未提交时，重启可能重复写同一条日志，不丢但可能重复，本演练不做 Loki 去重。D2 记录重复条数与上界。
- **同一请求同分区、请求内有序**：合法 `request_id` 作为 Kafka key，同一 key 落同一分区且分区内按生产顺序消费；不承诺跨请求/跨分区全局顺序。
- **`docker_logs` 没有 checkpoint、不处理时间戳回退**：Vector 0.64.0 `docker_logs` 源不支持 source acknowledgements，重启从当前时刻开始采集已运行容器；**shipper 停止期间产生的新日志不会被补采**（D2 用 `d2-shipper-gap` 验证缺失并记录为边界）。同时它按事件时间戳递增处理，Docker 日志时间戳倒退时（例如 Lima/Colima guest 时钟被 hostagent 往回硬跳）会静默丢弃直到时间追上；演练需满足上述时钟稳定前置条件，该环境故障如实记录在报告，不算作管道已覆盖能力。另实测 `docker_logs` 在容器退出/停止监听时会重复上报最后一行一次；shipper 在解析前用 `dedupe` 按 `container_id`/`stream`/`message`/`timestamp` 精确匹配并在 60s/10000 事件缓存窗口内抑制该重复（不同事件时间戳不同，不会误删真实日志），该去重只覆盖此源退出重复，不承诺替代消费者重放的幂等去重。生成器突发输出后默认 `HOLD_SECONDS=10` 保活容器，或使用 `RELEASE_PATH` 等脚本确认 topic 条数后再释放；D1/D2/D3 用异步 release 避免 `docker compose run --rm` 在 Vector 读完 Docker 日志流前移除容器。这属于采集端的进程生命周期边界，不代表应用应缩短容器存活时间。磁盘 buffer 只保证已经进入 shipper、尚未成功写入 Kafka 的事件在 Kafka 停机或 shipper `kill -9` 后不丢（上限 `max_size=268435488` 字节，满时阻塞）。
- **单节点 Kafka**：单 broker、RF=1、`min.insync.replicas=1`。`acks=all` 与 `acks=1` 在副本持久性上近似（没有第二副本），只能比较确认语义、吞吐与 broker 停机时的缓冲/丢失去向，不能宣称验证了多副本高可用。
- **保留与磁盘**：`retention.bytes` 是每分区上限，3 分区最坏约 3GB 加活跃段；topic `retention.ms=3600000`；Loki 保留 24h。Kafka broker 的 `log.retention.check.interval.ms` 不能动态修改，短 TTL 演练通过环境变量 `KAFKA_RETENTION_CHECK_INTERVAL_MS` 重启 broker 并在临时 topic 验证后还原默认配置。
- **Loki 标签**：`limits_config.discover_service_name: []` 必须保留，否则 Loki 3.3 会自动生成 `service_name` 标签；`limits_config.shard_streams.enabled: false` 必须保留，否则高流量后 Loki 会为流追加内部标签 `__stream_shard__`（低基数 0/1/2，但会让 labels 白名单失败）；只允许 `job="blog"` 与白名单 `service`。
- **范围非目标**：不修改产品代码/共享 Compose/现有观测栈；不验证多 broker/多副本、跨机房、长期归档、日志加密脱敏流水线或生产容量结论。

演练报告见 [`docs/drills/2026-12-15-log-pipeline.md`](../../docs/drills/2026-12-15-log-pipeline.md)（真实运行输出与失败处理记录，不预填数字）。
