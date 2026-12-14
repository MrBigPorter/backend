# Tasks

> 本变更不改 Go 代码、迁移 SQL、Compose 生产行为或生产部署脚本。内容为发布流程规格、一次性隔离环境的真实升级/回滚演练、演练记录与文档收尾。`make migrate-version` 保持为 10。

## 集成验收与对抗性反查

### 测试矩阵

| 维度 | 状态 | 验证方式 |
|---|---|---|
| 正例 | 覆盖 | 任务 3.1–3.2、5.1–8.2 真实演练：备份可恢复、schema 9→10、旧镜像兼容 schema 10、新镜像标签冒烟、切回旧镜像数据保留、再前滚标签仍可见 |
| 反例 | 覆盖 | 任务 1.3 拒绝 `blog` 库名与默认 project；任务 4.1–4.2 新镜像在 schema 9 上失败后旧镜像恢复；任务 9.1–9.2 错误配置导致新镜像启动失败后旧镜像兜底 |
| 并发 | 不适用 | 本变更不新增并发代码或运行路径，发布切换允许秒级停机；既有并发用例由全量测试回归覆盖 |
| 异常故障 | 覆盖 | 任务 3.1–3.2 备份恢复核对；任务 4.1–4.2、9.1–9.2 新镜像失败注入与旧镜像恢复，schema 仍为 10 且基线数据完整 |
| 生命周期 | 覆盖 | 任务 5.1–8.2 `9→10→旧镜像→新镜像` 全周期，版本始终 10 且 dirty=false，标签数据跨回滚保留；任务 10.1 临时项目、卷与 worktree 清理 |
| 数据量 | 覆盖 | 任务 2.2–2.3、3.2、5.1–8.2 使用 100 用户/1000 文章/1000 评论基线，备份恢复、升级、回滚前后行数逐一核对；更大规模迁移性能由既有迁移演练覆盖 |
| 安全 | 覆盖 | 任务 1.1–1.4、10.1 独立 project、独立库、18080 端口、共享容器不触碰；临时凭据为假值且 0600、演练后删除；记录不含真实密钥；产品代码/迁移/生产部署脚本不改 |

## 1. 预检、安全护栏与镜像构建

- [x] 1.1 记录 `git status --short`、当前 HEAD、`docker ps -a` 共享容器基线；核实 `4e685f0` 的迁移最大版本为 9、当前树为 10、工作区干净。判据：输出摘要写入演练记录，前后共享容器状态可比对。
- [x] 1.2 准备 `/tmp/hw4-release-drill/staging`（复制 `deploy/`，仅改临时 `compose.staging.yml` API 端口为 `127.0.0.1:18080`）与临时 `.env`/`runtime.env`（独立 project `hw4-release-drill-<timestamp>`、库 `blog_release_drill`、假值凭据、0600、不启用 full/observability）。判据：`stat -f '%Lp'` 为 600，`docker compose config --quiet` 通过，配置中无默认 `homework4` 项目、无 `blog` 库名、端口仅 `127.0.0.1:18080`。
- [x] 1.3 添加临时 worktree `/tmp/hw4-old` 于 `4e685f0`，构建 `hw4-drill-api:v9-old` 与 `hw4-drill-api:v10-new`；对 `blog` 库名/default project 的拒绝检查在不连接数据库下运行。判据：两镜像构建成功；拒绝分支返回非零且未连接数据库。
- [x] 1.4 静态核对 `deploy/scripts/deploy.sh` 顺序为备份→迁移→新镜像→健康检查、失败时切回旧标签并仅 `up -d --no-deps api`。判据：命令输出可作为演练记录引用，脚本本身未修改。

## 2. 旧镜像 schema 9 基线与数据准备

- [x] 2.1 在临时目录启动独立 Postgres 服务并用 `v9-old` migrate 服务迁移。判据：`schema_migrations` 为 `version=9 dirty=false`，数据库名确认为 `blog_release_drill`。
- [x] 2.2 在临时 DB 容器内造基线数据：100 个已验证用户、1000 篇文章、1000 条评论。判据：`psql` 各表计数与预期一致并记录。
- [x] 2.3 用 `v9-old` 启动 API 并做基线冒烟：`/healthz`、登录、公开文章列表、创建一篇文章。判据：各请求返回预期 2xx，响应摘要与耗时记录。
- [x] 2.4 检查 `migrations/000010_tags.up.sql` 仅新增 `tags`、`post_tags`、`idx_post_tags_tag_id`，不改既有表；确认旧镜像不含标签代码。判据：diff/文件内容与 `4e685f0` 树检查记录。

## 3. 备份、校验与恢复验证

- [x] 3.1 用临时 staging 的 `deploy/scripts/backup.sh` 备份到临时备份目录，记录耗时与文件大小。判据：备份文件非空、`pg_restore -l` 可读、记录 sha256。
- [x] 3.2 在同一临时 DB 容器新建 `blog_release_drill_restore` 并用 `pg_restore` 恢复该备份，核对迁移版本与 users/posts/comments 行数后删除恢复库。判据：版本=9，行数与原库基线一致；失败则停止后续演练。此步骤不改原库。

## 4. 反例：未迁移先启新镜像

- [x] 4.1 保持 schema 9，将临时 `.env` 切到 `IMAGE_TAG=v10-new` 启动 API，记录失败现象与日志摘要。判据：启动或请求因缺表失败，输出可复查。
- [x] 4.2 切回 `IMAGE_TAG=v9-old` 重启 API 并验收 `/healthz` 与核心冒烟。判据：旧镜像恢复 200，schema 仍为 9 且 `dirty=false`，基线数据不变。

## 5. 执行 9 → 10 迁移

- [x] 5.1 将临时 `.env` 设为 `IMAGE_TAG=v10-new`，执行 migrate 服务并计时。判据：`schema_migrations` 为 `version=10 dirty=false`，`tags`、`post_tags`、`idx_post_tags_tag_id` 存在，基线行数不变。

## 6. 旧镜像兼容 schema 10

- [x] 6.1 切回 `IMAGE_TAG=v9-old`，仅 `up -d --no-deps api`，不执行迁移；验收 `/healthz`、登录、文章列表、创建文章。判据：核心接口正常；`GET /api/v1/tags` 返回 404 属预期；`tags`/`post_tags` 表与基线数据仍在。

## 7. 新镜像发布冒烟

- [x] 7.1 切到 `IMAGE_TAG=v10-new`，仅 `up -d --no-deps api`；验收 `/healthz`（`/readyz` 当前未实现返回 404，如实记录且不作为门禁）、登录、创建带 `["go","release"]` 标签的文章、`GET /api/v1/posts?tag=go`、`GET /api/v1/tags`。判据：接口返回符合预期，`tags`/`post_tags` 行数增加且记录。

## 8. 回滚与再前滚

- [x] 8.1 切回 `IMAGE_TAG=v9-old`，仅 `up -d --no-deps api`，不执行迁移；验收健康检查与旧核心接口。判据：`schema_migrations=10 dirty=false`，`tags`/`post_tags` 数据保留，旧接口不返回标签属预期。
- [x] 8.2 再切回 `IMAGE_TAG=v10-new`，仅 `up -d --no-deps api`；验收标签文章仍可通过 `GET /api/v1/posts?tag=go` 与 `/api/v1/tags` 查到。判据：标签数据跨回滚保留，全程未执行 `migrate down`。

## 9. 异常故障注入

- [x] 9.1 因 `compose.staging.yml` 在 `environment` 中固定 `UPLOAD_ENABLED: "false"`，用临时 override 文件将其覆盖为 `true` 且保持 R2 为空（不改仓库文件），用 `v10-new` 启动 API，记录启动失败日志与健康检查失败。判据：新镜像未通过健康检查，错误日志不含密钥。
- [x] 9.2 恢复 staging `runtime.env` 并切回 `v9-old` 重启 API；验收 `/healthz` 200、schema=10、基线数据与标签数据完整。判据：旧镜像兜底成功，记录恢复结果。

## 10. 清理与演练记录

- [x] 10.1 仅对临时 project 执行 `docker compose -p <project> down -v`；`git worktree remove /tmp/hw4-old`；删除临时目录与额外残留容器/卷。判据：drill 容器与 18080 端口消失，共享 `homework4` 容器状态与基线一致，`git status --short` 无临时文件。
- [x] 10.2 新增 `docs/drills/2026-12-14-release-upgrade-rollback.md`，记录日期、旧/新 commit、迁移版本、完整命令、每步耗时、输出/日志摘要、失败点与处理、行数核对、清理结果。判据：文档内容与实际演练输出一致，无真实密码/token。

## 11. 文档与规格收尾

- [x] 11.1 更新 `docs/runbook.md`：新增“发布与回滚”小节（固定顺序、备份校验/恢复、expand 要求、切镜像回滚命令、`migrate down` 最后手段与 `000009`/`000010` 损失说明），修正 3.1 过时的版本/Dockerfile 表述。判据：命令与脚本/Compose 配置一致，锚点可定位。
- [x] 11.2 更新 `deploy/README.md` §3–§4：补充备份校验、dirty 检查、带 `--env-file`/prod profile 的切镜像回滚命令、只重启 api、禁止用旧镜像迁移、schema 保留与数据损失边界。判据：文档中的命令与 `deploy.sh`、`backup.sh` 实际接口一致。
- [x] 11.3 同步收尾文档：`README.md` 实施状态补 6a/6b/6c；`docs/requirements.md` 修正 6b 并补 6c 已完成；`docs/roadmap.md` 迭代 6 标记完成；`docs/test-report.md` 用新一轮全量日志通过 `scripts/test-report-stats.sh` 生成统计块并补发布演练验收摘要。判据：数字来自脚本输出，无手填。

## 12. 门禁与提交前检查

- [x] 12.1 运行 `make check-matrix ALL=1`、`openspec validate add-release-drill --strict`、`openspec validate --specs`。判据：全部退出码 0。
- [x] 12.2 运行 `TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make check-tests` 并生成全量日志，运行 `make check-report TEST_LOG=<日志>`。判据：全部退出码 0，无失败/跳过异常。
- [x] 12.3 检查 `git status --short` 与 `git diff` 仅含预期文档、规格与演练记录，无真实密钥、临时文件或产品代码改动。判据：`git diff --check` 通过且人工核对文件清单。

## Workflow follow-up

- 用户确认后按中文 conventional commit 提交，再执行 `openspec-archive-change` 归档 `add-release-drill` 并同步 `release-process` 主 spec。
- 归档后运行 `openspec validate --specs`，确认工作区只含预期提交。
