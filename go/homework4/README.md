# Blog 后端 — 设计文档

Gin + GORM + PostgreSQL 的博客后端，按迭代演进。当前阶段：**迭代 6「生产化收尾」已完成并归档**（6a `add-api-production`、6b-1 `add-metrics`、6b-2 `add-log-alerting` 于 2026-12-14 归档；6c `add-release-drill` 于 2026-12-15 归档至 `openspec/changes/archive/2026-12-15-add-release-drill/`，主 spec `release-process` 已同步）。6c 固化发布顺序（备份并校验 → 非 dirty → expand 迁移 → 新镜像 → 健康/冒烟）与“切旧镜像保留新 schema”的回滚策略，并用 `000010_tags` 做了一次性隔离环境的 9→10 升级、旧镜像兼容 schema 10、回滚/再前滚与故障注入演练（记录见 [docs/drills/2026-12-14-release-upgrade-rollback.md](docs/drills/2026-12-14-release-upgrade-rollback.md)，操作见 runbook §3.6 与 deploy/README §3–§4）。最近一次业务迁移为迭代 5「标签系统」`000010_tags`（已归档 `openspec/changes/archive/2026-12-14-add-tags/`）：文章按名字自动创建/复用标签、`GET /api/v1/posts?tag=` 单标签筛选、公开 `GET /api/v1/tags`，详情与列表返回 `tags`；全量 1615 次 RUN 零失败，并发/故障回滚/10 万数据量 `EXPLAIN` 验收通过，`tags`、`posts`、`production-baseline` 主 specs 已同步。迭代 4.5b「邮箱验证」已实现并归档（2026-12-13，`openspec/changes/archive/2026-12-13-add-email-verification/`，迁移 000009）：注册改发一次性验证链接，未验证账号登录返回 403/`40301`。迭代 4.5a「异步邮件/通知」已完成并归档（2026-12-11，迁移 000008）：四类事件在业务事务里写 `notification_deliveries` + `outbox`，经 `outbox-relay → Kafka → mail-worker → SMTP` 异步发送；失败 1m/5m/15m 重试，耗尽进 DLQ。迭代 4「用户体系」已于 2026-12-10 归档（`openspec/changes/archive/2026-12-10-add-user-system/`，迁移 000007）：昵称/头像绑定（复用 `file-upload` 的 `avatar_file_id`）、DB 权威角色与 `RequireAdmin`、改密码（`token_version` 全失效）、评论默认 pending + 管理员审核队列、admin 改删任意文章、详情缓存命中实时补作者资料。迭代 3.5「文件上传、HLS 与转码 Kafka」已归档（2026-12-08）；迭代 3、2、1 与用户数据访问收口、审计修复均已归档。

迭代 4 任务 1.1–9.9 已全部完成（迁移、模型、repository、service、handler、审核队列、缓存一致性、文件服务关闭 503、SIGTERM 在途写回归、TESTING 文档、权限矩阵、审核并发、头像对抗、迁移生命周期、10 万/20 万数据量 `EXPLAIN`、依赖故障、`request_id` 可观测性与测试报告），规格已同步为 `user-profile`、`comment-moderation`、`user-auth`、`posts`、`comments`、`user-data-access`、`production-baseline` 七个主规格。迭代 4.5b「邮箱验证」已完成注册/验证/重发/门禁四条链路与测试矩阵，并于 2026-12-13 归档；迭代 5「标签系统」已完成并归档（迁移/模型、repository 事务与筛选、service 归一化/缓存、HTTP DTO 与 `GET /tags`、集成/并发/故障回滚/数据量验收、测试报告与主 specs 同步）；迭代 7 的日志 Kafka 缓冲作为后续独立 change。迭代 7「并发与高负载专项」已排入 [docs/roadmap.md](docs/roadmap.md)，现迭代 6 已完成，可进入迭代 7。

## 文档

| 文档 | 内容 |
|---|---|
| [docs/requirements.md](docs/requirements.md) | 作业要求映射、功能与非功能需求 |
| [docs/architecture.md](docs/architecture.md) | 技术选型、分层、部署与请求链路、并发设计 |
| [docs/learning-map.md](docs/learning-map.md) | 四类代码骨架（请求链路、后台循环、条件更新、接口 + fake）、归类方法与 Kafka 常见问题（食堂版） |
| [docs/upload-flow.md](docs/upload-flow.md) | 视频上传全链路：presign → 直传 → complete → outbox → Kafka → 转码 → 播放 |
| [docs/mail-flow.md](docs/mail-flow.md) | 邮件通知全链路：业务事务 → outbox → relay → Kafka → mail-worker → SMTP |
| [docs/kafka-lab.md](docs/kafka-lab.md) | Kafka 本地复现手册：分区、lag、竞争消费、重复消费、rebalance、分区倾斜、消息过期，含命令与实测输出 |
| [docs/logging-flow.md](docs/logging-flow.md) | 日志全链路时序图（请求日志、异步队列、丢弃上报、关闭排空） |
| [docs/views-flow.md](docs/views-flow.md) | 浏览量全链路图（Get、内存计数、定时批量落库、停机清空） |
| [docs/database.md](docs/database.md) | ER 图、表结构、Schema 演进、迁移规范 |
| [docs/environment.md](docs/environment.md) | Viper 配置、环境变量与工具清单 |
| [docs/runbook.md](docs/runbook.md) | 开发 / 测试 / 生产环境的启动、发布与回滚、验证与排错命令 |
| [docs/observability.md](docs/observability.md) | 指标、日志采集（Alloy → Loki → Grafana）与告警栈配置 |
| [docs/observability-flow.md](docs/observability-flow.md) | 可观测性全链路：服务间谁拉谁推、stdout 日志如何进 Loki、告警如何发邮件 |
| [docs/drills/2026-12-14-observability-alerting.md](docs/drills/2026-12-14-observability-alerting.md) | 可观测性与告警本地演练记录 |
| [docs/drills/2026-12-14-release-upgrade-rollback.md](docs/drills/2026-12-14-release-upgrade-rollback.md) | 发布升级与回滚本地演练记录 |
| [docs/api.md](docs/api.md) | 接口清单、请求/响应、冒烟脚本 |
| [docs/errors.md](docs/errors.md) | 全局错误码、401 两种语义、登录/鉴权错误矩阵 |
| [docs/testing.md](docs/testing.md) | 测试分层与每轮测试用例 |
| [docs/adversarial-checklist.md](docs/adversarial-checklist.md) | 新功能反面/暴力场景反查清单（并发、数据量、生命周期、权限、坏输入、依赖故障） |
| [docs/timing.md](docs/timing.md) | 跨层时序：双写、缓存回填、超时预算、关闭顺序等 15 类问题、失败轨迹与验证方法 |
| [docs/test-report.md](docs/test-report.md) | 最近一次全量自动化测试报告（2026-12-14） |
| [docs/request-chain.html](docs/request-chain.html) | 公开请求全链路图（限流 → 布隆 → 缓存 → 数据库，含数据轨迹与边界） |
| [docs/bugs.md](docs/bugs.md) | 项目踩坑记录与排查模板（现象 / 原因 / 解法） |
| [docs/roadmap.md](docs/roadmap.md) | 迭代路线与交付节点 |

## 快速开始

```bash
docker compose up -d --wait db     # 起 PostgreSQL（必需）
docker compose up -d --wait redis  # 起 Redis（可选；不起时缓存降级为直查数据库）
make migrate-up                   # 执行迁移建表（首次或拉取新迁移后）
go run .                          # 起应用（或 air 热重载）

# 转码链路（可选）：Kafka → relay → worker → R2/HLS
make kafka-up                     # Kafka + kafka-init（宿主 19092，避开 kafka-lab）
make worker                       # 构建并启动 transcode-worker
make outbox-relay                 # 构建并启动 outbox-relay

# 邮件链路（可选）：Mailpit + mail-worker；收信 UI http://localhost:8025
make mail-worker                  # 构建并启动 mailpit + mail-worker（先 make kafka-up）
```

需要覆盖默认配置时，先复制模板再导入（`.env` 不入库）：

```bash
cp .env.example .env
set -a; source .env; set +a
```

测试、生产模拟与排错见 [docs/runbook.md](docs/runbook.md)。

热重载（可选）：`go install github.com/air-verse/air@latest` 安装一次，之后在项目根目录运行 `~/go/bin/air` 代替 `go run .`；详见 runbook 1.3。

## 接口清单

统一前缀 `/api/v1`；公开组的登录/注册与读接口按 IP 限流，上传组按用户限流（见 [docs/api.md](docs/api.md)）。

| 方法 | 路径 | 认证 | 说明 |
|---|---|---|---|
| GET | `/healthz` | 否 | 健康检查，不在 `/api/v1` 下 |
| POST | `/api/v1/register` | 否 | 注册 |
| POST | `/api/v1/login` | 否 | 登录，返回 JWT |
| GET | `/api/v1/posts?page=&size=&q=&tag=` | 否 | 公开列表：分页 + 标题搜索 + 标签筛选，仅已发布 |
| GET | `/api/v1/tags` | 否 | 标签列表：名称 + 已发布文章数 |
| GET | `/api/v1/posts/hot?limit=` | 否 | 热门文章，按 `view_count` 近似 Top N |
| GET | `/api/v1/posts/:id` | 否 | 文章详情（Redis 缓存，故障时直查） |
| POST | `/api/v1/posts` | 是 | 创建文章，可带 `tags` |
| PUT | `/api/v1/posts/:id` | 是 | 更新，仅作者；`tags` 支持不改/清空/整体替换 |
| DELETE | `/api/v1/posts/:id` | 是 | 软删除，仅作者 |
| PATCH | `/api/v1/posts/:id/publish` | 是 | 草稿发布，重复发布幂等 |
| GET | `/api/v1/users/me/posts?page=&size=` | 是 | 作者列表，含草稿 |
| GET | `/api/v1/users/me/posts/:id` | 是 | 作者详情，含草稿 |
| GET | `/api/v1/users/me` | 是 | 当前用户资料（八字段） |
| PUT | `/api/v1/users/me` | 是 | 更新昵称 / 绑定或更换头像 |
| DELETE | `/api/v1/users/me/avatar` | 是 | 解绑头像，无头像幂等 200 |
| PUT | `/api/v1/users/me/password` | 是 | 修改密码，旧 token 全部失效 |
| GET | `/api/v1/posts/:id/comments?page=&size=` | 否 | 评论列表，分页 |
| POST | `/api/v1/posts/:id/comments` | 是 | 发表评论（默认 `pending`，审核通过后公开） |
| DELETE | `/api/v1/comments/:id` | 是 | 删除评论，仅评论作者 |
| GET | `/api/v1/admin/comments/pending?page=&size=` | 是（admin） | 待审评论队列，分页 |
| PATCH | `/api/v1/admin/comments/:id/status` | 是（admin） | 审核评论：`approved` / `rejected`，重复审核 409 |

分页响应用六字段信封（`items/total/page/size/total_pages/has_next`），默认 `page=1&size=10`，`size` 上限 100。请求/响应示例与错误码见 [docs/api.md](docs/api.md)、[docs/errors.md](docs/errors.md)。

**迭代 3.5 文件接口**（已实现，见 `openspec/changes/archive/2026-12-08-add-file-upload/`）：`POST /api/v1/uploads/presign`、`POST /api/v1/uploads/{id}/complete`、`GET /api/v1/files/{id}`、`GET /api/v1/files/{id}/download`、`GET /api/v1/files/{id}/stream`、`DELETE /api/v1/files/{id}`、`GET /api/v1/files/{id}/hls/index.m3u8`。全部需要登录且只允许本人访问（他人文件一律 404）；文件字节经预签名 URL 直传/直读 R2，后端不代理；manifest 里的切片改写为短时签名 URL。

## 功能规格（OpenSpec）

功能级需求与验收场景用 [OpenSpec](https://github.com/Fission-AI/OpenSpec) 管理，放在 `openspec/`；总体设计仍在 `docs/`。

```bash
openspec list --specs                        # 已归档的能力规格
openspec show user-auth                      # 查看注册规格
openspec list                                # 进行中的变更
```

当前状态：`add-user-registration` 已完成并归档为 `openspec/specs/user-auth/`（2026-11-28）。`add-user-login` 已完成并归档（2026-11-29）。`add-post-crud` 已完成并归档（2026-11-30）：规格并入 `openspec/specs/posts/`，5 个文章接口、作者校验与端到端冒烟全部通过。`harden-user-data-access` 已完成并归档（2026-12-01）：`UserPublic` 类型隔离、`repository/` 层与 context 贯通，规格并入 `openspec/specs/user-data-access/`。`fix-audit-findings` 已完成并归档（2026-12-02）：并发丢更新、`(created_at, id)` 索引、gin 运行模式、trusted proxies、启动校验、`make test` 守卫、`.env` 脱管；posts 增量并入 `openspec/specs/posts/`，并新建 `openspec/specs/runtime-hardening/`。迭代 1 的 `add-comments-and-production-baseline` 已完成并归档（2026-12-02）：评论接口、版本化迁移、迁移测试、测试建库约定、Request-ID、slog 结构化日志、统一 404/405/panic、`/healthz`、优雅关闭与 HTTP 超时；规格并入 `openspec/specs/comments/` 与 `openspec/specs/production-baseline/`。迭代 2 的 `add-post-lifecycle` 已完成并归档（2026-12-04）：draft/published 状态机、发布、软删除、浏览量内存计数与批量落库、异步访问日志、优雅关闭与关闭顺序；规格并入 `openspec/specs/posts/` 与 `openspec/specs/production-baseline/`。迭代 3 的 `add-scale-and-query` 已完成并归档（2026-12-05）：分页、搜索、热门、查询索引、Redis 缓存、布隆过滤与 IP 限流；规格并入 `openspec/specs/posts/`、`openspec/specs/comments/` 与 `openspec/specs/production-baseline/`。迭代 3.5 的 `add-file-upload` 已完成并归档（2026-12-08）：规格并入 `openspec/specs/file-upload/` 与 `openspec/specs/video-hls/`。迭代 4 的 `add-user-system` 已完成并归档（2026-12-10）：任务 1.1–9.9 全部完成，规格并入 `openspec/specs/user-profile/`、`openspec/specs/comment-moderation/`、`openspec/specs/user-auth/`、`openspec/specs/posts/`、`openspec/specs/comments/`、`openspec/specs/user-data-access/` 与 `openspec/specs/production-baseline/`。`add-notification-pipeline` 已完成并归档（2026-12-11）：规格并入 `openspec/specs/notification-delivery/`、`user-auth`、`user-profile`、`comment-moderation` 与 `production-baseline`。`add-email-verification`（迭代 4.5b，邮箱验证）已完成并归档（2026-12-13）：规格并入 `openspec/specs/email-verification/`、`user-auth`、`notification-delivery` 与 `production-baseline`。`add-tags`（迭代 5，标签系统）已完成并归档（2026-12-14）：规格并入 `openspec/specs/tags/`、`posts` 与 `production-baseline`。`add-api-production`、`add-metrics`、`add-log-alerting` 已完成并归档（2026-12-14）：规格并入 `api-documentation`、`cross-origin-access`、`runtime-observability`、`log-pipeline` 与 `alerting`。6c `add-release-drill` 已完成并归档（2026-12-15）：真实演练与文档已交付，新增主 spec `openspec/specs/release-process/`。后续独立变更：`add-log-pipeline`（迭代 7，日志 Kafka 缓冲）。

## 实施状态

- **迭代 1（已归档，2026-12-02）**：评论 CRUD、版本化迁移（`000001_baseline`–`000003_posts_created_at_id`）、Request-ID、slog 结构化日志、统一 404/405/panic、`/healthz`、优雅关闭与 HTTP 超时已完成，冒烟与测试报告已补齐；规格见 `openspec/specs/comments/` 与 `openspec/specs/production-baseline/`
- **迭代 2（已归档，2026-12-04）**：草稿/发布状态机、软删除、浏览量内存计数与批量落库、异步访问日志、请求超时、GORM 请求级日志、连接池有界、日志排空超时与关闭顺序；规格见 `openspec/specs/posts/` 与 `openspec/specs/production-baseline/`
- **迭代 3（已完成，已归档 2026-12-05）**：`add-scale-and-query` 已完成文章/作者/评论分页、标题搜索、热门文章、查询索引迁移 000005、Redis 缓存（TTL 抖动 + 负缓存 + singleflight + 布隆过滤）、按 IP 令牌桶限流；第 9 节集成与对抗性验收通过。已知边界：分页基于 `OFFSET`（深分页会变慢，未引入游标）；热门按内存计数的 `view_count` 近似排序（最多滞后一个落库周期）；限流器是进程内 `map`，仅在单实例语义下准确（多实例各自计数，NAT 共享 IP 会互相影响）
- **迭代 3.5（已完成，已归档 2026-12-08）**：`add-file-upload` 完成预签名直传 R2（`Content-Length` 约束实际字节数）、`files` 状态机与校验/配额、`video_transcodes` + 事务性 `outbox`、Kafka `video.transcode.jobs`/DLQ、独立 `transcode-worker`（ffmpeg 单码率 HLS、进程组 kill、磁盘检查）、outbox relay（SKIP LOCKED、stale 回收、部分索引）、HLS manifest 签名改写与切片数上限、上传组 3s/30s 分组超时与按用户限流；迁移 000006。13.1–13.7 集成与对抗性验收全部通过；规格见 `openspec/specs/file-upload/`、`openspec/specs/video-hls/` 与 `openspec/specs/production-baseline/`
- **迭代 4（已完成，已归档 2026-12-10）**：`add-user-system` 迁移 000007 完成——资料八字段（注册/登录/查询共用）、昵称与头像绑定（同事务写 `users` + `files.attached_at`，换头像后清理旧文件）、DB 权威 `role` 与 `RequireAdmin`（不进 JWT，改库后下一请求生效）、改密码（`token_version + 1` 使旧 token 全失效）、评论默认 `pending` + 管理员分页审核队列、admin 改删任意文章、详情缓存命中用一条 `posts JOIN users` 实时补 `view_count` 与作者昵称/头像（改资料无需删缓存）、文件服务关闭时头像绑定返回 503；第 9 组权限矩阵、审核并发、头像对抗、迁移生命周期、10 万/20 万数据量 `EXPLAIN`、依赖故障与 `request_id` 可观测性验收全部通过，测试报告见 [docs/test-report.md](docs/test-report.md) 第 9 节；已知边界：`count(*)` 在 20 万 pending 下约 20 ms、迁移恢复为手工演练、异步日志队列本轮未复测
- **迭代 4.5a（已完成，已归档 2026-12-11）**：`add-notification-pipeline` 完成迁移 000008 `notification_deliveries`、四类事件登记（`event_id` 唯一去重、与业务同事务）、`pkg/mailer`（接口 + SMTP + 四类模板 + fake）、独立 `mail-worker`（Claim → 渲染 → SMTP → MarkSent，1m/5m/15m 重试、4 次耗尽进 DLQ、stale 回收、保留期清理、双 context 停机）、outbox relay 复用与新 topic、`mail_*`/`smtp_*` 配置与校验、根 compose 的 `mailpit`/`mail-worker`、部署 compose 与 Makefile 入口、runbook/mail-flow 文档；集成验收覆盖四类邮件实收、SMTP/Kafka 停机、强杀 stale、100 万行 EXPLAIN、日志脱敏，全量 635 顶层用例 0 失败。规格见 `openspec/specs/notification-delivery/`。唯一未验证项：compose 内 Mailpit 镜像因 Docker Hub 不可达未拉取，收信用宿主机二进制替代
- **迭代 4.5b（已完成，已归档 2026-12-13）**：`add-email-verification` 完成迁移 000009（`users.email_verified_at` 存量回填 + `email_verification_tokens` 部分唯一索引）、注册事件切换为 `register_verify`、token 只存 SHA-256 哈希且由 mail-worker 发送时生成/轮换、`GET /auth/verify-email` 单次消费、`POST /auth/resend-verification`（邮箱+密码校验、60 秒数据库冷却 + Redis SetNX）、未验证登录 403/`40301`；service 与 handler 均有成功/失败/并发用例，全量测试 0 失败。规格并入 `openspec/specs/email-verification/`、`user-auth`、`notification-delivery`、`production-baseline`
- **迭代 5（已完成，已归档 2026-12-14）**：`add-tags` 迁移 000010 新增 `tags`（`name` 唯一）与 `post_tags`（复合主键、双外键级联、`tag_id` 索引）；创建/更新文章在同一事务内按名字 upsert 标签、更新语义 `nil`/`[]`/非空三态、每篇最多 5 个；公开列表支持 `?tag=` 精确筛选、`GET /api/v1/tags` 返回已发布文章数、详情/列表/热门与缓存快照均含 `tags`；集成、并发 upsert/replace、故障回滚、10 万数据量 `EXPLAIN` 与可见性验收通过，全量 1615 次 RUN 0 失败。规格并入 `openspec/specs/tags/`、`posts` 与 `production-baseline`
- **迭代 6a（已完成，已归档 2026-12-14）**：`add-api-production` 完成 Swagger 文档生成与托管、CORS 允许列表、`TRUSTED_PROXIES` 配置化与配置启动校验；规格并入 `api-documentation`、`cross-origin-access` 与 `production-baseline`
- **迭代 6b-1（已完成，已归档 2026-12-14）**：`add-metrics` 完成独立 `9091/metrics` 端点、核心 HTTP/DB/日志队列指标与 5 分钟 `heartbeat`；规格并入 `runtime-observability`
- **迭代 6b-2（已完成，已归档 2026-12-14）**：`add-log-alerting` 完成 Alloy → Loki → Grafana 日志链路、Prometheus 抓取与 Alertmanager 邮件告警；五条告警本地演练触发与恢复，观测端口只绑回环；规格并入 `log-pipeline` 与 `alerting`，记录见 [docs/drills/2026-12-14-observability-alerting.md](docs/drills/2026-12-14-observability-alerting.md)
- **迭代 6c（已完成，已归档 2026-12-15）**：`add-release-drill` 新增并同步主 spec `release-process`，固化发布顺序、expand 迁移兼容性、保留新 schema 的切镜像回滚与演练隔离要求；在独立 project/库/18080 端口完成 `000010_tags` 9→10 升级、旧镜像兼容 schema 10、回滚/再前滚与故障注入演练并清理；更新 runbook §3.6、deploy/README §3–§4，记录见 [docs/drills/2026-12-14-release-upgrade-rollback.md](docs/drills/2026-12-14-release-upgrade-rollback.md)
- **用户数据访问收口（2026-12-01，已归档）**：`UserPublic` 类型隔离、`repository/` 数据访问层、SQL 列投影与 context 透传；`Preload("User")` 只出现在 `repository/`，规格见 `openspec/specs/user-data-access/`
- **审计修复（2026-12-02，已归档）**：并发丢更新、`(created_at, id)` 列表索引、gin release 模式、`SetTrustedProxies(nil)`、启动配置校验、`make test` 守卫、`.env` 不再入库；规格并入 `openspec/specs/posts/` 并新建 `openspec/specs/runtime-hardening/`
- 运行说明见 [docs/runbook.md](docs/runbook.md)；测试结果见 [docs/test-report.md](docs/test-report.md)；每轮更新本文件

## 目录结构

```text
homework4/
├── main.go                  # 信号 + 退出码
├── internal/app/            # 启动编排、依赖装配、HTTP 生命周期、结构检查
├── internal/metrics/        # Prometheus 指标注册与 9091 /metrics 独立端点
├── config/                  # Viper 配置：config.go + dev/prod yaml
├── db/                      # PostgreSQL 连接（迭代 1 起不再 AutoMigrate）
├── migrations/              # 版本化 SQL 迁移（已实现 000001–000010）+ 嵌入入口
├── cmd/migrate/             # 迁移命令（up / down / version / force）
├── cmd/outbox-relay/        # outbox → Kafka 发布循环（SKIP LOCKED、stale 回收、7 天清理）
├── cmd/transcode-worker/    # Kafka 消费 + ffprobe/ffmpeg + HLS 上传 R2
├── cmd/mail-worker/         # Kafka 消费 + 模板渲染 + SMTP 发送 + stale/清理 janitor
├── models/                  # GORM 模型（User、UserPublic、Post、Tag、Comment、File、VideoTranscode、Outbox、NotificationDelivery）
├── repository/              # 数据访问层：用户/文章/标签/评论/文件/转码/outbox/通知，公开列投影 + ErrNotFound 翻译 + context
├── service/                 # 业务逻辑：auth、user、post、tag、comment、file、janitor、validate、errors
├── handlers/                # HTTP 层：请求绑定、DTO、错误映射（auth/user/post/tag/comment/upload）
├── middleware/              # Gin 中间件：BodyLimit、RequireAuth、RequireAdmin、RequestID、AccessLog、Recovery、Timeout、RateLimit（含按用户 key）
├── router/                  # gin.Engine、全局中间件、路由注册（public/protected/admin/upload 分组）
├── pkg/
│   ├── response/            # 统一响应结构（code/message/data/request_id）
│   ├── logger/              # log/slog 初始化与 context 传递
│   ├── logqueue/            # 有界异步日志队列：满则丢弃并计数
│   ├── counter/             # 浏览量进程内计数（含待落盘量）
│   ├── pagination/          # 统一分页参数归一化与 Page[T] 信封
│   ├── cache/               # Redis 缓存：Get/Set/Del、负缓存 key、Noop 降级
│   ├── bloom/               # 已发布文章 ID 布隆过滤器（单实例，故障降级）
│   ├── kafka/               # franz-go producer/consumer + kafkatest.Fake
│   ├── mailer/              # Mailer 接口、SMTP 实现、四类模板、mailertest.Fake
│   ├── storage/             # S3/R2 抽象：预签名、流式读写、Disabled 降级
│   ├── requestid/           # Request-ID 共享上下文键
│   └── token/               # JWT 签发与解析（登录迭代）
├── smoke/                   # 端到端冒烟测试（//go:build smoke，需先起服务）
├── docs/                    # 设计、运行手册、错误码、测试报告
├── openspec/
│   ├── specs/               # 已归档的能力规格（user-auth、user-profile、user-data-access、runtime-hardening、posts、tags、comments、comment-moderation、production-baseline、file-upload、video-hls、email-verification、notification-delivery、api-documentation、cross-origin-access、runtime-observability、log-pipeline、alerting、release-process）
│   └── changes/             # 进行中的变更与 archive/ 归档（最新 2026-12-15-add-release-drill；迭代 6 已全部归档）
├── Makefile                 # 常用命令：migrate-up / test / verify / db-drill / seed-large / kafka-up / worker / outbox-relay / mail-worker
├── Dockerfile               # 多阶段构建：api / relay / worker / mail-worker / build
├── deploy/                  # VPS Compose、发布/回滚/备份脚本、Caddy 与观测栈共享配置
├── docs/drills/             # 可观测性与发布升级/回滚演练记录
├── docker-compose.yml       # db / redis / kafka / kafka-init / outbox-relay / transcode-worker / mailpit / mail-worker
├── scripts/                 # 迁移演练、10 万条造数、测试矩阵门禁、SIGTERM 生命周期验收
├── .env.example             # 环境变量模板
├── go.mod / go.sum          # 模块与依赖
└── README.md                # 本文件
```

分层方向：`handlers → service → repository → models/GORM`；`main` 只负责信号与退出码，`internal/app` 负责装配与生命周期；`pkg/` 放不依赖上层的公共代码。`blog`、`tmp/`、`coverage.out` 是本地构建/测试产物，不提交。
