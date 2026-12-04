# Blog 后端 — 设计文档

Gin + GORM + PostgreSQL 的博客后端，按迭代演进。当前阶段：**迭代 2「文章生命周期」进行中**（`openspec/changes/add-post-lifecycle`）：draft/published 状态机、发布与作者入口、软删除、文章响应 9 字段、异步访问日志、请求超时、GORM 请求级日志与连接池有界已落地；浏览量接入（5.2）、停机排空与关闭顺序（5.3）、架构/环境文档同步（5.9）已完成；第 6 节集成与对抗性验收待做。迭代 1 评论与生产基线已全部实现并归档（2026-12-02）；迭代 0（注册、登录、鉴权、文章 CRUD）已完成；用户数据访问收口（`UserPublic` + `repository/`）与一轮审计修复（并发、索引、运行时配置）已归档。迭代 7「并发与高负载专项」已排入 [docs/roadmap.md](docs/roadmap.md)，在迭代 0–6 完成后进行。

## 文档

| 文档 | 内容 |
|---|---|
| [docs/requirements.md](docs/requirements.md) | 作业要求映射、功能与非功能需求 |
| [docs/architecture.md](docs/architecture.md) | 技术选型、分层、部署与请求链路、并发设计 |
| [docs/logging-flow.md](docs/logging-flow.md) | 日志全链路时序图（请求日志、异步队列、丢弃上报、关闭排空） |
| [docs/views-flow.md](docs/views-flow.md) | 浏览量全链路图（Get、内存计数、定时批量落库、停机清空） |
| [docs/database.md](docs/database.md) | ER 图、表结构、Schema 演进、迁移规范 |
| [docs/environment.md](docs/environment.md) | Viper 配置、环境变量与工具清单 |
| [docs/runbook.md](docs/runbook.md) | 开发 / 测试 / 生产环境的启动、验证与排错命令 |
| [docs/api.md](docs/api.md) | 接口清单、请求/响应、冒烟脚本 |
| [docs/errors.md](docs/errors.md) | 全局错误码、401 两种语义、登录/鉴权错误矩阵 |
| [docs/testing.md](docs/testing.md) | 测试分层与每轮测试用例 |
| [docs/adversarial-checklist.md](docs/adversarial-checklist.md) | 新功能反面/暴力场景反查清单（并发、数据量、生命周期、权限、坏输入、依赖故障） |
| [docs/test-report.md](docs/test-report.md) | 迭代 0–1 注册、登录、文章、评论与生产基线的测试报告（用例、实际响应、结果） |
| [docs/bugs.md](docs/bugs.md) | 项目踩坑记录与排查模板（现象 / 原因 / 解法） |
| [docs/roadmap.md](docs/roadmap.md) | 迭代路线与交付节点 |

## 快速开始

```bash
docker compose up -d --wait db   # 起数据库
make migrate-up                   # 执行迁移建表（首次或拉取新迁移后）
go run .                          # 起应用（或 air 热重载）
```

需要覆盖默认配置时，先复制模板再导入（`.env` 不入库）：

```bash
cp .env.example .env
set -a; source .env; set +a
```

测试、生产模拟与排错见 [docs/runbook.md](docs/runbook.md)。

热重载（可选）：`go install github.com/air-verse/air@latest` 安装一次，之后在项目根目录运行 `~/go/bin/air` 代替 `go run .`；详见 runbook 1.3。

## 功能规格（OpenSpec）

功能级需求与验收场景用 [OpenSpec](https://github.com/Fission-AI/OpenSpec) 管理，放在 `openspec/`；总体设计仍在 `docs/`。

```bash
openspec list --specs                        # 已归档的能力规格
openspec show user-auth                      # 查看注册规格
openspec list                                # 进行中的变更
```

当前状态：`add-user-registration` 已完成并归档为 `openspec/specs/user-auth/`（2026-11-28）。`add-user-login` 已完成并归档（2026-11-29）。`add-post-crud` 已完成并归档（2026-11-30）：规格并入 `openspec/specs/posts/`，5 个文章接口、作者校验与端到端冒烟全部通过。`harden-user-data-access` 已完成并归档（2026-12-01）：`UserPublic` 类型隔离、`repository/` 层与 context 贯通，规格并入 `openspec/specs/user-data-access/`。`fix-audit-findings` 已完成并归档（2026-12-02）：并发丢更新、`(created_at, id)` 索引、gin 运行模式、trusted proxies、启动校验、`make test` 守卫、`.env` 脱管；posts 增量并入 `openspec/specs/posts/`，并新建 `openspec/specs/runtime-hardening/`。迭代 1 的 `add-comments-and-production-baseline` 已完成并归档（2026-12-02）：评论接口、版本化迁移、迁移测试、测试建库约定、Request-ID、slog 结构化日志、统一 404/405/panic、`/healthz`、优雅关闭与 HTTP 超时；规格并入 `openspec/specs/comments/` 与 `openspec/specs/production-baseline/`。进行中的变更：`add-post-lifecycle`（迭代 2，实施中）、`add-scale-and-query`（迭代 3，规划）、`add-user-system`（迭代 4，规划）。

## 实施状态

- **迭代 0（已归档）**：注册、登录、JWT 鉴权、文章 CRUD 全部完成，对应 `add-user-registration`、`add-user-login`、`add-post-crud`；冒烟与测试报告见 [docs/test-report.md](docs/test-report.md)
- **迭代 1（已归档，2026-12-02）**：评论 CRUD、版本化迁移（`000001_baseline`–`000003_posts_created_at_id`）、Request-ID、slog 结构化日志、统一 404/405/panic、`/healthz`、优雅关闭与 HTTP 超时已完成，冒烟与测试报告已补齐；规格见 `openspec/specs/comments/` 与 `openspec/specs/production-baseline/`
- **迭代 2（进行中）**：`add-post-lifecycle` 已完成迁移 000004、repository/service 可见性与发布、handler/路由/文档、异步访问日志、请求超时、GORM 请求级日志、连接池有界、浏览量内存计数与批量落库、日志排空超时与关闭顺序；剩余第 6 节集成与对抗性验收（6.1–6.13）
- **用户数据访问收口（2026-12-01，已归档）**：`UserPublic` 类型隔离、`repository/` 数据访问层、SQL 列投影与 context 透传；`Preload("User")` 只出现在 `repository/`，规格见 `openspec/specs/user-data-access/`
- **审计修复（2026-12-02，已归档）**：并发丢更新、`(created_at, id)` 列表索引、gin release 模式、`SetTrustedProxies(nil)`、启动配置校验、`make test` 守卫、`.env` 不再入库；规格并入 `openspec/specs/posts/` 并新建 `openspec/specs/runtime-hardening/`
- 运行说明见 [docs/runbook.md](docs/runbook.md)；测试结果见 [docs/test-report.md](docs/test-report.md)；每轮更新本文件

## 目录结构

```text
homework4/
├── main.go                  # 信号 + 退出码
├── internal/app/            # 启动编排、依赖装配、HTTP 生命周期、结构检查
├── config/                  # Viper 配置：config.go + dev/prod yaml
├── db/                      # PostgreSQL 连接（迭代 1 起不再 AutoMigrate）
├── migrations/              # 版本化 SQL 迁移（000001–000003 基线/评论/文章索引，000004 文章生命周期）+ 嵌入入口
├── cmd/migrate/             # 迁移命令（up / down / version / force）
├── models/                  # GORM 模型（User、UserPublic、Post、Comment）
├── repository/              # 数据访问层：用户/文章/评论查询收口，公开列投影 + ErrNotFound 翻译 + context
├── service/                 # 业务逻辑：auth、post、comment、validate、errors
├── handlers/                # HTTP 层：请求绑定、DTO、错误映射（auth/post/comment）
├── middleware/              # Gin 中间件：BodyLimit、RequireAuth、RequestID、AccessLog、Recovery、Timeout
├── router/                  # gin.Engine、全局中间件、路由注册
├── pkg/
│   ├── response/            # 统一响应结构（code/message/data/request_id）
│   ├── logger/              # log/slog 初始化与 context 传递
│   ├── logqueue/            # 有界异步日志队列：满则丢弃并计数
│   ├── counter/             # 浏览量进程内计数（含待落盘量）
│   ├── requestid/           # Request-ID 共享上下文键
│   └── token/               # JWT 签发与解析（登录迭代）
├── smoke/                   # 端到端冒烟测试（//go:build smoke，需先起服务）
├── docs/                    # 设计、运行手册、错误码、测试报告
├── openspec/
│   ├── specs/               # 已归档的能力规格（user-auth、posts、user-data-access、runtime-hardening、comments、production-baseline）
│   └── changes/             # 进行中的变更（add-post-lifecycle、add-scale-and-query、add-user-system）与 archive/ 归档
├── Makefile                 # 常用命令：make migrate-up / make test / make test-unit / make verify
├── docker-compose.yml       # PostgreSQL（后续加 Redis）
├── .env.example             # 环境变量模板
├── go.mod / go.sum          # 模块与依赖
└── README.md                # 本文件
```

分层方向：`handlers → service → repository → models/GORM`；`main` 只负责信号与退出码，`internal/app` 负责装配与生命周期；`pkg/` 放不依赖上层的公共代码。`blog`、`tmp/`、`coverage.out` 是本地构建/测试产物，不提交。

## 迭代 0 实现清单（已完成）

1. [x] `models/models.go`：`User`（username/email 唯一、password 存 bcrypt）、`Post`（user_id 外键索引）
2. [x] `pkg/response`：统一响应结构 + 成功/错误封装
3. [x] `config/`：Viper 读取 `config.dev.yaml`，环境变量可覆盖
4. [x] `main.go` 里调用 `db.AutoMigrate(&models.User{}, &models.Post{})`（迭代 1 已替换为版本化迁移）
5. [x] `service/auth.go`：注册（归一化、校验、bcrypt、唯一冲突映射）+ 测试
6. [x] `service/auth.go`：登录、JWT 签发（含 `POST /api/v1/login` 与 handler 测试）
7. [x] `service/post.go`：创建/列表/详情/更新/删除，更新删除校验作者
8. [x] `handlers/` + `router/`：参数绑定、响应 DTO、错误映射、`POST /api/v1/register` 注册
9. [x] `main.go` 装配完成，冒烟通过（201/409/400，见 `docs/test-report.md`）
10. [x] 按 `docs/api.md` 跑通完整冒烟（登录、文章依赖第 6、7 项）

迭代 1 已把 AutoMigrate 换成版本化迁移，并完成评论、可观测基线、`/healthz`、优雅关闭、迁移测试与测试建库约定，冒烟与测试报告已补齐，归档见 `openspec/changes/archive/2026-12-02-add-comments-and-production-baseline/tasks.md`。
