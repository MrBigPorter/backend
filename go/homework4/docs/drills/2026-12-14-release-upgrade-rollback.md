# 发布升级与回滚本地演练记录（2026-12-14）

> 对应变更 `add-release-drill` 任务 1–10。本演练只使用一次性本地环境，不改 Go 代码、迁移 SQL、Compose 生产配置或部署脚本；全程未执行 `migrate down`。除特别说明外时间均为 UTC。

## 0. 环境、基线与隔离约束

| 项 | 值 |
|---|---|
| 仓库 | `/Volumes/MySSD/work/study/backend/go/homework4`，分支 `main` |
| 新版本 commit | `e3551be`（工作区另含未提交的 `openspec/changes/add-release-drill/` 规划文档） |
| 旧版本 commit | `4e685f0`（迭代 4.5b 归档提交；迁移只到 `000009`，无标签代码） |
| 迁移 | `000010_tags` 只新增 `tags`、`post_tags` 与 `idx_post_tags_tag_id`，不修改既有表 |
| Compose project | `hw4-release-drill-20261214-155005`（独立一次性项目） |
| 数据库 | `blog_release_drill`，独立卷 `hw4-release-drill-20261214-155005_pg_data` |
| API 端口 | `127.0.0.1:18080`，不启用 `full` / `observability` profile，不启动 Kafka/Redis/邮件 worker |
| 临时目录 | `/tmp/hw4-release-drill/`（`deploy/` 副本 + 临时 `.env`/`runtime.env`，均 `0600`）与 `/tmp/hw4-old`（`4e685f0` 临时 worktree） |
| 凭据 | 临时假值，仅用于本库；本记录不写密码/token |

旧镜像构建上下文是 worktree 内的 `go/homework4`（仓库根在上一级）。临时 `deploy/` 副本相对仓库 `deploy/` 只改了 `compose.staging.yml` 的 API 端口 `8081 → 18080`；其余文件未改。

安全护栏（未连接数据库/未启动容器前检查）：

```bash
# 拒绝操作数据库 blog / postgres / template* 或默认 project blog / homework4
guard_check() {
  local db="$1" project="$2"
  case "$db" in blog|postgres|template*) echo "REJECT unsafe database: $db" >&2; return 1;; esac
  case "$project" in blog|homework4) echo "REJECT default/shared compose project: $project" >&2; return 1;; esac
  [[ "$project" == hw4-release-drill-* ]] || { echo "REJECT non-drill project: $project" >&2; return 1; }
}
guard_check blog "hw4-release-drill-20261214-155005"      # 返回非零
guard_check blog_release_drill homework4                    # 返回非零
guard_check blog_release_drill hw4-release-drill-20261214-155005  # 通过
```

结果：两条拒绝分支均返回 1，未调用 Docker/数据库；合法组合通过。`docker compose config --format json` 确认项目名、API 端口仅 `127.0.0.1:18080→8080`、数据库 `blog_release_drill`。

## 1. 任务 1：镜像构建与部署脚本静态核对

```bash
git worktree add --detach /tmp/hw4-old 4e685f0
docker build --target api -t hw4-drill-api:v9-old /tmp/hw4-old/go/homework4
docker build --target api -t hw4-drill-api:v10-new /Volumes/MySSD/work/study/backend/go/homework4
```

| 项 | 结果 |
|---|---|
| 旧镜像 `hw4-drill-api:v9-old` | `b49baad4d10c`，94.8MB，构建 53.1s |
| 新镜像 `hw4-drill-api:v10-new` | `8b3686b198a2`，111MB，构建 60.0s |
| 旧树迁移最大版本 | `000009` |
| 当前树迁移最大版本 | `000010` |

`deploy/scripts/deploy.sh` 静态顺序核对（行号为核对时仓库行号）：

- L108–110 备份数据库（调用 `scripts/backup.sh`）→ L112 设置新 `IMAGE_TAG`；
- L114–127 检查迁移状态，`dirty=true` 时恢复旧标签并停止；
- L128–133 执行迁移，失败时恢复旧标签、旧 app 未重启；
- L135–139 拉取并启动新镜像；
- L143 轮询 `/healthz`（最多 90s）；
- L156–158 健康检查失败时 `set_tag "$old_tag"` 并仅执行 `up -d --no-deps api`。

脚本本身未修改。

**失败点与处理**：首次生成时间戳时项目名含大写（`20261214T155005Z`），Compose 拒绝（只允许小写字母/数字/连字符/下划线）。改为 `hw4-release-drill-20261214-155005` 后通过；首次构建旧镜像时用了 worktree 根目录（实际代码在 `go/homework4`），改用正确上下文后构建成功。

## 2. 任务 2：旧镜像 + schema 9 基线与数据

```bash
cd /tmp/hw4-release-drill/staging
docker compose -f compose.base.yml -f compose.staging.yml up -d db
docker compose --profile tools -f compose.base.yml -f compose.staging.yml run --rm migrate up
docker compose --profile tools -f compose.base.yml -f compose.staging.yml run --rm migrate version
```

| 步骤 | 结果 |
|---|---|
| Postgres 启动到 healthy | 5.5s，数据库 `blog_release_drill`，用户 `blog` |
| 旧镜像迁移到 9 | 1.0s，`version=9 dirty=false` |
| 造数 | 100 个已验证用户、1000 篇文章（published）、1000 条评论（approved） |
| 旧镜像启动 `/healthz` | 1.3s 返回 200 |
| 注册 `smokeuser` | 201，0.084s |
| 验证邮箱后登录 | 200，0.079s，返回 token（保存于临时文件，权限 0600） |
| 公开文章列表 | 200，total 1000 |
| 创建文章（status=published） | 201，0.029s，id 1001 |

基线冒烟后数据库计数：`users=101`、`posts=1001`、`comments=1000`、`version=9`、`dirty=false`（含 smokeuser 与其文章）。

## 3. 任务 3：备份、校验与恢复验证

```bash
/tmp/hw4-release-drill/staging/scripts/backup.sh \
  /tmp/hw4-release-drill/staging /tmp/hw4-release-drill/backups
# 校验：非空、pg_restore -l 可读、sha256 与 .sha256 文件一致
docker compose ... exec -T db pg_restore -l < <backup.dump>
# 在同一个临时 Postgres 容器创建 blog_release_drill_restore 并恢复
docker compose ... exec -T db sh -c 'pg_restore -U "$POSTGRES_USER" -d blog_release_drill_restore --no-owner --no-privileges --exit-on-error' < <backup.dump>
```

| 项 | 结果 |
|---|---|
| 备份耗时 | 0.8s |
| 备份文件 | `blog-staging-20261214T155302Z.dump`，57K，权限 0600 |
| `pg_restore -l` | 可读，101 个 TOC 条目，custom 格式 |
| sha256 | `17852bad22492e042fc7fe777da3c5fe8e4bb50de23dd813e99bda949fad4ab2`，与 `.sha256` 一致 |
| 恢复耗时 | 0.1s（独立恢复库 `blog_release_drill_restore`） |
| 原库与恢复库核对 | 均为 `101 | 1001 | 1000 | version 9 | dirty=false` |
| 清理恢复库 | `DROP DATABASE blog_release_drill_restore` 成功 |

## 4. 任务 4：反例——schema 9 上先启新镜像

保持 schema 9，把临时 `.env` 的 `IMAGE_TAG` 改为 `v10-new` 并启动 API：

```bash
# 仅改临时 staging/.env 的 IMAGE_TAG=v10-new
docker compose -f compose.base.yml -f compose.staging.yml up -d --no-deps api
```

| 探测 | 结果 |
|---|---|
| `/healthz` | **200**（健康检查只做 DB ping，不校验迁移版本/标签结构） |
| `GET /api/v1/tags` | 500，日志 `relation "tags" does not exist (SQLSTATE 42P01)` |
| `GET /api/v1/posts?tag=go` | 500，日志 `relation "post_tags" does not exist (SQLSTATE 42P01)` |
| `POST /api/v1/posts` 带 `tags:["go","release"]` | 500，日志 `relation "tags" does not exist` |

失败后切回 `IMAGE_TAG=v9-old` 并 `up -d --no-deps api`：`/healthz=200`，计数仍为 `101/1001/1000`，`version=9 dirty=false`，未留下半写入数据。结论：**必须先迁移再启新镜像**；仅看 `/healthz` 200 不足以判定新版本可用，发布冒烟必须覆盖新增接口。

## 5. 任务 5：新镜像执行 9 → 10 迁移

```bash
# 临时 .env: IMAGE_TAG=v10-new
docker compose --profile tools -f compose.base.yml -f compose.staging.yml run --rm migrate up
```

| 项 | 结果 |
|---|---|
| 迁移耗时 | 0.9s |
| `migrate version` | `version=10 dirty=false` |
| 新对象 | 表 `tags`、`post_tags`，索引 `idx_post_tags_tag_id` 均存在 |
| 基线数据 | `users=101`、`posts=1001`、`comments=1000` 不变；`tags=0`、`post_tags=0` |

## 6. 任务 6：旧镜像运行在 schema 10（兼容）

```bash
# 临时 .env: IMAGE_TAG=v9-old；不执行 migrate
docker compose -f compose.base.yml -f compose.staging.yml up -d --no-deps api
```

| 检查 | 结果 |
|---|---|
| `/healthz` | 200（容器切换 0.1s 内命中） |
| 登录 `/api/v1/login` | 200，返回 token |
| 公开列表 | 200，total 1001 |
| 创建文章（无 tags） | 201，id 1003（1002 为空隙：任务 4 失败的新镜像创建请求回滚后序列已推进） |
| `GET /api/v1/tags` | 404/`40400`（旧镜像无此路由，预期） |
| 数据核对 | `users=101`、`posts=1002`、`comments=1000`；`tags=0`、`post_tags=0`；`version=10 dirty=false` |

## 7. 任务 7：新镜像发布与标签冒烟

```bash
# 临时 .env: IMAGE_TAG=v10-new；不执行 migrate
docker compose -f compose.base.yml -f compose.staging.yml up -d --no-deps api
```

| 检查 | 结果 |
|---|---|
| `/healthz` | 200（启动到健康 1.5s） |
| `GET /readyz` | **404/`40400`**：当前代码未实现 `/readyz`（runbook 已标注为后续项），不将其作为本次发布门禁 |
| 登录 | 200，返回 token |
| 创建带标签文章（`status=published`, `tags:["go","release"]`） | 201，0.037s，id 1004，响应 `tags=["go","release"]` |
| `GET /api/v1/posts?tag=go` | 200，total 1，返回 `Tagged release post` |
| `GET /api/v1/tags` | 200，`go:1`、`release:1` |
| 数据核对 | `users=101`、`posts=1003`、`comments=1000`、`tags=2`、`post_tags=2`、`version=10 dirty=false` |

## 8. 任务 8：回滚旧镜像与再前滚

回滚不加任何迁移命令：

```bash
# 临时 .env: IMAGE_TAG=v9-old
docker compose -f compose.base.yml -f compose.staging.yml up -d --no-deps api
# 验证后临时 .env: IMAGE_TAG=v10-new，再仅重启 api
docker compose -f compose.base.yml -f compose.staging.yml up -d --no-deps api
```

| 阶段 | 结果 |
|---|---|
| 切回旧镜像 | 1.8s 后 `/healthz=200`；登录 200；公开列表 200，total 1003；`GET /api/v1/tags` 404（预期） |
| 旧镜像带 `?tag=go` | 200，total 1003（旧镜像不认识 tag 参数，按普通列表返回全部已发布文章） |
| 回滚后数据 | `version=10 dirty=false`；`users=101`、`posts=1003`、`comments=1000`、`tags=2`、`post_tags=2`；`Tagged release post`（id 1004）关联 `go,release` 保留 |
| 再前滚到新镜像 | 1.5s 后 `/healthz=200`；`GET /api/v1/posts?tag=go` 仍返回 id 1004（total 1）；`GET /api/v1/tags` 仍为 `go:1`、`release:1`；`version=10 dirty=false` |

全程未执行 `migrate down`，回滚只切换镜像并重启 `api`。

## 9. 任务 9：异常故障注入与旧镜像恢复

先尝试只改临时 `runtime.env` 的 `UPLOAD_ENABLED=true` 并启动 `v10-new`，但 `compose.staging.yml` 在服务 `environment` 中固定了 `UPLOAD_ENABLED: "false"`，覆盖了 `runtime.env`，容器仍正常启动。为不改动仓库文件，改用演练临时 override 文件（只作用于本次 Docker Compose 调用）：

```yaml
services:
  api:
    environment:
      UPLOAD_ENABLED: "true"
```

```bash
docker compose -f compose.base.yml -f compose.staging.yml \
  -f /tmp/hw4-release-drill/failinject.override.yml up -d --no-deps api
```

| 检查 | 结果 |
|---|---|
| 容器 | `v10-new` 启动后退出并重启循环，`/healthz` 连接失败（curl 000） |
| 启动日志摘要 | `启动失败: 初始化对象存储失败: storage: upload_enabled=true 但 R2 配置为空` |
| 日志密钥检查 | 未出现临时数据库密码或 JWT secret |
| 恢复 | 去掉 override，恢复 `IMAGE_TAG=v9-old` 并 `up -d --no-deps api` → `/healthz=200` |
| 恢复后数据 | `version=10 dirty=false`；`users=101`、`posts=1003`、`comments=1000`、`tags=2`、`post_tags=2`；id 1004 关联 `go,release` 保留 |

## 10. 任务 10：清理与复核

```bash
docker compose -p hw4-release-drill-20261214-155005 \
  -f /tmp/hw4-release-drill/staging/compose.base.yml \
  -f /tmp/hw4-release-drill/staging/compose.staging.yml down -v --remove-orphans
git worktree remove /tmp/hw4-old && git worktree prune
rm -rf /tmp/hw4-release-drill
docker image rm hw4-drill-api:v9-old hw4-drill-api:v10-new
```

| 检查 | 结果 |
|---|---|
| 临时项目容器 / 卷 / 网络 | `down -v` 删除 api、db、3 个网络与 pg_data 卷 |
| 清理后 drill 容器数 / 卷数 | 0 / 0；`127.0.0.1:18080` 无监听 |
| 临时目录 / worktree / 本地镜像 | 均已删除（`/tmp/hw4-old`、`/tmp/hw4-release-drill` 不存在；`hw4-drill-api` 镜像 0 个） |
| 共享 `homework4` 容器 | 前后一致：`blog-db`、`blog-kafka`、`blog-redis`、`blog-outbox-relay`、`blog-transcode-worker` 仍 Up，`blog-kafka-init`、`blog-mail-worker`、`blog-mailpit` 仍为原 Exited 状态，未停止/重建 |
| git 状态 | 仅 `?? openspec/changes/add-release-drill/` 与后续文档改动，无临时文件或密钥 |

## 11. 结论与已知发现

1. 固定顺序“备份并验证可恢复 → 检查非 dirty → 新镜像 expand 迁移 → 新镜像启动与冒烟”是必要的；在 schema 9 上直接启新镜像时 `/healthz` 仍返回 200，但标签接口全部 500。
2. 备份可用：`backup.sh` 产出非空、可读、sha256 可校验的 custom 备份；恢复到独立库后版本与 101/1001/1000 行数完全一致。
3. `000010_tags` 为兼容 expand 迁移：旧镜像 `4e685f0` 在 schema 10 上登录、列表、创建文章正常，标签相关新路由返回 404 属预期。
4. 回滚只切换 `IMAGE_TAG` 并 `up -d --no-deps api`，schema 10 与 `tags`/`post_tags` 数据在回滚和再前滚后保持完整。
5. 当前 `/healthz` 只验证数据库可连接，不校验迁移版本或新结构；发布验收需额外请求新功能接口。
6. `/readyz` 当前未实现（返回 404），本记录如实保留；它与 6c 发布流程文档解耦，后续若实现需单独变更。
7. `deploy/staging` 的 `compose.staging.yml` 固定 `UPLOAD_ENABLED=false`，故障注入时需注意环境变量覆盖优先级；本次用临时 override 完成注入，未修改仓库配置。
