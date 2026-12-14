# Design

## Context

当前部署脚本 `deploy/scripts/deploy.sh` 已按“备份 → 设置新标签 → 迁移版本/dirty 检查 → 迁移 → 拉取并启动 → 健康检查 → 失败切旧标签并重启 api”执行，但规格与文档未固化这些约束，也没有真实演练记录证明旧镜像可在 schema 10 上运行、切回旧镜像不会破坏新数据。最新迁移为 `000010_tags`（只新增 `tags`、`post_tags` 与 `idx_post_tags_tag_id`），旧镜像基线为 `4e685f0`（迁移只到 `000009`，无标签代码）。

## Goals / Non-Goals

**Goals:**
- 把发布顺序、备份验证、expand 兼容要求与切镜像回滚规则写入 `release-process` 规格。
- 在完全隔离的一次性环境完成真实 9→10 升级、旧镜像兼容、回滚与再前滚、失败注入，并留下可复查记录。
- 让 runbook 与 deploy README 的命令与现有脚本/Compose 配置一致。

**Non-Goals:**
- 不改 Go 代码、迁移 SQL、Compose 生产配置、`deploy.sh`/`remote-deploy.sh` 或自动部署开关。
- 不接入真实 VPS、GHCR 或云服务，不演练 `migrate down`。
- 不触碰共享 `homework4` 容器、卷或开发库 `blog`。

## Decisions

### 演练使用独立 Compose project 与临时 staging 副本

将 `deploy/` 复制到 `/tmp/hw4-release-drill/staging`，只把临时 `compose.staging.yml` 的 API 端口改为 `127.0.0.1:18080`；使用临时 `.env` 指定 `COMPOSE_PROJECT_NAME=hw4-release-drill-<timestamp>`、`API_IMAGE=hw4-drill-api`、临时 `runtime.env` 指定 `POSTGRES_DB=blog_release_drill` 与假值凭据（0600）。不启用 `full`/`observability` profile，不启 Kafka/Redis/mail worker。

替代方案是直接使用根 `docker-compose.yml` 或复用共享项目，但两者都会带来端口、卷、容器名和开发数据污染风险，因此不采用。

### 不直接调用生产 deploy.sh

本地没有 GHCR/VPS，且 `deploy.sh` 默认将备份写到 `/opt/blog/backups/<env>`。演练改为在临时目录按等价步骤执行（备份、校验、迁移、切 `IMAGE_TAG`、`up -d --no-deps api`、健康检查/冒烟），同时静态核对 `deploy.sh` 顺序一致；不为演练修改生产脚本。

替代方案是给 `deploy.sh` 增加演练模式，但会扩大 6c 范围并改变生产脚本行为，因此不采用。

### 回滚只切换镜像标签并保留新 schema

回滚通过修改临时 `.env` 的 `IMAGE_TAG` 后执行 `up -d --no-deps api` 完成，不运行迁移；schema 10 与标签数据保留。这与 `deploy.sh` 健康检查失败时的兜底路径一致，也避免旧镜像操作新 schema 或 `migrate down` 造成不可逆数据损失。

### 备份恢复在独立恢复库验证

用 `deploy/scripts/backup.sh` 生成备份后，检查非空、`pg_restore -l` 可读并记录 sha256；在同一临时 Postgres 容器中新建 `blog_release_drill_restore` 恢复备份并核对版本和行数，随后删除恢复库。不在原演练库上做破坏性恢复。

## Risks / Trade-offs

- [临时环境与生产 Compose 不完全相同（本地构建镜像、staging profile、端口 18080）] → 演练覆盖与生产相同的迁移二进制和服务启动路径，并静态核对 `deploy.sh` 顺序；记录中明确环境差异。
- [旧镜像在新 schema 上仍可能因未覆盖的查询失败] → 演练对 `/healthz`、登录、文章列表与创建文章做冒烟，并记录旧镜像不提供 `/api/v1/tags` 的 404 预期。
- [失败注入可能留下异常容器占用端口] → 每步失败后切回旧镜像并检查健康，最后按临时 project 执行 `down -v` 并核对共享容器基线。
- [演练记录可能泄露临时凭据] → 临时值均为假值，记录只写变量名与结果摘要，不写密码/token。
