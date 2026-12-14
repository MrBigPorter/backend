# Proposal

## Why

可观测链路目前只覆盖 API：Prometheus 只抓 `api:9091`，Alloy 只采集带 `blog_logs=api` 的容器，三个后台 worker（outbox relay、视频转码、邮件投递）没有指标、日志不在 Loki、Kafka 消费 lag 没有运行时指标。之前出现过的时序问题集中在 outbox → Kafka → worker → 邮件链路，故障时只能靠翻日志和手工命令定位，也无法为以后新增 worker 提供统一接入标准。

本变更先固化一套可复用、可生产的 worker / Kafka / 邮件可观测性规格与实施计划，后续按 tasks 落地代码、Compose、告警配置、看板、runbook 与演练。

## What Changes

- 新增共享 worker 可观测标准：复用 `metrics_enabled`/`metrics_bind` 与独立 `/metrics` server 语义，统一 `worker_*` 指标命名、outcome/stage 枚举、处理耗时、inflight、心跳日志、DB 连接池采集。
- worker 自带后台积压采样（outbox / 邮件投递 / 转码队列）：带超时的聚合查询、查询失败 NaN 与错误计数、采样新鲜度时间戳，不在 scrape 时查库。
- 增加顺序/重复/失败旁证指标与结构化日志字段（duplicate / skipped / retry / dlq / stale 回收、最老到期积压年龄）；不改变 outbox/邮件/转码处理语义，不引入 `seq` / `pending_events`。
- 共享观测栈新增独立 `kafka_exporter` 采集 `transcode-workers` 与 `mail-workers` 的消费 lag；worker 加入 `observability` 网络并暴露 `/metrics`，根 compose 与 deploy 的本地/部署服务名通过 Prometheus 配置映射到统一的 `service` 标签。
- Alloy 改为按通用 `blog_logs=<service>` 标签采集，所有 worker 输出 JSON 日志并进入 Loki；新增 worker 链路看板。
- 增加 worker 宕机、心跳/采样过期、积压、Kafka lag、exporter 不可达、DLQ、循环错误等 Prometheus 告警与 Alertmanager 抑制、runbook 小节和一次性隔离环境演练方案。
- 建立新 worker 接入基线（指标 + 日志 + scrape + 告警 + 看板 + runbook + 测试），并更新 `scripts/check-observability-config.sh` 静态校验。

## Capabilities

### New Capabilities

- `worker-observability`: worker 共享指标契约与生命周期、队列积压采样、处理结果/顺序旁证、Kafka lag 采集、标签基数与敏感数据边界、新 worker 接入基线。

### Modified Capabilities

- `log-pipeline`: 共享观测栈服务清单加入 `kafka_exporter`；日志采集从硬编码 api 扩展为 `blog_logs=<service>` 通用标签；看板预置增加 worker 链路看板。
- `alerting`: 增加 worker/Kafka/邮件指标告警、按 service 的抑制、runbook 与演练要求。

## Impact

- 规划阶段只新增 `openspec/changes/add-worker-observability/` 并更新 `docs/roadmap.md`，不改产品代码、Compose、配置、测试脚本或迁移。
- 后续实施预期影响：`internal/metrics`、`internal/app/metrics.go`、新增 `internal/workerobs`、`cmd/outbox-relay`、`cmd/transcode-worker`、`cmd/mail-worker`、`docker-compose.yml`、`deploy/compose.base.yml`、`deploy/observability/`（Alloy、Prometheus、规则、Alertmanager、Grafana、共享 Compose）、`scripts/check-observability-config.sh`、`docs/runbook.md`、`docs/observability*.md` 与演练记录。
- 不新增业务接口、数据库迁移或外部依赖服务（`kafka_exporter` 为观测容器）；不提交真实凭据。
