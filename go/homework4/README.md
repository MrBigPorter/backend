# Blog 后端 — 设计文档

Gin + GORM + PostgreSQL 的博客后端，按迭代演进。当前阶段：**迭代 1 评论与可观测基线已实现**（评论 CRUD、版本化迁移、Request-ID、slog 结构化日志、统一 404/405/panic）；健康检查、优雅关闭、部分 handler 用例与评论冒烟待完成。迭代 0（注册、登录、鉴权、文章 CRUD）已完成。迭代 7「并发与高负载专项」已排入 [docs/roadmap.md](docs/roadmap.md)，在迭代 0–6 完成后进行。

## 文档

| 文档 | 内容 |
|---|---|
| [docs/requirements.md](docs/requirements.md) | 作业要求映射、功能与非功能需求 |
| [docs/architecture.md](docs/architecture.md) | 技术选型、分层、部署与请求链路、并发设计 |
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

当前状态：`add-user-registration` 已完成并归档为 `openspec/specs/user-auth/`（2026-11-28）。`add-user-login` 已完成并归档（2026-11-29）。`add-post-crud` 已完成并归档（2026-11-30）：规格并入 `openspec/specs/posts/`，5 个文章接口、作者校验与端到端冒烟全部通过。迭代 1 的 `add-comments-and-production-baseline` 进行中：评论接口、版本化迁移、迁移测试、测试建库约定、Request-ID、slog 结构化日志与统一 404/405/panic 已实现；健康检查、优雅关闭、部分 handler 用例与评论冒烟待完成。

## 实施状态

- 已完成：八份设计文档 + 测试报告、OpenSpec 注册规格；迭代 0 的 `go.mod` 依赖、`models` 模型、`pkg/response` 统一响应、Viper `config` 配置、`db` 连接与 AutoMigrate；**注册功能端到端**——`service` 业务与 10 个测试、`handlers` + DTO、`router` 路由装配、`main` 启动装配；冒烟 9 条用例与数据库校验通过，详见 [docs/test-report.md](docs/test-report.md)
- 已完成（2026-11-29，登录第 2–3 阶段）：全局 1MB `BodyLimit` 中间件 + 自动化测试、`service/errors.go` 四个哨兵、`users.token_version`、`pkg/token` 签发/解析 + 10 个测试；详见 [docs/test-report.md](docs/test-report.md)
- 已完成（2026-11-29，登录第 4 阶段）：`service.Login`（username/email 登录、dummy bcrypt、原子版本自增、JWT 签发）+ 7 个 service 测试；`go test -race ./service` 通过，覆盖率 94.4%
- 已完成（2026-11-29，登录第 5 阶段）：`handlers.Login` + `loginRequest`/`loginResponse` DTO、`POST /api/v1/login` 路由、错误映射与 `Cache-Control: no-store` + 4 组 handler 测试；`pkg/response.Unavailable`（503/50301）已就绪
- 已完成（2026-11-29，登录第 6 阶段）：`middleware.RequireAuth`（Bearer 验签 → 查 `token_version` → 注入身份，401/503 分开）+ 4 个测试与基准压测；中间件 P99 0.43ms，本轮不挂路由
- 已完成（2026-11-29，登录第 7 阶段·冒烟）：`smoke/` 端到端测试（`//go:build smoke`），7 条用例覆盖注册、登录、枚举防护、缺字段与 1MB 上限；详见 test-report 第九节
- 已完成（2026-11-29，登录第 7 阶段·验收）：全量 `go test -race ./...` 通过；枚举时间中位数 51.134 ms vs 51.235 ms；`token_version` 注册后 0 → 失败登录 0 → 两次成功登录 1、2
- **登录（已归档，2026-11-29）**：OpenSpec 变更 `add-user-login` 已并入 `openspec/specs/user-auth/`（15 条需求）；登录、单端 token、鉴权中间件与错误矩阵完成，生产代码按 tasks 分阶段实现，测试由你编写、助手 review
- **文章 CRUD（已归档，2026-11-30）**：`service/post.go` 5 个方法 + 13 个 service 测试（`post.go` 覆盖率 100%）、`handlers/post*.go` 5 个 handler 与 DTO、`router` 公开/受保护分组、`main` 装配；handler 测试覆盖 201/200/400/401/403/404/500/503；冒烟第 8 条文章流程通过。详见 [docs/test-report.md](docs/test-report.md) 第十节
- **迭代 1（评论与可观测基线，2026-12-01）**：`models.Comment` + 状态常量、`service/comment.go`（Create/ListByPost/Delete）、`handlers/comment*.go` 三个接口与 DTO、路由与 `main` 装配；`migrations/`（baseline + comments）、`cmd/migrate` 与 `Makefile` 迁移命令；`main` 去掉 AutoMigrate，启动时校验迁移。可观测：`pkg/logger`、`pkg/requestid`、Request-ID/AccessLog/Recovery 中间件、响应体 `request_id`、GORM `NewSlogLogger`、统一 404/405/panic 与 `40500`、评论 `23503` 映射。测试：logger/requestid/accesslog/recovery/router/db/23503 单测、迁移测试与全量回归全绿；测试建库约定见 [docs/testing.md](docs/testing.md) 第二节；冒烟新增 404/405 与 Request-ID 断言；详见 [docs/test-report.md](docs/test-report.md) 第十二节。剩余：handler 500/旧 token 用例、healthz、优雅关闭、评论冒烟。审核、评论分页、楼中楼、点赞、敏感词等非目标已登记在 [docs/roadmap.md](docs/roadmap.md)「评论后续项」
- 运行说明见 [docs/runbook.md](docs/runbook.md)；测试结果见 [docs/test-report.md](docs/test-report.md)；每轮更新本文件

## 目录结构

```text
homework4/
├── main.go                  # 装配依赖、启动 HTTP 服务
├── config/                  # Viper 配置：config.go + dev/prod yaml
├── db/                      # PostgreSQL 连接（迭代 1 起不再 AutoMigrate）
├── migrations/              # 版本化 SQL 迁移（baseline、comments）+ 嵌入入口
├── cmd/migrate/             # 迁移命令（up / down / version / force）
├── models/                  # GORM 模型（User、Post、Comment）
├── service/                 # 业务逻辑：auth、post、comment、validate、errors
├── handlers/                # HTTP 层：请求绑定、DTO、错误映射（auth/post/comment）
├── middleware/              # Gin 中间件：BodyLimit、RequireAuth、RequestID、AccessLog、Recovery
├── router/                  # gin.Engine、全局中间件、路由注册
├── pkg/
│   ├── response/            # 统一响应结构（code/message/data/request_id）
│   ├── logger/              # log/slog 初始化与 context 传递
│   ├── requestid/           # Request-ID 共享上下文键
│   └── token/               # JWT 签发与解析（登录迭代）
├── smoke/                   # 端到端冒烟测试（//go:build smoke，需先起服务）
├── docs/                    # 设计、运行手册、错误码、测试报告
├── openspec/
│   ├── specs/               # 已归档的能力规格（user-auth、posts）
│   └── changes/             # 进行中与归档的变更（当前 add-comments-and-production-baseline；归档见 2026-11-29-add-user-login、2026-11-30-add-post-crud）
├── Makefile                 # 常用命令：make migrate-up / make test
├── docker-compose.yml       # PostgreSQL（后续加 Redis）
├── .env.example             # 环境变量模板
├── go.mod / go.sum          # 模块与依赖
└── README.md                # 本文件
```

分层方向：`handlers → service → models/GORM`，`main` 只负责装配；`pkg/` 放不依赖上层的公共代码。`blog`、`tmp/`、`coverage.out` 是本地构建/测试产物，不提交。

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

迭代 1 已把 AutoMigrate 换成版本化迁移，并完成评论、可观测基线、迁移测试与测试建库约定；剩余健康检查、优雅关闭与评论冒烟等，见 `openspec/changes/add-comments-and-production-baseline/tasks.md`。
