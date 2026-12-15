# Proposal

## Why

现有日志链路是 `应用 stdout → Docker 日志 → Alloy → Loki`，没有缓冲层：Loki 或采集器抖动、流量突发、消费者重启都可能造成背压、Docker 日志轮转或写入失败，无法验证「高并发下日志不丢、可回放」。迭代 7 需要一个独立、可重复的 Kafka 日志缓冲演练，在不改应用代码的前提下跑通分区保序、积压恢复、`acks` 对比和按 `request_id` 还原请求链。

## What Changes

- 新增完全隔离的日志缓冲演练栈（独立 Compose 项目、网络、卷、回环端口与固定镜像），不修改现有共享可观测栈。
- 用确定性日志生成器向 stdout 输出与 `slog` 同构的 JSON，覆盖固定请求链 `trace-123`、并发批次、畸形日志、缺失/非法 `request_id` 等控制样本。
- Vector 拆为生产者与消费者：生产者从 Docker API 按标签采集日志，以 `request_id` 为 Kafka key 写入 `app-logs`；消费者从 Kafka 读取，Loki 确认写入后再提交消费 offset，并写入低基数标签用于 Grafana 查询。
- 单节点 KRaft Kafka 配置 3 分区、RF=1、`retention.ms=1h`、`retention.bytes=1GB`；Loki 保留 24h（可配 24–48h）；演练结束显式清理隔离卷。
- 固化四项演练及判定：同请求分区与顺序验证、停消费者/Loki/broker 的积压与恢复不丢验证、`acks=0/1/all` 吞吐与故障丢失对比、Loki/Grafana LogQL 还原请求链；并要求静态配置校验、负例测试与真实结果报告。
- 本轮只创建 `openspec/changes/add-log-pipeline/` 规划包并更新 `docs/roadmap.md`，实现按 tasks 在后续进行。

## Capabilities

### New Capabilities

- `log-buffering`: 隔离的 Kafka 日志缓冲演练栈、stdout 采集与分区保序、确认后提交 offset 的故障恢复语义、`acks` 对比实验、Loki 低基数标签与请求链查询、静态校验和演练报告要求。

### Modified Capabilities

无。现有 `log-pipeline` 描述本地/生产共享观测栈，演练栈独立且不改变其行为，因此不修改该规格。

## Impact

- 规划阶段只新增 `openspec/changes/add-log-pipeline/` 与 `docs/roadmap.md` 改动；不改 Go 代码、共享 Compose、观测配置、脚本或迁移，不启动容器。
- 后续实施预期新增：`deploy/log-pipeline/`（Compose、Kafka 初始化、Vector 生产者/消费者及 `acks` 配置、Loki/Grafana 配置、README、日志生成器）、`scripts/check-log-pipeline-config.sh` 及负例测试、`scripts/log-pipeline/` 演练脚本、`Makefile` 入口、`docs/drills/YYYY-MM-DD-log-pipeline.md`。
- 不改业务 API/数据库；不引入真实凭据；不验证多 broker/多副本、生产级集群、日志加密脱敏流水线或长期归档。
