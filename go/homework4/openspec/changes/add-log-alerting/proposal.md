# Proposal

## Why

6b-1 已经让应用暴露 Prometheus 指标并输出心跳日志，但运维目前只能手工 `curl` 单点数据，容器日志也没有集中查询和告警。生产化收尾需要把指标与日志接入可查询、可告警的观测栈，并保证本地演练与生产走同一条链路。

## What Changes

- 新增一份共享的观测栈 Compose 配置（Loki、Alloy、Grafana、Prometheus、Alertmanager），根开发 compose 与部署 compose 都通过 `include` 复用，配置路径由各自注入，避免两份配置漂移。
- 本地 profile `observability` 增加容器化 `api`，与生产一样把 stdout/stderr 交给 Alloy 采集进 Loki；应用不改 Go 代码。
- 新增 Prometheus 抓取配置与告警规则（5xx 比例、实例不可达、访问日志丢弃）和 Loki 规则（panic、心跳断流），统一由 Alertmanager 发送 SMTP 邮件；本地用 Mailpit 验证，生产走环境变量注入的真实 SMTP。
- 所有观测宿主端口只绑 `127.0.0.1`；Grafana 预置数据源与 API 总览看板；Loki 保留 7 天、Prometheus 保留 15 天。
- 增加配置静态校验脚本并接入 CI lint；更新部署脚本、部署说明、可观测性与运行手册文档。
- 完成一次本地告警演练并记录到 `docs/drills/`，覆盖触发、通知、恢复与注意事项。

## Capabilities

### New Capabilities

- `log-pipeline`: 容器日志采集、Loki 存储与保留、Grafana 查询看板、共享 Compose 与网络/端口约定。
- `alerting`: Prometheus/Loki 告警规则、Alertmanager 路由与邮件通知、演练与 runbook 对应关系。

### Modified Capabilities

（无：复用 6b-1 已落地的 `runtime-observability` 指标与心跳，不改其要求。）

## Impact

- 新增 `deploy/observability/` 下的 Compose 与各组件配置、Grafana provisioning 与看板。
- 修改 `docker-compose.yml`、`deploy/compose.base.yml`、部署覆盖文件、`deploy/scripts/deploy.sh`、`deploy/runtime.env.example`、`deploy/README.md`。
- 新增 `scripts/check-observability-config.sh` 与 `Makefile` 目标，接入 `.github/workflows/ci.yml` 的 lint job。
- 更新 `docs/observability.md`、`docs/runbook.md`、`docs/environment.md`、`docs/architecture.md`、`docs/testing.md` 与告警演练记录。
- 不修改 Go 代码、业务接口、数据库迁移与现有测试行为；不引入真实凭据。
