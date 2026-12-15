# log-buffering Specification

## Purpose

定义一台本机上完全隔离的 Kafka 日志缓冲演练能力：应用只写 stdout，采集器按 `request_id` 写入 Kafka 缓冲，消费者在 Loki 确认后提交 offset，并验证分区保序、积压恢复、`acks` 取舍和按请求链查询。

## Requirements

### Requirement: 隔离演练栈与资源清理
演练栈 MUST 使用独立 Compose 项目 `blog-log-pipeline`、独立网络、卷和容器，不包含共享观测栈、共享数据库或共享 Kafka。所有宿主端口 MUST 只绑定 `127.0.0.1` 并可由环境变量覆盖，镜像 MUST 使用固定 tag，Kafka MUST 使用有界堆内存，整套资源必须可控。清理 MUST 只删除该显式项目的容器、网络与卷。

#### Scenario: 独立项目不触碰共享栈
- **WHEN** 启动或停止 `deploy/log-pipeline/` 的演练 Compose 项目
- **THEN** 只操作 `blog-log-pipeline` 项目的容器、网络与卷，共享容器、共享卷和共享观测栈保持不变

#### Scenario: 端口与凭据边界
- **WHEN** 静态检查演练 Compose 与配置文件
- **THEN** 每个宿主机端口均为 `127.0.0.1`，Vector 不发布管理端口，镜像均有固定 tag，仓库中不存在真实凭据

#### Scenario: 演练结束清理
- **WHEN** 演练完成并按项目显式执行 `down -v`
- **THEN** 该项目容器、网络、临时卷全部移除，不残留演练资源且不触碰其他项目

### Requirement: stdout 日志采集与不丢控制样本
日志源 MUST 只向 stdout 输出日志，应用侧 MUST NOT 引入 Kafka producer。采集器 MUST 只读取带 `log_pipeline=drill` 标签的演练容器并排除自身；合法 JSON 日志 MUST 保留业务字段，非 JSON 或畸形行 MUST 包装并标记 `parse_error` 后继续发送，缺失或非法 `request_id` MUST 不丢日志且不作为消息 key。

#### Scenario: 只采集标记容器
- **WHEN** 同一 Docker 主机同时运行带 `log_pipeline=drill` 与不带该标签的容器
- **THEN** 只有带标签容器的日志进入 Kafka，不带标签容器的日志不进入演练 topic

#### Scenario: 畸形与无 ID 日志保留
- **WHEN** 日志源输出非 JSON、畸形 JSON、缺失 `request_id`、空 `request_id` 或含非法字符的 `request_id`
- **THEN** 这些日志全部进入 Kafka 且可查到，非 JSON 行带 `parse_error` 标记，缺失或非法 ID 的日志没有消息 key

#### Scenario: JSON 字段与时间保留
- **WHEN** 日志源输出含 `request_id`、`level`、`msg`、`component`、`seq` 的合法 JSON
- **THEN** Kafka 消息 value 保留这些业务字段，事件时间优先使用应用 `time` 字段，解析失败时回退采集时间

### Requirement: request_id 分区键与请求内保序
生产者 MUST 在 `request_id` 合法时以其作为 Kafka 消息 key，topic `app-logs` MUST 至少配置 3 个分区。同一 `request_id` 的所有日志 MUST 落在同一分区，消费者 MUST 按该请求日志的生产顺序读出；该能力 MUST NOT 承诺跨请求或跨分区顺序。

#### Scenario: 同请求同分区且顺序保持
- **WHEN** 日志源并发交错输出多个请求各自有序的多条日志并写入 `app-logs`
- **THEN** 每个 `request_id` 只出现在一个分区，且该请求的 `seq` 按产生顺序递增

#### Scenario: 固定请求链夹具
- **WHEN** 演练生成包含 `request_id="trace-123"` 的多行请求链夹具
- **THEN** 该请求的所有行都能从 Kafka 原样读出并按顺序还原

### Requirement: Kafka 缓冲与确认后提交 offset
消费者 MUST 从 `app-logs` 读取日志并在 Loki 确认接受写入后才提交消费 offset。消费者或 Loki 不可用时 MUST 保留积压且不提前提交 offset；恢复后 MUST 追平 lag、不丢日志。崩溃重放 MAY 产生重复日志，但 MUST NOT 丢失日志。topic MUST 配置 `retention.ms=3600000` 与 `retention.bytes=1073741824`，演练 MUST NOT 把 Kafka 磁盘、保留期或 Docker stdout 描述为无限持久存储。

#### Scenario: 停消费者积压与恢复
- **WHEN** 停止消费者并产生一批日志，随后恢复消费者
- **THEN** 停止期间 consumer lag 增长，恢复后 lag 归零，Loki 中该批次条数与 manifest 精确一致且每条请求的 `seq` 完整

#### Scenario: 停 Loki 不提前提交 offset
- **WHEN** 保持消费者运行但停止 Loki 并继续发送日志，随后恢复 Loki
- **THEN** Loki 恢复前 offset 不越过未写入日志，恢复后日志被写入且无丢失

#### Scenario: 消费者崩溃不丢
- **WHEN** 消费者在写入过程中被强制终止后重启
- **THEN** manifest 中所有日志最终都能在 Loki 查到，允许发生可记录的重复但不得缺失

#### Scenario: 保留边界可核对
- **WHEN** 查询 topic 配置并执行短保留期覆盖演练
- **THEN** topic 显示 1 小时与 1GB 保留配置，短 TTL 覆盖下过期记录会被清理，报告明确记录 Kafka 保留与 Docker 日志轮转的丢失边界

### Requirement: acks 对比实验
生产者 MUST 支持通过配置在 `acks=0`、`acks=1`、`acks=all` 之间切换。实验 MUST 使用相同固定负载和其余相同的生产者设置比较吞吐；MUST 在 broker 停机且生产者缓冲有界时比较实际进入 topic 的记录数。报告 MUST 记录真实运行结果，并说明单节点 RF=1 下 `acks=all` 不等同于多副本高可用。

#### Scenario: 三种 acks 可切换并记录吞吐
- **WHEN** 分别以 `acks=0`、`acks=1`、`acks=all` 发送相同数量的固定负载
- **THEN** 每次运行使用对应配置，记录实际入 topic 条数、耗时与 records/s

#### Scenario: broker 停机丢失对比
- **WHEN** 在 producer 持续发送固定批次时停止 broker 并超过有界缓冲/重试窗口后重启
- **THEN** 对比三种 acks 的期望记录数与 topic 实际记录数，记录差异和观测到的失败行为

#### Scenario: 单节点结论边界
- **WHEN** 报告给出 `acks=all` 结论
- **THEN** 报告明确说明演练为单 broker、RF=1、`min.insync.replicas=1`，未验证多副本持久性

### Requirement: Loki 低基数标签与请求链查询
Loki MUST 使用文件存储并启用 24 小时保留（允许配置为 24–48 小时），Grafana MUST 预置仅指向演练 Loki 的数据源。写入 Loki 的标签 MUST 限制为 `job="blog"` 与格式合法的低基数 `service`，MUST NOT 把 `request_id`、用户标识或日志正文作为标签；日志正文 MUST 保留可解析 JSON，支持按 `request_id` 还原请求链。

#### Scenario: LogQL 还原请求链
- **WHEN** 在 Grafana/Loki 查询 `{job="blog"} | json | request_id="trace-123"`
- **THEN** 返回该请求的完整多行日志，顺序与 `seq` 一致

#### Scenario: 禁止高基数标签
- **WHEN** 查询 Loki labels API 并检查写入配置
- **THEN** 只出现约定低基数标签，不出现 `request_id`、`user_id` 或正文派生标签

#### Scenario: 保留与重启保留
- **WHEN** 停止再启动演练 Loki 并检查配置
- **THEN** 已写入数据在卷保留后仍可查询，Loki 保留期配置在 24–48 小时范围内

### Requirement: 静态配置校验与演练报告
变更 MUST 提供可重复执行的静态配置校验脚本及负例测试，覆盖隔离项目、回环端口、固定镜像、标签过滤、保留参数、资源边界和共享栈隔离。演练 MUST 有脚本生成确定性的期望 manifest 并校验结果，结果 MUST 写入带实际日期的演练报告，记录环境、命令、真实输出摘要、失败与清理核对，且 MUST NOT 包含真实密钥。

#### Scenario: 正常配置通过、负例失败
- **WHEN** 对正常演练配置与缺少标签过滤、非回环端口、缺保留参数、共享项目/卷、`latest` 镜像等临时负例执行校验
- **THEN** 正常配置退出 0，所有负例非零退出且不改动工作区

#### Scenario: 演练结果可复核
- **WHEN** 按 tasks 执行套件并生成演练报告
- **THEN** 报告包含 manifest 期望值与各演练实际结果的对应记录，可直接复查且无预填或伪造数字
