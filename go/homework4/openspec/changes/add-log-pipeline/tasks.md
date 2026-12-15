# Tasks

> 本变更规划本机隔离的 Kafka 日志缓冲演练。应用只写 stdout，不改 Go 产品代码与共享观测栈；实施时只在 `deploy/log-pipeline/`、`scripts/log-pipeline/`、相关验证脚本/Makefile/文档与演练报告落文件。不要触碰共享 `homework4` 容器/卷，不要提交真实凭据或临时数据。

## 集成验收与对抗性反查

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 4.1、4.2、4.5（隔离栈启动后生成固定夹具与并发批次，`app-logs` → Loki 可查，`scripts/log-pipeline/verify_kafka_order.py` 与 `verify_loki_batch.py` 验证 `trace-123` 请求链有序且 manifest 条数一致，Grafana/Loki 执行 `{job="blog"} \| json \| request_id="trace-123"`） |
| 反例 | 覆盖 | 任务 1.3、3.1、3.2、4.2（畸形/非 JSON、缺失/非法 `request_id` 不丢且无非法 key；`unlabeled-noise` 哨兵不进 Kafka/Loki；Loki labels 无高基数标签；`scripts/test-log-pipeline-config.sh` 对缺失标签过滤、非回环端口、缺保留参数、共享项目/卷、`latest` 镜像等负例非零退出） |
| 并发 | 覆盖 | 任务 2.1、3.2、4.2（生成器并发交错请求，验证同一 `request_id` 仅落一个分区且 `seq` 顺序正确、跨请求不承诺顺序、3 分区均有分布；消费者停机/重启并发批次不丢） |
| 异常故障 | 覆盖 | 任务 2.1、2.2、4.3、4.4（停 `vector-consumer` 观察 lag 增长、恢复归零且零丢失；停 Loki 不提前提交 offset、恢复追平；断 broker 比较 `acks=0/1/all` 丢失；`kill -9` 消费者不丢并记录重复上界） |
| 生命周期 | 覆盖 | 任务 2.1、2.2、4.3、4.5（`stop/start` 保留 Kafka/Loki 卷与数据；消费者从已提交 offset 续读；生产者 `kill -9` 测试不丢、允许重发并记录边界；演练结束显式 `down -v --remove-orphans` 只清理 `blog-log-pipeline` 且共享资源基线不变） |
| 数据量 | 覆盖 | 任务 4.2、4.3、4.4、4.5（20,000 条批次验证积压与追平；固定负载三轮比较 ack 吞吐；核对 `retention.ms=1h`、`retention.bytes=1GB` 与 `segment.bytes`；短 TTL 覆盖验证过期清理；Loki 分页查询避免条数上限假丢失；检查缓冲上限、卷大小与磁盘余量） |
| 安全 | 覆盖 | 任务 3.1、3.3、4.1、4.5、5.2（`scripts/check-log-pipeline-config.sh` 检查宿主机端口仅 `127.0.0.1`、Vector 无宿主管理端口、仅 shipper 只读挂载 Docker socket、固定镜像 tag、独立网络/卷/标签、无真实凭据与敏感日志；清理后无残留且共享栈未变） |

### 实施顺序与门禁

0 规划与镜像/配置闸门 → 1 隔离栈与日志源 → 2 Vector 两段与 Loki/Grafana → 3 静态校验与演练脚本 → 4 隔离演练 D0–D5 与报告 → 5 文档收尾与门禁。实施完成时运行：`make log-pipeline-config`、`bash scripts/test-log-pipeline-config.sh`、`make check-matrix ALL=1`、`make check-tests`、`openspec validate add-log-pipeline --strict`、`openspec validate --specs`、`git diff --check`。规划阶段只完成任务 0.1 并运行 OpenSpec/差异校验。

## 0. 规划与实现前闸门

- [x] 0.1 创建 `add-log-pipeline` 的 `proposal.md`、`design.md`、`specs/log-buffering/spec.md`、`tasks.md`，更新 `docs/roadmap.md` 的规划状态并运行 `openspec validate add-log-pipeline --strict`、`openspec validate --specs`、`git diff --check`。判据：OpenSpec 校验通过，工作区只有规划包与 roadmap 改动。
- [x] 0.2 在临时隔离环境验证 Vector 官方固定 tag/digest 与配置能力：确认镜像可用，`vector validate` 验证 `docker_logs` 标签过滤、条件 key、JSON 解析、Kafka sink 的 `acks`/有界磁盘 buffer/checkpoint，以及 Kafka source → Loki sink 的端到端 acknowledgements 与 offset 提交语义；支持则在 `design.md` 回填确切版本/字段与命令，若不支持按 Design §5 的最小消费者替代方案先记录并验证 HTTP 2xx 后手动提交 offset。判据：`vector validate` 和最小发送/消费实验有可复查输出，不靠假设写配置；版本与字段写入 design/README 清单。已实测 Vector 0.64.0 字段与边界见 design「实现前闸门验证记录」：Kafka sink 用 `librdkafka_options.acks`，`docker_logs` 无 checkpoint/不支持 source ack（仅磁盘 buffer 覆盖已采集事件，停机期间新日志不补采）；Kafka source + Loki sink 端到端 ack 支持，Loki endpoint 用 `http://loki:3100`，Loki 需关闭 `discover_service_name`。
- [x] 0.3 核实 Kafka `apache/kafka:3.9.1`、Loki `grafana/loki:3.3.2`、Grafana `grafana/grafana:11.4.0` 与 Python 轻量镜像固定 tag 可用；确认 `kafka-topics.sh`/`kafka-configs.sh` 创建与 describe 参数、Kafka 短保留期覆盖参数、Loki 保留期配置（24–48h）与 Grafana provisioning 语法。判据：临时容器或配置校验输出可复查，实际参数回填 tasks/README；若镜像/参数不可用，换可达固定版本并记录。已实测镜像 digest、topic 创建/alter 命令、Grafana provisioning、Loki 24h/48h 校验；broker `log.retention.check.interval.ms` 无法动态修改，短 TTL 需 `KAFKA_LOG_RETENTION_CHECK_INTERVAL_MS` 重启。

## 1. 隔离栈与日志源

- [x] 1.1 新建 `deploy/log-pipeline/compose.yml`、`.env.example`、`kafka-init.sh` 与目录骨架：`name: blog-log-pipeline`，独立 network/volume，只回环端口且可覆盖，Kafka 3.9.1 单节点 KRaft + `KAFKA_HEAP_OPTS=-Xmx512m -Xms256m`、内存限，Kafka/Loki/Grafana/Vector/generator 服务与健康检查，Docker socket 仅 shipper 只读挂载；`kafka-init` 幂等创建 `app-logs`（3 分区、RF=1、`min.insync.replicas=1`、`retention.ms=3600000`、`retention.bytes=1073741824`、`segment.bytes=134217728`）并在不符时非零退出。判据：`docker compose -f deploy/log-pipeline/compose.yml config --quiet` 退出 0，解析检查项目/网络/卷/端口/环境/标签符合 design；`kafka-init` 在隔离栈上创建后 describe 值一致。
- [x] 1.2 新建 `deploy/log-pipeline/generator/generate_logs.py`（固定 Python 镜像运行）：只写 stdout，支持 `MODE=fixture|batch`、并发请求、固定 `trace-123` 4 行链、控制样本（非 JSON、畸形 JSON、缺失/空/非法 request_id、Unicode/长行）、确定性 `batch_id`/请求 ID/`seq`、`MANIFEST_PATH` 写 manifest；附带脚本测试验证样本数量、字段可 JSON 解析、请求内 `seq` 顺序与 manifest 一致、并发输出无半行。判据：在临时容器运行 fixture/batch 输出可解析，manifest 与实际 stdout 统计逐项一致；测试命令全部通过且不写入仓库临时文件。
- [x] 1.3 在 `deploy/log-pipeline/compose.yml` 增加带 `log_pipeline=drill` 标签的日志源与只用于负例、无标签的 `unlabeled-noise` profile/一次性服务；确认所有演练日志源不带 `blog_logs` 标签，生成器/噪声容器不发布端口。判据：`docker compose config --format json` 标签断言通过；隔离启动后噪声哨兵可在其 stdout 看到但不进入 Kafka/Loki（任务 4.2 复核）。

## 2. Vector 两端与 Loki/Grafana

- [x] 2.1 新建 `deploy/log-pipeline/vector-shipper.yaml` 与 `vector-shipper.acks-0.yaml`、`acks-1.yaml`、`acks-all.yaml`：`docker_logs` 按 `log_pipeline=drill` 过滤并排除自身；合法 JSON 保留字段、`time` 优先事件时间，非 JSON/畸形行包装带 `parse_error` 不丢；合法 `request_id` 作为 Kafka key，缺失/非法不设 key；Kafka sink 写入 `app-logs`，有界磁盘 buffer 与重试/超时显式，三个变体仅 `acks` 不同；按 0.2 结果启用 checkpoint/ack 配置。判据：`vector validate` 四份配置通过；脚本比对三份 acks 变体仅差 acks；隔离栈小批次测试畸形/无 ID 样本保留、同请求同分区；停 Kafka 后事件进入磁盘 buffer，shipper `kill -9` 重启且 Kafka 恢复后已缓冲记录无丢失（与 4.2/4.3 共用脚本）；停机窗口未采集日志按 design 边界如实记录。
- [x] 2.2 新建 `deploy/log-pipeline/vector-consumer.yaml`（若 0.2 发现官方版本不满足确认后提交语义，则按 Design §5 创建最小演练消费者替代并在 design 记录）、`deploy/log-pipeline/loki.yml`、`deploy/log-pipeline/grafana/provisioning/datasources/loki.yml`：Kafka 固定消费组读取 `app-logs`，Loki sink `acknowledgements.enabled: true` + Kafka source 端到端 ack 确保 Loki 2xx/ack 后才提交 offset；Loki sink endpoint 用 `http://loki:3100`、`remove_label_fields: true`，Kafka source 清空元数据字段并 `del(.source_type)`；Loki 只加 `job="blog"` 与白名单低基数 `service`，正文保留 JSON，且 `limits_config.discover_service_name: []` 禁止自动 `service_name`；Loki filesystem+tsdb 保留 24h（允许 24–48h 配置），Grafana 只预置演练 Loki 数据源且密码仅来自环境变量。判据：`vector validate`/配置解析通过，隔离栈下停 Loki 时 offset 不越过未写日志、恢复后无丢失；Loki labels 仅含约定标签，`stop/start` 后卷数据保留。
- [x] 2.3 编写 `deploy/log-pipeline/README.md`：拓扑、资源与前置检查（Colima ≥6GB、端口）、启动/停止、四类演练命令、`acks` 选择、显式清理命令与禁止事项、失败边界、镜像版本/digest 实际值。判据：命令按文档可直接执行（4.1 复核），不含真实凭据，清理命令只针对 `blog-log-pipeline`。

## 3. 静态校验、演练脚本与入口

- [x] 3.1 新建 `scripts/check-log-pipeline-config.sh` 与 `scripts/test-log-pipeline-config.sh`，并加 `Makefile` 入口（如 `log-pipeline-config`、`log-pipeline-test-config`）：静态解析 Compose/YAML/配置，检查项目名独立、网络/卷独立、回环端口、固定非 `latest` 镜像、Kafka heap/内存限、标签过滤与排除自身、Docker socket 仅 shipper 只读、topic 参数常量、acks 变体差异、Loki 保留期 24–48h、Grafana 数据源唯一、禁止高基数标签、仓库无真实凭据。负例脚本在临时副本构造缺失标签过滤、非回环端口、缺保留参数、共享项目/卷、`latest` 镜像、Docker socket 可写、缺 acks 变体等情形。判据：正常配置退出 0；每个负例非零退出且不修改工作区；`make log-pipeline-config` 通过。
- [x] 3.2 新建 `scripts/log-pipeline/` 演练与校验脚本：`verify_kafka_order.py`（读取带 key/partition/value 的导出或命令行输出，断言每 ID 单分区与 seq 顺序、控制样本存在、无 key 规则、哨兵不存在）、`verify_loki_batch.py`（Loki HTTP API 分页/时间窗拉取，校验 manifest 全量/重复计数和 `trace-123` 链顺序）、`run_drill.sh`（串联 D0–D5，支持阶段参数、失败非零退出并保留诊断输出，清理只走显式项目命令），以及针对校验脚本自身逻辑的离线小样本自测。判据：离线自测通过，隔离环境按阶段运行退出码与 manifest/实际输出判定一致；Loki 校验在大批量下仍能完整计数（分页处理），不因默认单条上限误判丢失。
- [x] 3.3 在 `Makefile` 与 README 中登记隔离演练入口（如 `log-pipeline-drill`）并说明不会自动清理或删除共享资源；检查 `scripts/` 新增文件可执行权限与 shellcheck/语法检查（若仓库有既有约定则复用）。判据：`bash -n`/Python 语法检查通过，入口命令与 README 一致，不默认启动共享栈。

## 4. 隔离演练（D0–D5）与报告

- [x] 4.1 D0 前置、启动与基线：记录共享容器/卷列表与关键非演练资源快照；检查 Colima 内存 ≥6GB、宿主端口空闲；启动隔离栈，确认 `kafka-init`、Kafka/Loki/Grafana 健康与 topic describe；记录 `docker stats` 峰值/实际占用与卷占用。判据：共享资源前后无变化，topic/端口/健康检查断言通过，记录无真实凭据。
- [x] 4.2 D1 夹具、过滤与保序：运行 `fixture` 与并发 `batch`，启动 `unlabeled-noise` 输出哨兵；验证 `trace-123` 链、控制样本保留与无非法 key、哨兵不入 Kafka/Loki、同一 `request_id` 单分区且 `seq` 顺序正确、3 分区均有分布、跨请求不误断言顺序。判据：`verify_kafka_order.py` 与 Loki 查询结果均通过，输出摘要与 manifest 记录可复核。
- [x] 4.3 D2 缓冲与故障恢复：停 `vector-consumer`，生成 5,000 请求 × 4 行（20,000 条），用 `kafka-consumer-groups.sh --describe --group blog-log-pipeline` 记录 lag 增长；恢复后轮询至 lag=0，Loki 校验精确命中 manifest；停 Loki 发送批次验证 offset 不越过未写记录、恢复追平；发送中 `kill -9` 消费者并重启，校验无缺失、记录重复条数与上界；对 shipper 补 `kill -9` 恢复核对：停 Kafka 时输出标记并确认进入磁盘 buffer，`kill -9` shipper 后在 Kafka 仍停机时重启，再恢复 Kafka 校验缓冲记录入 topic；另记录停机窗口日志不补采边界（对应 2.1 配置）。判据：优雅恢复精确一致，Loki 故障/强杀均不丢，重复与耗时如实记录。
- [x] 4.4 D3 `acks` 对比：固定 20,000 条负载与其余参数，分别用三个 acks 配置各跑 3 轮，记录实际入 topic 条数、耗时、records/s 中位数与轮次明细；再在 broker 非优雅停机（`docker compose kill kafka`）与有界 buffer 窗口下对比三组丢失/重试/失败行为，重启后以实际 topic 记录数对照期望；报告明确单 broker/RF=1/`min.insync.replicas=1` 局限。判据：每轮配置与结果可定位，真实输出入报告，不预填或编造数字，未观察到的丢失如实说明。
- [x] 4.5 D4–D5 查询、保留与清理：Grafana/Loki 查询 `{job="blog"} | json | request_id="trace-123"` 并核对顺序/字段/条数；核对 Loki labels 与保留配置 24h；topic describe 验证 `retention.ms`/`retention.bytes`/`segment.bytes`，用短 TTL 覆盖验证过期清理并还原默认配置；`docker compose stop/start` 验证卷数据保留；检查 `docker stats`/磁盘余量/生产者 buffer 上限；最后执行显式 `down -v --remove-orphans` 并对照基线确认无残留、共享资源未变。判据：查询与配置断言通过，清理零残留，共享基线一致。
- [x] 4.6 撰写 `docs/drills/YYYY-MM-DD-log-pipeline.md`（实际日期）：环境与镜像 tag/digest、命令、manifest/实际数量、D1–D5 输出摘要、失败与处理、重复边界、单节点局限、资源占用、清理核对、已知非目标；如有设计/配置偏差回填 `design.md`、README 与 tasks。判据：报告可由记录命令复现，无真实密钥，数字均来自实际运行；工作区仅含预期文件。

## 5. 文档收尾与验证

- [x] 5.1 更新 `docs/roadmap.md`：将 `add-log-pipeline` 从「已规划，待实施」改为实际完成状态并链接演练报告/README，保留单节点与未做项说明；不把迭代 7 并发加固表标为完成。判据：路线图状态、测试矩阵与报告一致，链接文件存在。
- [x] 5.2 做收尾验证：运行 `make log-pipeline-config`、`bash scripts/test-log-pipeline-config.sh`、`make check-matrix ALL=1`、`make check-tests`、`openspec validate add-log-pipeline --strict`、`openspec validate --specs`、`git diff --check`；确认无临时文件、无真实凭据、无共享资源/卷改动，按项目约定准备提交（提交/归档由用户确认后执行）。判据：全部门禁通过；若 `make check-tests` 因本变更无 Go 代码而无需额外 DB 测试，记录其实际输出，不跳过命令。

## Workflow follow-up

- 用户确认后按中文 conventional commit 提交实现与文档。
- 实现/演练全部完成并核对规格后，按项目流程归档 `add-log-pipeline` 并同步主 specs（新增 `log-buffering`）；本规划阶段不执行归档。
