# Blog 后端

Gin + GORM + PostgreSQL + Redis + Kafka 的博客后端，按迭代 0–7 逐步演进。覆盖用户与权限、文章/标签/点赞、评论审核、文件上传与 HLS、异步邮件与转码、可观测性、发布演练与并发压测。

当前状态（2026-12-15）：**迭代 7「并发与高负载」已完成并归档**，包括压测基线、分片计数、详情并发聚合、缓存一致性、限流加固、异步事件队列、点赞分片、Kafka 日志缓冲演练与最终压测报告；没有进行中的 OpenSpec 变更。

## 快速开始

```bash
docker compose up -d --wait db     # 起 PostgreSQL（必需）
docker compose up -d --wait redis  # 起 Redis（可选；不起时缓存降级为直查数据库）
make migrate-up                   # 执行迁移（000001–000011）
go run .                          # 启动 API，默认 :8080

# 需要覆盖默认配置时：
cp .env.example .env
set -a; source .env; set +a
```

开发环境 Swagger 默认开启：<http://localhost:8080/swagger/index.html>。

可选链路：

```bash
make kafka-up       # Kafka + 业务 topic
make outbox-relay   # outbox → Kafka
make worker         # transcode-worker：转码并生成 HLS
make mail-worker    # Mailpit（:8025）+ mail-worker，先 make kafka-up
```

测试、发布与排错见 [docs/runbook.md](docs/runbook.md)。热重载可安装 `air` 后运行 `~/go/bin/air` 代替 `go run .`。

## 核心能力

- **用户与权限**：注册、登录 JWT、邮箱验证（未验证登录 403/`40301`）、昵称/头像/改密、数据库权威角色与 `RequireAdmin`。
- **内容与互动**：文章草稿/发布/软删除、标签与筛选、分页/标题搜索/热门文章、评论默认 `pending` + 管理员审核队列、文章点赞。
- **缓存与高并发**：Redis 详情缓存（TTL 抖动、负缓存、singleflight、`cacheEpoch` 回填保护）、布隆过滤、IP/按用户令牌桶限流、16 分片浏览量/点赞计数与批量落库、异步事件队列、有界日志队列。
- **文件与异步链路**：R2 预签名直传、文件校验/配额、事务性 outbox → Kafka → 转码 worker / 邮件 worker（重试与 DLQ）、HLS manifest 签名改写。
- **可观测与交付**：Prometheus `:9091/metrics`（API 与 worker 指标/心跳/积压）、Swagger、CORS、Alloy → Loki → Grafana 日志、Alertmanager 告警、发布升级/回滚演练、Kafka 日志缓冲演练。
- **质量保障**：版本化迁移与 up/down 测试、并发 `-race`、goleak 生命周期检查、测试矩阵与包级测试门禁、压测/pprof 脚本。

## 接口

统一前缀 `/api/v1`；请求/响应示例与错误码见 [docs/api.md](docs/api.md)、[docs/errors.md](docs/errors.md)。

| 分组 | 认证 | 接口 |
|---|---|---|
| 健康检查 | 否 | `GET /healthz`（不在 `/api/v1` 下） |
| 认证 | 否 | `POST /api/v1/register`、`POST /api/v1/login`、`GET /api/v1/auth/verify-email?token=`、`POST /api/v1/auth/resend-verification` |
| 公开文章/标签 | 否 | `GET /api/v1/posts?page=&size=&q=&tag=`、`GET /api/v1/posts/hot?limit=`、`GET /api/v1/posts/:id`、`GET /api/v1/tags` |
| 文章管理 | 是 | `POST /api/v1/posts`、`PUT /api/v1/posts/:id`、`DELETE /api/v1/posts/:id`、`PATCH /api/v1/posts/:id/publish`、`GET /api/v1/users/me/posts`、`GET /api/v1/users/me/posts/:id`、`POST /api/v1/posts/:id/like` |
| 评论 | 部分 | `GET /api/v1/posts/:id/comments`（公开）、`POST /api/v1/posts/:id/comments`（登录）、`DELETE /api/v1/comments/:id`（登录） |
| 管理员 | admin | `GET /api/v1/admin/comments/pending`、`PATCH /api/v1/admin/comments/:id/status`；admin 也可更新/删除任意文章 |
| 用户资料 | 是 | `GET/PUT /api/v1/users/me`、`DELETE /api/v1/users/me/avatar`、`PUT /api/v1/users/me/password` |
| 上传与文件 | 是 | `POST /api/v1/uploads/presign`、`POST /api/v1/uploads/:id/complete`、`GET/DELETE /api/v1/files/:id`、`GET /api/v1/files/:id/download`、`GET /api/v1/files/:id/stream`、`GET /api/v1/files/:id/hls/index.m3u8` |

分页响应统一使用 `items/total/page/size/total_pages/has_next` 六字段信封，默认 `page=1&size=10`，`size` 上限 100。公开读、登录/注册按 IP 限流；上传组按用户限流。

## 文档

### 设计、流程与学习

| 文档 | 内容 |
|---|---|
| [docs/roadmap.md](docs/roadmap.md) | 迭代 0–7 路线、每轮状态与边界 |
| [docs/requirements.md](docs/requirements.md) | 作业要求映射、功能与非功能需求 |
| [docs/architecture.md](docs/architecture.md) | 技术选型、分层、部署、请求链路与并发设计 |
| [docs/database.md](docs/database.md) | ER 图、表结构、Schema 演进与迁移规范 |
| [docs/api.md](docs/api.md) / [docs/errors.md](docs/errors.md) | 接口清单与示例 / 错误码与鉴权错误矩阵 |
| [docs/environment.md](docs/environment.md) | Viper 配置、环境变量与工具清单 |
| [docs/upload-flow.md](docs/upload-flow.md) | 视频上传全链路：presign → 直传 → complete → outbox → Kafka → 转码 → 播放 |
| [docs/mail-flow.md](docs/mail-flow.md) / [docs/notification-cheatsheet.md](docs/notification-cheatsheet.md) | 邮件通知全链路 / 通知链路速查表 |
| [docs/logging-flow.md](docs/logging-flow.md) / [docs/views-flow.md](docs/views-flow.md) | 日志异步队列链路 / 浏览量计数与落库链路 |
| [docs/request-chain.html](docs/request-chain.html) | 公开请求全链路图（限流 → 布隆 → 缓存 → 数据库） |
| [docs/learning-map.md](docs/learning-map.md) / [docs/learning-notes.md](docs/learning-notes.md) | 代码骨架归类 / 迭代 2–7 基础设施复习笔记 |
| [docs/development-loop.md](docs/development-loop.md) | AI 编码闭环与交付证据要求 |

### 运维、测试与验收

| 文档 | 内容 |
|---|---|
| [docs/runbook.md](docs/runbook.md) | 开发 / 测试 / 生产启动、发布回滚、验证与排错 |
| [docs/observability.md](docs/observability.md) / [docs/observability-flow.md](docs/observability-flow.md) | 指标、日志采集与告警配置 / 全链路数据流 |
| [docs/kafka-lab.md](docs/kafka-lab.md) | Kafka 本地复现手册（分区、lag、重复消费、rebalance 等） |
| [docs/testing.md](docs/testing.md) | 测试分层、每轮测试用例与迭代 7 归档命令 |
| [docs/test-report.md](docs/test-report.md) | 最近一次全量自动化测试报告 |
| [docs/adversarial-checklist.md](docs/adversarial-checklist.md) | 并发、数据量、生命周期、权限、坏输入、依赖故障反查清单 |
| [docs/timing.md](docs/timing.md) | 跨层时序与失败轨迹（双写、缓存回填、超时、关闭顺序等） |
| [docs/bugs.md](docs/bugs.md) | 踩坑记录与排查模板 |
| [docs/benchmarks/2026-12-15-iteration7-baseline.md](docs/benchmarks/2026-12-15-iteration7-baseline.md) / [final.md](docs/benchmarks/2026-12-15-iteration7-final.md) | 迭代 7 压测基线与最终对比报告 |
| [docs/drills/](docs/drills/) | 可观测性告警、发布回滚、Kafka 日志缓冲、worker 观测演练记录 |
| [deploy/README.md](deploy/README.md) / [deploy/log-pipeline/README.md](deploy/log-pipeline/README.md) | VPS 发布部署 / Kafka 日志缓冲演练栈 |

## 常用命令

| 命令 | 作用 |
|---|---|
| `make migrate-up` / `make migrate-down N=1` / `make migrate-version` | 迁移执行、回滚、查看版本 |
| `TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' make test` | 全量 `-race` 测试（必须指向独立测试库，禁止使用开发库 `blog`） |
| `make test-unit` | 不依赖数据库的单元测试 |
| `make verify` / `make check-tests` / `make check-matrix ALL=1` | 提交流程门禁、包级测试与测试矩阵检查 |
| `make swagger` | 重新生成 `docs/swagger/` |
| `make bench` / `make bench-profile PROFILE=cpu\|heap\|block\|mutex` | 按需压测与 pprof（需独立测试库；产物在 `tmp/bench/`，不进 CI） |
| `make observability-config` / `make log-pipeline-config` | 观测栈与日志缓冲配置静态检查（不启动容器） |
| `make db-drill` / `make seed-large SEED_DATABASE_URL=...` | 迁移演练 / 生成 10 万文章 + 20 万评论数据 |

## 迭代与规格

| 迭代 | 主题 | 状态 |
|---|---|---|
| 0–1 | MVP + 评论与生产基线 | 已完成并归档；迭代 1 为作业交付点 |
| 2 | 文章生命周期、浏览计数、异步日志 | 已完成并归档 |
| 3 | 分页/搜索/热门、Redis 缓存、布隆、限流 | 已完成并归档 |
| 3.5 | 文件上传、HLS、转码 Kafka | 已完成并归档 |
| 4 | 用户资料、改密、角色、评论审核 | 已完成并归档（迁移 000007） |
| 4.5a / 4.5b | 异步邮件通知 / 邮箱验证 | 已完成并归档（迁移 000008 / 000009） |
| 5 | 标签系统 | 已完成并归档（迁移 000010） |
| 6 | Swagger、CORS、指标、日志告警、worker 观测、发布演练 | 已完成并归档 |
| 7 | 并发与高负载：压测基线、分片计数、详情聚合、缓存一致性、限流加固、事件队列、点赞分片、日志缓冲与最终压测 | 已完成并归档（迁移 000011） |

功能级需求与验收场景用 [OpenSpec](https://github.com/Fission-AI/OpenSpec) 管理，主规格位于 `openspec/specs/`（25 个 capability），历史变更归档在 `openspec/changes/archive/`：

```bash
openspec list --specs          # 查看主规格
openspec show post-likes       # 查看某个能力规格
openspec list                  # 当前无进行中变更
```

## 目录结构

```text
homework4/
├── main.go                    # 信号与退出码
├── cmd/                       # migrate / outbox-relay / transcode-worker / mail-worker
├── internal/                  # app 装配与生命周期、metrics、workerobs
├── config/                    # Viper 配置、dev/prod yaml
├── db/ migrations/ models/    # 连接、000001–000011 版本化迁移、GORM 模型
├── repository/ service/       # 数据访问层 / 业务逻辑
├── handlers/ middleware/ router/  # HTTP handler、中间件、路由与分组
├── pkg/                       # counter、eventqueue、logqueue、cache、bloom、kafka、mailer、storage 等
├── deploy/                    # VPS Compose、发布回滚脚本、observability、log-pipeline
├── docs/                      # 设计、流程、测试、benchmarks、drills、swagger
├── openspec/                  # 主规格 specs/ 与归档 changes/archive/
├── scripts/                   # 门禁、演练、造数、压测与观测配置校验脚本
├── Dockerfile                 # 多阶段构建：api / relay / worker / mail-worker
├── docker-compose.yml         # db / redis / kafka / outbox-relay / transcode-worker / mailpit / mail-worker
├── Makefile
└── .env.example
```

分层方向：`handlers → service → repository → models/GORM`；`main` 只负责信号与退出码，`internal/app` 负责装配与生命周期；`pkg/` 放不依赖上层的公共代码。`blog`、`tmp/`、`coverage.out` 是本地构建/测试产物，不提交。

## 已知边界

- 计数分片、限流器、布隆过滤器、事件去重与日志队列都是单实例进程内状态；多实例一致性与分布式锁不在当前范围。
- 浏览量与点赞数先记内存再定时批量落库，进程被 `kill -9` 会丢失一个 flush 周期内的未落库增量；正常停机会排空。
- 分页基于 `OFFSET`（深分页会变慢）；热门排序按批量落库后的 `view_count` 近似。
- Kafka 日志缓冲、观测栈与发布演练均在单机隔离环境验证，单节点 RF=1 不代表多副本高可用；部署与演练不复制真实密钥。
- 压测与 pprof 是单机测试库口径的对照材料，不代表生产容量或 SLA，也不进入 CI。
