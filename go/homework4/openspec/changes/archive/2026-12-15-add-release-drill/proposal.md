# Proposal

## Why

迭代 6a 已交付部署脚本与生产基线，但仓库缺少一份明确、可执行的发布与回滚约束，也没有证据证明旧镜像能在新 schema 上继续服务、切回旧镜像不会丢新数据。当前需要把固定发布顺序、expand 兼容迁移、切镜像回滚规则固化到规格，并用真实迁移 9→10 的一次性演练取得可复查证据，避免把 `migrate down` 当作常规回滚造成数据损失。

## What Changes

- 新增 `release-process` 能力规格，固化发布顺序与迁移前备份、向前兼容的 expand 迁移、保留新 schema 的回滚策略、演练隔离与记录要求。
- 在一次性本地 Compose 项目、独立数据库与端口上完成真实迁移 9→10（tags）的升级、兼容、回滚、再前滚与失败注入演练，不触碰共享容器/开发库。
- 新增发布升级/回滚演练记录 `docs/drills/2026-12-14-release-upgrade-rollback.md`。
- 更新 `docs/runbook.md` 与 `deploy/README.md` 的发布/回滚步骤与过时表述，补齐 README、需求、路线图与测试报告收尾。

## Capabilities

### New Capabilities

- `release-process`: 发布顺序与迁移前备份、向前兼容的 expand 迁移、切换镜像保留 schema 的回滚策略、演练环境隔离与记录要求。

### Modified Capabilities

无。

## Impact

- 仅影响规格与文档：新增 `release-process` 主规格（归档时同步），更新 runbook、部署 README、路线图、需求、测试报告与演练记录。
- 不改 Go 业务代码、数据库迁移 SQL、Compose 生产行为、`deploy.sh`/`remote-deploy.sh` 或自动部署配置。
- 演练只在临时目录与独立 Compose 项目/数据库/端口执行，结束后清理，不连接共享 `homework4` 项目或 `blog` 开发库。
