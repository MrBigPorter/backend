# Design

## Context

现有共享日志链路是 `应用/worker stdout → Docker 日志（json-file）→ Alloy（Docker API）→ Loki → Grafana`，没有缓冲队列；`deploy/observability/` 与根/deploy Compose 已由迭代 6 与 6d 固化，不能为演练改动。本机为 M3 16GB、Colima 默认 4GB 内存、可用磁盘约 31GB；演练前需确认 Colima 至少 6GB 内存、所需回环端口空闲。动机与范围见 `proposal.md`，行为契约见 `specs/log-buffering/spec.md`。

## Goals / Non-Goals

**Goals:**

- 在本机独立 Compose 项目中跑通 `日志源 stdout → Vector(shipper) → Kafka → Vector(consumer) → Loki → Grafana`，验证分区保序、积压恢复、`acks` 取舍与请求链查询。
- 演练过程可脚本化、期望结果可计算（manifest）、结果如实写入报告；不与共享栈共享任何容器、网络、卷或标签。
- 明确所有失败边界与交付语义（至少一次、允许崩溃重复、不承诺跨请求顺序、单节点 `acks=all` 局限）。

**Non-Goals:**

- 不修改 Go 应用/worker、不引入应用侧 Kafka producer、不接入真实 API + DB 作为验收前提。
- 不改共享观测 Compose/Alloy/Prometheus/Alertmanager/看板；不验证多 broker/多副本、生产级性能、跨机房、加密脱敏流水线或长期归档。
- 不把演练栈作为生产部署默认，不新增数据库迁移或业务接口。

## Decisions

### 1. 独立演练栈与资源边界

目录 `deploy/log-pipeline/`，Compose `name: blog-log-pipeline`，与根 `docker-compose.yml` 和 `deploy/observability/compose.observability.yml` 无 include/extends/network/volume 关系。

| 组件 | 镜像/版本策略 | 作用 | 端口/资源 |
|---|---|---|---|
| `kafka` | `apache/kafka:3.9.1`（固定） | 单节点 KRaft broker+controller | 仅回环 `127.0.0.1:${KAFKA_PORT:-29092}:29092`；`KAFKA_HEAP_OPTS=-Xmx512m -Xms256m`；`mem_limit` 约 1.5g |
| `kafka-init` | 同 Kafka 镜像，一次性 | 幂等创建/校验 `app-logs` topic | 无端口；约 256m |
| `vector-shipper` | 官方 Vector 固定 tag，实施时用 manifest 核实并写入 README/报告 | Docker 日志 → Kafka | 无宿主端口；仅挂只读 Docker socket；约 256m |
| `vector-consumer` | 同 Vector 固定 tag | Kafka → Loki，确认后提交 offset | 无宿主端口；约 256m |
| `loki` | `grafana/loki:3.3.2` | 单机文件存储（tsdb） | 仅回环 `127.0.0.1:${LOKI_PORT:-13100}:3100`；约 1g |
| `grafana` | `grafana/grafana:11.4.0` | 预置 Loki 数据源查询 | 仅回环 `127.0.0.1:${GRAFANA_PORT:-13000}:3000`；约 512m |
| `log-generator` | Python 轻量镜像固定 tag | 模拟应用 stdout 日志源（一次性/可重复执行） | 无端口；带 `log_pipeline=drill` 标签；约 128m |
| `unlabeled-noise`（负例，profile/一次性） | 复用轻量镜像 | 输出哨兵日志但不带标签，验证不被采集 | 无端口；不进入 Kafka/Loki |

- 内存上限是上限不是实际占用；实施时记录 `docker stats` 实际值与整套峰值，目标 2.5–3GB；若启动前 Colima 内存 <6GB 或端口被占用，任务失败并提示，不自动修改全局 Colima 配置。
- 所有宿主端口通过 `deploy/log-pipeline/.env.example` 的变量覆盖且默认回环；Grafana 管理员密码只从环境变量读取，本地演练使用明确标注的临时假值，不写真实密码。
- 清理命令固定为 `docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml down -v --remove-orphans`；演练前后记录共享容器/卷列表对照，禁止 `docker system prune` 与根 compose `down -v`。
- 不 `include` 共享观测栈的原因：避免改动已归档规格、网络/卷命名冲突、共享 Alloy 误采和非预期资源占用；另外维持「演练结束整个项目清卷」的安全边界。

### 2. 日志源与生成器契约

- `deploy/log-pipeline/generator/generate_logs.py` 运行在 `python` 容器，只写 stdout（stderr 仅可用于启动摘要，避免污染日志流），不连接 Kafka/Loki/DB。
- 每条合法日志为单行 JSON，字段与 `log/slog` JSON 同构：`time`（RFC3339Nano）、`level`、`msg`、`component`、`request_id`、`seq`、`batch_id`、`service` 等；`service` 使用固定白名单（如 `api`），Web 可生成固定夹具 `trace-123` 的 4 行有序请求链（如 `http_request`、`service`、`repo`、`response`）及控制样本：
  - 非 JSON 字符串与截断/畸形 JSON；
  - 缺失 `request_id`、空字符串、超过 64 字符、含空格/控制字符的非法 `request_id`；
  - 未知字段、Unicode 内容、约 8KB 长行（不超过合理日志行上限）。
- 批量模式环境变量/参数：`MODE=fixture|batch`、`BATCH_ID`、`REQUESTS`、`LINES_PER_REQUEST`、`CONCURRENCY`、`MANIFEST_PATH`；生命周期控制：`HOLD_SECONDS`（默认 10）、`RELEASE_PATH`/`RELEASE_TIMEOUT_SECONDS`（启动时删除旧 release 标记，写完 manifest 后等待 release 文件，超时退出码 3）、`RATE_LINES_PER_SEC`（按总行数与单调时钟限速；0 不限速）。每个请求的 `seq` 从 1 到 `LINES_PER_REQUEST` 顺序写出；多个线程/协程并发输出不同请求，stdout 写入用锁保证单行原子；每个请求 ID 形如 `drill-<batch_id>-<序号>`，生成器结束时写出 JSON manifest（`batch_id`、`expected_total`、每条请求的完整 ID 与 `seq` 列表、控制样本计数；写入挂载的临时卷，不提交仓库）。完成摘要写 stderr，也会被 Docker/Vector 采集为一条带 `parse_error` 的日志；演练脚本等待 topic 目标数时按 `expected + 1` 计（stderr 摘要作为流尾标记）。
- 选择模拟生成器而非真实 API+DB：隔离练习只验证日志缓冲链路，生成器可确定性地制造控制样本、期望 manifest 与并发交错，资源更小且不触碰共享 DB；限制是未验证真实 API 容器启动/日志细节（字段形态已对齐），真实 API 接入列为非目标。后续如需真实 API，只替换日志源容器并保留同一标签与 JSON 契约。

### 3. Kafka 配置与语义

- 单节点 KRaft，固定 `CLUSTER_ID`，内部监听 `kafka:9092`、宿主 `localhost:29092`、controller `kafka:9093`；数据卷 `log_pipeline_kafka`。
- `kafka-init` 使用 Kafka 自带脚本幂等创建 topic `app-logs`：
  - `partitions=3`、`replication-factor=1`、`min.insync.replicas=1`、`cleanup.policy=delete`；
  - `retention.ms=3600000`、`retention.bytes=1073741824`、`segment.bytes=134217728`（128MB，使字节保留可以按段触发）；
  - 创建后立即 describe 校验五项，启动即失败若不符。
- 注意 `retention.bytes` 是**每分区**上限：3 分区最坏可保留约 3GB 加活跃段；保留期与磁盘占用都写进报告，演练和运行都要监控磁盘余量。短 TTL 过期验证：已验证 `kafka-topics.sh --alter --topic app-logs --add-config retention.ms=60000` 可动态覆盖，随后可改回 `3600000`；但 broker 的 `log.retention.check.interval.ms`（默认 `300000`）**不能**用 `kafka-configs.sh --alter` 动态修改（报 `Cannot update these configs dynamically`），需用 broker 环境变量 `KAFKA_LOG_RETENTION_CHECK_INTERVAL_MS=5000` 重启启用（已核实 `apache/kafka:3.9.1` 会把该环境变量写入 `server.properties`）。演练短 TTL 用独立临时 topic 或覆盖 `retention.ms` 并重启带该环境变量的 broker，验证后还原默认 `retention.ms=3600000` 与默认检查间隔；默认交付仍是 1h/1GB。
- 消息 key：合法 `request_id` 匹配 `^[A-Za-z0-9._-]{1,64}$`（与 `middleware/requestid.go` 一致）时作为 Kafka key；缺失/非法时不设 key，由 Kafka 分散到分区，消息仍发送。
- 语义边界：Kafka 默认按 key 路由，同一 key 落同一分区且分区内有序；不承诺跨请求/跨分区顺序；不解决 Kafka 自身不可用、磁盘满或保留过期；至少一次消费允许重放重复。

### 4. Vector 生产者（`vector-shipper`）

- 固定镜像：`timberio/vector:0.64.0-debian`（digest `sha256:7082f74b3b403057f75fdde4233a61e91c665b3c94106cd1792b86c2a5042a63`，运行输出 `vector 0.64.0`，revision `04f8806 2026-12-14`）。已验证 `vector validate --no-environment` 通过；Kafka sink 的 `acks` 用 `librdkafka_options.acks`（不是 sink 顶层字段），取值为字符串 `"0"`/`"1"`/`"all"`，并配 `enable.idempotence: "false"` 保证三种变体等价可切；三个 acks 变体均通过校验。
- 配置基线 `deploy/log-pipeline/vector-shipper.yaml`，`acks` 变体为 `vector-shipper.acks-0.yaml`、`vector-shipper.acks-1.yaml`、`vector-shipper.acks-all.yaml`；Compose 通过 `VECTOR_SHIPPER_CONFIG`（默认 acks-all）挂载到固定容器路径，不运行时拼改配置，三份仅 producer sink 的 `acks` 不同，静态检查校验差异。
- Source（实测 `docker_logs` 字段）：`docker_logs` 通过只读 `/var/run/docker.sock`，`include_labels: ["log_pipeline=drill"]` 只选中带该标签的容器，`exclude_containers` 按容器名/ID 排除 `vector-shipper` 自身与 `unlabeled-noise`；不设置 `blog_logs` 标签。**重要限制**：Vector 0.64.0 的 `docker_logs` 源不支持端到端 acknowledgements（开启 sink ack 时校验警告 `Source has acknowledgements enabled by a sink, but acknowledgements are not supported by this source. Silent data loss could occur.`），且没有持久 source checkpoint：启动日志固定为 `Capturing logs from now on. now=<UTC 当前时间>`，重启后从当前时刻开始看已运行容器，**shipper 停机期间容器 stdout 新产生的日志不会被补采**（实测 `gap-1` 缺失）。已通过磁盘 buffer 保证“进入 shipper 且尚未写入 Kafka 的事件”在 shipper kill -9 后不丢；停机窗口丢失作为明确边界写入报告，不宣称覆盖。若要覆盖 shipper 停机窗口需改用带 checkpoint 的文件源（如读取 Docker json-file 日志文件）或其它采集器，列为非目标/后续。**另一实测边界（时间戳回退）**：`docker_logs` 按事件时间递增处理，若 Docker json-file 时间戳倒退会静默丢弃直到时间追上。Colima/Lima hostagent 每 10s 对比 guest-host 时钟，漂移 >100ms 时用 `SetSystemTime` 硬跳 guest 时钟（可回退约 100–125ms）；本机 macOS host 与 NTP 有约 +113ms 偏差时，guest 内 `systemd-timesyncd` 追 NTP 导致周期性回退，失败批次的 Docker 原始日志与 hostagent `guest clock adjusted` 时间吻合。该问题属于采集源时钟异常；演练前置条件要求 VM 时钟在演练窗口内无回退（例如经操作者同意临时停止 Colima VM 内 `systemd-timesyncd` 并于演练后恢复，或使用无 host-guest 跳时的 Docker 环境），脚本不自动改 VM 配置；报告须如实记录该环境边界。
- Transform（实测 `remap` / VRL）：在解析前先加 `dedupe` transform（`fields.match: [container_id, stream, message, timestamp]`，`cache.num_events: 10000`，`time_settings.max_age_ms: 60000`）：实测 Vector 0.64.0 `docker_logs` 在容器退出/停止监听时会重复上报最后一行且所有原始字段完全相同，精确匹配可抑制该重复而不误删时间戳不同的真实日志；`parse` transform 的 inputs 改为 `[dedupe]`。随后用 `parse_json(.message)` 解析单行 JSON，成功则保留业务字段；失败则包装为 `{message: <原始行>, parse_error: true, level: "WARN", service: "synthetic", time: <采集时间>}`，不丢控制样本。时间用 `parse_timestamp(to_string(.time) ?? "", "%+")` 写入 `.timestamp`（Vector 事件时间，同时 JSON value 会出现 `timestamp` 字段），失败回退 `now()` 并加 `timestamp_fallback: true`。`service` 白名单为 `api`/`worker`/`synthetic`/`unknown`；`request_id` 仅当为字符串且匹配 `^[A-Za-z0-9._-]{1,64}$` 时保留并作为 key 字段 `.request_id`；非法/缺失时把原值移到 `request_id_raw`（若有）、`del(.request_id)` 并标记 `request_id_invalid: true`，不产生非法 key（实测 Kafka key 为 `null`）。统一 value 为单层 JSON，供 Loki `| json` 直接解析；实现时清理不需要的附加字段，避免覆盖业务字段。
- Sink（实测字段）：Kafka `type: kafka`，`bootstrap_servers: kafka:9092`，`topic: app-logs`，`key_field: .request_id`（缺 key 时记录 key 为 `null`，分布到各分区），`encoding.codec: json`，`acknowledgements.enabled: true`，`librdkafka_options: {acks: all, enable.idempotence: "false"}`，`batch: {max_events: 100, timeout_secs: 0.5}`，`buffer: {type: disk, max_size: 268435488, when_full: block}`，`data_dir` 挂载到独立卷。实测：Kafka 停机时事件写入 `/var/lib/vector/buffer/v2/kafka` 磁盘 buffer；`kill -9` shipper 后重启，日志显示 `Opened disk buffer containing buffered bytes`（`buffered_events=1`），Kafka 恢复后 `diskbuf-1`、`diskbuf-2` 两条均成功进入 topic，原顺序保留；同一合法 `request_id` 的所有记录落同一分区（实测 `trace-123` 全部在 partition 0）。
- 若固定镜像版本的配置项与设计假设不一致，先临时验证并更新设计/任务；必须满足“不丢已采集控制样本 + 可切换 acks + 保序 + 已缓冲事件跨 kill 不丢”，停机窗口不补采的边界须如实记录，不能静默简化。

### 5. Vector 消费者（`vector-consumer`）与确认语义

- Source（实测字段，Vector 0.64.0）：Kafka `type: kafka`，`bootstrap_servers: kafka:9092`，`topics: [app-logs]`，固定消费组 `group_id: blog-log-pipeline`（可配置但报告记录），`auto_offset_reset: earliest`，`commit_interval_ms: 500`，`session_timeout_ms: 10000`，`drain_timeout_ms: 5000`，`framing: {method: bytes}`，`decoding: {codec: json}`。该版本 Kafka source 支持 end-to-end acknowledgements（`can_acknowledge() = true`，无需在 source 配置 `acknowledgements` 字段，开启 sink ack 即 gate），内部关闭 offset auto-store、在 sink ack 后按 interval 提交 offset。默认会注入 `message_key/topic/partition/offset/headers/source_type` 元数据字段；可把 `key_field/topic_key/partition_key/offset_key/headers_key` 均设为 `""` 并用 VRL `del(.source_type)` 清除（已实测），避免污染业务字段。
- Sink（实测字段）：Loki `type: loki`，`endpoint: http://loki:3100`（**必须用基地址**，Vector 自动追加 `/loki/api/v1/push`；实测填完整 `/loki/api/v1/push` 会 404 且不提交 offset），`encoding.codec: json`，`remove_label_fields: true`，`labels: {job: "blog", service: "{{ service }}"}`，`acknowledgements: {enabled: true}`，`request.retry_attempts: 100`，`batch: {max_events: 100, timeout_secs: 1}`，内存 buffer `{type: memory, max_events: 500, when_full: block}`。每条记录附标签 `job="blog"` 与低基数 `service`（白名单 `api`、`worker`、`synthetic`、`unknown`，其他回落 `unknown`）；`request_id`、用户标识、日志正文只保留在日志体中，绝不升为标签。
- Message body：合法日志经 VRL 清理 `source_type` 和空元数据字段后保留业务 JSON 字段；Loki sink 的 `remove_label_fields: true` 已实测会把 `job/service` 标签字段从正文移除，其余业务字段（如 `request_id`、`seq`、`msg`）保留，畸形/包装日志也以 JSON 写入（带 `parse_error`），确保不会被管道过滤丢掉。
- 时间戳使用业务日志 `time`（仅在合法且在合理范围时），否则用 Kafka/采集时间；同一请求多行依靠生成器的递增 `time`/`seq` 保序，`seq` 作为最终校验字段。
- **关键实现闸门（已通过）**：实测 Vector 0.64.0 Kafka source + Loki sink 开启 `acknowledgements.enabled: true` 支持“Loki 接受后才提交 offset”，因此不需要最小消费者替代实现。实测：topic 单分区先发送 5 条后 offset=5 lag=0；停 Loki 再发 3 条，5 秒后 offset 仍为 5、lag=3，消费者重试连接；重启 Loki 后 offset 追到 8、lag=0，Loki 查到全部 8 条不同消息。
- 故障语义：Loki 停机时 push 失败/重试，不提交 offset，lag 增长；恢复后追平。崩溃（kill -9）可能重发未提交批，Loki 出现重复但不得缺失；用例分别校验“优雅停机/恢复精确条数”和“强杀不丢、重复数有记录”。

### 6. Loki / Grafana 隔离配置

- `deploy/log-pipeline/loki.yml`：复用现有 Loki 3.3.2 单机 filesystem + tsdb 模式、关闭鉴权（仅隔离内网/回环）、保留期默认 24h（实测 `loki -config.file=/cfg/loki.yml -verify-config` 退出 0；`loki-48h.yml` 保留期 48h 同样通过），启用 compactor retention；数据卷 `log_pipeline_loki`。**Loki 3.3 默认会把 `service` 自动发现为 `service_name` 标签**（`limits_config.discover_service_name` 默认含 `service`），会破坏只允许 `{job, service}` 的约束；已实测在 `limits_config.discover_service_name: []` 后新写入 stream 只出现 `job`、`service` 两个标签，因此配置必须显式关闭自动发现。**Loki 3.3 默认还开启 stream sharding**：高流量 stream 增长后会自动拆流并追加内部标签 `__stream_shard__`（值 0/1/2），演练首次运行在 D4 被 labels 白名单检查发现；配置增加 `limits_config.shard_streams.enabled: false` 关闭，静态校验与负例同步覆盖，确保隔离演练 labels 只有 `job`/`service`。
- `deploy/log-pipeline/grafana/provisioning/datasources/loki.yml`：唯一数据源 Loki，指向 `http://loki:3100`，`uid: loki`、默认数据源；不对接 Prometheus/Alertmanager，不加载共享看板。已用 `grafana/grafana:11.4.0` 临时容器实测 provisioning（挂载 `/etc/grafana/provisioning/datasources/loki.yml`，`/api/health` 返回 200，`/api/datasources` 仅返回 `('Loki','loki','http://loki:3100',True)`）。Grafana 管理员密码来自 `GRAFANA_ADMIN_PASSWORD` 环境变量（本地假值只在 `.env.example` 标注样例，仓库无真实值）。
- 查询验收：Grafana/Loki API `{job="blog"} | json | request_id="trace-123"` 返回完整链，按时间/`seq` 排序；Loki labels API 只能出现约定标签。数据量校验脚本必须分页/按时间窗拉取（避免默认单次查询条数上限造成假丢失），期望数量以 manifest 为准。

### 7. 演练流程与判定

实施时新增 `scripts/log-pipeline/`（生成器校验、Kafka 顺序/条数校验、Loki 分页条数校验、编排脚本）与文档命令；脚本只读/写隔离项目，任何命令失败即非零退出并输出定位信息。

- **D0 前置与静态校验**：运行 `scripts/check-log-pipeline-config.sh` 与 `scripts/test-log-pipeline-config.sh`；`docker compose -f deploy/log-pipeline/compose.yml config --quiet`；检查 Colima 内存 ≥6GB、默认端口空闲、共享容器/卷基线快照；启动后 `kafka-init` 校验 topic、Loki/Grafana 健康检查通过。
- **D1 夹具、采集过滤与保序**：
  - 生成固定夹具与并发批次，manifest 记录期望；启动 `unlabeled-noise` 输出哨兵日志。
  - 用 `kafka-console-consumer.sh`（或等价只读检查脚本，带 key/partition/value 输出）与校验脚本断言：每个 `request_id` 只出现一个分区；每个请求 `seq` 按生产顺序出现；`trace-123` 链完整；畸形/非 JSON/无 ID 样本全部存在且符合 key 规则；哨兵不在 Kafka/Loki。
- **D2 缓冲、故障与恢复**：
  1. `docker compose ... stop vector-consumer`，生成 5,000 请求 × 4 行（20,000 条）批次，记录 `kafka-consumer-groups.sh --describe --group blog-log-pipeline` lag 增长；启动消费者，轮询至 lag 为 0；Loki 分页校验 manifest 条数与每条 ID/`seq` 完整（优雅停机场景要求精确一致）。
  2. 停止 Loki（保持消费者运行），发送较小确定批次，确认 Loki 恢复前 lag 增长且 offset 未越过未写入日志；恢复 Loki 后追平、Loki 校验无丢失（允许必要重试，记录重试/耗时）。
  3. `kill -9` 消费者在持续发送中重启，校验 manifest 全覆盖、重复条数记录、重复上界计算；记录观测结果。
  4. shipper `kill -9` 边界：停 Kafka 后产生带唯一标记日志，确认 Vector 日志显示写入磁盘 buffer，再 `kill -9` 并重启 shipper（Kafka 仍停机），随后重启 Kafka，校验已缓冲记录全部进入 topic；另记录“shipper 停止期间输出日志不补采”的实测边界（`docker_logs` 无 checkpoint），不得把该场景写成不丢。
- **D3 `acks=0/1/all` 对比**：
  - 吞吐：固定单条大小/数量（建议 20,000 条）、固定其余配置（分区、batch、buffer、压缩、轮询/进程资源），每种 acks 运行 3 轮，记录实际入 topic 条数、起点到末条的时间与 records/s，取中位数；每轮独立 `run_id` 或清场避免混入。
  - broker 故障丢失：停止消费者、构造固定批次超过有界 buffer 的发送窗口，在发送中 `docker compose kill kafka`（非优雅）模拟 broker 故障，等待有界缓冲区/重试窗口后重启 Kafka（复用数据卷），用 topic 实际记录数与期望比较三种 acks；记录实际发现的丢失/重试/失败行为与吞吐。若某场景因 Kafka 磁盘恢复或客户端行为未观察到丢失，如实写“未观察到”，说明原因，不编造。
  - 结论必须写明单 broker RF=1 下 `acks=all` 与 `acks=1` 在副本持久性上近似，不证明多副本高可用。
- **D4 Loki 查询**：在 Grafana Explore 或 Loki HTTP API 查询 `trace-123`，核对顺序/字段/条数；检查 labels；查询窗口覆盖夹具时间；记录截图/查询输出摘要（不含真实密钥）。
- **D5 保留、持久与清理**：`kafka-topics.sh --describe` / `kafka-configs.sh --describe` 核对 `retention.ms=1h`、`retention.bytes=1GB`、`segment.bytes`；用短 TTL 覆盖 topic/配置验证过期清理并还原；`docker compose stop/start`（非 `down -v`）验证 Kafka/Loki 卷数据保留；记录 `docker stats`、数据卷大小与磁盘余量；演练结束显式 `down -v --remove-orphans`，对照基线确认共享栈无变化、无残留项目资源。
- **报告**：`docs/drills/YYYY-MM-DD-log-pipeline.md`（实际日期）记录环境（Colima 内存/CPU、镜像 tag/digest、端口、资源）、各 drill 命令与真实输出摘要、manifest/实际数量、失败项与处理、边界与非目标；`deploy/log-pipeline/README.md` 记录一键启动/停止/清理和演练命令。

## 实现前闸门验证记录（2026-12-15）

- 镜像固定 tag/digest（`docker image inspect` 实测）：
  - `timberio/vector:0.64.0-debian` → `sha256:7082f74b3b403057f75fdde4233a61e91c665b3c94106cd1792b86c2a5042a63`（`vector 0.64.0`，aarch64，revision `04f8806 2026-12-14`）
  - `apache/kafka:3.9.1` → `sha256:4ceccc577f03f51f6af8dbfda55194d0d892f4fa7913ffbded567ce3895622ed`
  - `grafana/loki:3.3.2` → `sha256:8af2de1abbdd7aa92b27c9bcc96f0f4140c9096b507c77921ffddf1c6ad6c48f`（`release-3.3.x-23b5fc2`）
  - `grafana/grafana:11.4.0` → `sha256:d8ea37798ccc41061a62ab080f2676dda6bf7815558499f901bdb0f533a456fb`
  - `python:3.12-alpine3.22` → `sha256:a190708a2dec1bd18b1decb539f8e8f5407abaa9bf39cacda583f7f8c11db322`（`Python 3.12.13`）
- 校验命令：`docker run --rm --entrypoint vector -v <cfg>:/cfg:ro timberio/vector:0.64.0-debian validate --no-environment <cfg>` 对 producer（包含 acks 0/1/all 变体）、consumer（含端到端 ack 配置）均退出 0；`docker run --rm grafana/loki:3.3.2 -config.file=/cfg/loki.yml -verify-config` 对 24h/48h 配置均退出 0。
- Kafka topic/短 TTL 命令：`kafka-topics.sh --bootstrap-server kafka:9092 --create --if-not-exists --topic app-logs --partitions 3 --replication-factor 1 --config min.insync.replicas=1 --config retention.ms=3600000 --config retention.bytes=1073741824 --config segment.bytes=134217728`；describe 显示全部配置生效；`--alter --add-config retention.ms=60000` 与改回 `3600000` 实测成功。broker 动态 alter `log.retention.check.interval.ms` 失败，需 `KAFKA_LOG_RETENTION_CHECK_INTERVAL_MS` 环境变量重启，已验证该镜像会写入 `server.properties`。
- Loki/Grafana 细节：Loki 需要 `limits_config.discover_service_name: []` 禁止自动 `service_name`，并设置 `limits_config.shard_streams.enabled: false` 禁止自动拆流追加 `__stream_shard__`；Vector Loki sink endpoint 用 `http://loki:3100`（非完整 push 路径）；Grafana provisioning YAML 实测 `/api/datasources` 仅 Loki。
- 临时验证发现的边界：`docker_logs` 不提供 source checkpoint，重启从当前时刻开始，停机期间新日志不补采；磁盘 buffer 只覆盖已进入 Vector 的事件。容器运维需据此设定验收口径。
- 演练排障记录：D3 间歇性丢失约 0.1s 日志块（topic 少约 2080 条）定位为 Lima/Colima guest 时钟周期性回退，Docker json-file 原始时间戳非单调，Vector `docker_logs` 丢弃时间戳早于上一条的记录；`vector validate`、auto_partial_merge、Docker 自身跟随读取均排除。生成器改为 `RELEASE_PATH` 异步释放 + 限速，避免 `docker compose run --rm` 提前退出与测量窗口不准；该改动不改变数据契约。复跑时又实测到 Vector 0.64.0 `docker_logs` 在容器退出/停止监听时会重复上报最后一行一次（原始 Docker `logs -f` 无重复；探测容器 1 行日志 -> Vector 2 条相同事件，全部字段含纳秒 timestamp 完全相同），已在 shipper 解析前增加 `dedupe` transform 精确抑制，静态检查与负例同步覆盖。

### 8. 跨层副作用表与三问

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| 生成器 stdout | 单行 JSON 日志 | Docker json-file 日志 | 请求内按 `seq` 写 stdout；应用不等待 Kafka | 生成器失败则该批不完整，manifest 标记实际输出 | 部分批次已写入，期望补偿/重跑，不能计为丢失 |
| `vector-shipper` | Kafka record（key=request_id, value=JSON） | Kafka `app-logs` | 读 Docker 日志后发送；同 key 同分区 | Kafka 不可用：有界 buffer/重试后可能截断；Docker 轮转可能丢失旧日志 | 可能在已发未 checkpoint 处重发（重复）；不得丢已确认记录；靠镜像验证与 kill 测试确认 |
| `vector-consumer` | Loki 条目、Kafka offset | Loki、Kafka | `Loki 2xx/ack happens-before offset commit` | Loki 失败：不提交、lag 增长；offset 提交失败：重放重复 | 已写 Loki 未提交 → 重放重复（允许）；已提交未写 → 禁止发生 |

三问：

1. **谁必须先于谁？** Loki 接受写入必须先于 Kafka offset 提交；生成器 stdout 写入先于 Docker 日志读取；生产写入 Kafka 先于消费者读取。反过来 `commit` 先于 `Loki ack` 会在消费者崩溃时永久丢日志。
2. **一个成功、一个失败会怎样？** Loki 成功、offset 提交失败 → 重启重读产生重复（可接受，记录）；offset 提交成功但 Loki 实际失败 → 禁止，通过确认后提交与故障测试避免；Kafka 写入成功但消费者在 retention 内未追平 → 保留过期丢日志，必须监控 lag 与保留窗口；stdout 成功但 shipper 停机且 Docker 轮转覆盖 → 日志在进入 Kafka 前丢失，属于不承诺边界。
3. **两者之间进程被 kill 会留下什么？** 消费者在 Loki 写成功与 offset 提交之间被 kill → 重启重放重复；消费者在 Loki 写入前被 kill → 未提交 offset，重读后补写（不丢）；生产者被 kill 可能留下未 checkpoint 的重复和/或已知 buffer 窗口内未送达，需要 D2/D3 实测记录；恢复由固定消费组与重启容器完成，不需要人工改数据。

不变量：

- **I1**：`loki.ack(entry) happens-before kafka.commit(offset)`。
- **I2**：`same request_id → same partition` 且同一请求 `produce order → consume order`。
- **I3**：应用日志只写 stdout，不依赖 Kafka/Loki 存活；缓冲链路失败不阻塞、不改变应用行为。
- **I4**：Loki 标签集合 ⊆ `{job, service}`；`request_id`、用户标识、正文永不成为标签。
- **I5**：演练期间 lag 必须在 topic `retention` 与磁盘容量内被追平，否则视为演练失败而非“无丢失”。

### 9. 静态校验与负例

`scripts/check-log-pipeline-config.sh` 使用 `docker compose -f deploy/log-pipeline/compose.yml config --format json`、解析 YAML 与文本检查：项目名固定、独立网络/卷、无共享服务名/网络、所有宿主端口 `host_ip=127.0.0.1`、固定非 latest 镜像、Kafka heap 与内存限、Docker socket 只读且只在 shipper、日志源标签过滤、topic 参数（脚本/config 中常量）、Vector acks 变体差异、Loki 保留期 24–48h、Grafana 数据源只指向演练 Loki、仓库无真实凭据、README/配置存在。`scripts/test-log-pipeline-config.sh` 在临时副本构造负例（缺标签过滤、非回环端口、缺保留参数、共享项目/卷、`latest` 镜像、Docker socket 可写、高基数标签、缺 acks 变体等）要求全部非零退出且不污染仓库。

## Risks / Trade-offs

- **Vector 版本与配置能力未知** → 实施先做 manifest + `vector validate` + 最小实验闸门；ack/offset 与 Docker label/key 行为以实测为准，不支持时记录并采用设计中的最小消费者替代，不能假装满足。
- **单节点 `acks=all` 局限** → 明确写入规格、设计和报告，不声称多副本持久；将来需要多副本时另立 change。
- **Docker json-file 与 Kafka retention 都不是无限队列** → 规格要求记录丢失边界，演练监控 lag/磁盘；不承诺 Kafka down/停 shipper 时绝对不丢。
- **内存/磁盘压力（Colima 4GB 默认）** → 启动前检查 ≥6GB 和空闲端口、设堆与 mem_limit、演练结束清理，不修改全局配置；内存不足时不强启。
- **生成器非真实 API** → 只验证采集/缓冲管道；字段与时间形态对齐现有 slog 日志并用控制样本覆盖；真实 API 集成留后续。
- **Docker socket 暴露** → 只读挂载且仅本机演练、按标签过滤，报告注明生产不建议复用该权限模型。
- **至少一次重复** → 崩溃重放可能出现重复；报告记录重复上界与去重查询方法，不引入额外去重组件。

## Migration Plan

无数据库或共享服务迁移。实施阶段：
1. 先按闸门核对镜像/Vector 能力，再创建 `deploy/log-pipeline/` 配置、脚本、Makefile 入口与静态/负例校验；
2. 在 Colima 满足资源且端口空闲时启动隔离项目执行 D0–D5，写真实演练报告；
3. 回滚/清理：执行显式 `docker compose -p blog-log-pipeline -f deploy/log-pipeline/compose.yml down -v --remove-orphans` 移除演练容器/网络/卷；仓库回滚仅涉及新增演练文件、Makefile 入口、报告与 roadmap 状态改动，不影响共享栈与产品代码。

## 实现前验证闸门（实施时先回答，不改变本规格）

- 确认 Vector 官方镜像固定 tag/digest 可用，并用 `vector validate` 确认 `docker_logs` 标签过滤、JSON/条件 key、Kafka sink acks/磁盘 buffer/checkpoint、Kafka source 与 Loki sink 的端到端 acknowledgements/offset 提交语义；不支持时按 Design §5 替代方案落地并把实测配置回填本设计与 tasks。
- 确认 Kafka 3.9.1 / Loki 3.3.2 / Grafana 11.4.0 固定镜像与配置语法（短 TTL 覆盖参数、Loki 保留展开、Kafka init 命令）可用；确认 `kafka-init` 能校验 retention 实际值。
- 确认 Colima/Docker 环境可只读访问 Docker socket 且演练网络/卷/标签与共享栈无交集，记录基线。
