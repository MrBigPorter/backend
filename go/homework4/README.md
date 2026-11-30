# Blog 后端 — 设计文档

Gin + GORM + PostgreSQL 的博客后端，按迭代演进。当前阶段：**迭代 0 功能完成**（注册、登录、鉴权、文章 CRUD 均已实现并测试通过）；**迭代 1 文档完成，待实现**（评论 + 生产基线）。迭代 7「并发与高负载专项」已排入 [docs/roadmap.md](docs/roadmap.md)，在迭代 0–6 完成后进行。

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
| [docs/test-report.md](docs/test-report.md) | 迭代 0 注册、请求体上限、JWT、登录与文章 CRUD 测试报告（用例、实际响应、结果） |
| [docs/roadmap.md](docs/roadmap.md) | 迭代路线与交付节点 |

## 快速开始

```bash
docker compose up -d --wait db   # 起数据库
go run .                          # 起应用（或 air 热重载）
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

当前状态：`add-user-registration` 已完成并归档为 `openspec/specs/user-auth/`（2026-11-28）。`add-user-login` 已完成并归档（2026-11-29）。`add-post-crud` 已完成并归档（2026-11-30）：规格并入 `openspec/specs/posts/`，5 个文章接口、作者校验与端到端冒烟全部通过。迭代 1 的 `add-comments-and-production-baseline` 文档已就绪（proposal/spec/design/tasks，两个 capability：`comments`、`production-baseline`），代码按 tasks 分阶段实现。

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
- **迭代 1（文档完成，2026-11-30）**：`openspec/changes/add-comments-and-production-baseline/` 已写好 proposal、`comments` 与 `production-baseline` 两份 spec、design、tasks；`docs/` 已同步评论接口、错误矩阵、数据库 comments 表、迁移与 healthz/Request-ID/优雅关闭。生产代码尚未开始，按 tasks 先迁移后评论。审核、评论分页、楼中楼、点赞、敏感词等非目标已登记在 [docs/roadmap.md](docs/roadmap.md)「评论后续项」
- 运行说明见 [docs/runbook.md](docs/runbook.md)；测试结果见 [docs/test-report.md](docs/test-report.md)；每轮更新本文件

## 目录结构

```text
homework4/
├── main.go                  # 装配依赖、启动 HTTP 服务
├── config/                  # Viper 配置：config.go + dev/prod yaml
├── db/                      # PostgreSQL 连接（迭代 1 起不再 AutoMigrate）
├── models/                  # GORM 模型（User、Post）
├── service/                 # 业务逻辑：auth、validate、errors
├── handlers/                # HTTP 层：请求绑定、DTO、错误映射
├── middleware/              # Gin 中间件：BodyLimit、RequireAuth
├── router/                  # gin.Engine、全局中间件、路由注册
├── pkg/
│   ├── response/            # 统一响应结构（code/message/data）
│   └── token/               # JWT 签发与解析（登录迭代）
├── smoke/                   # 端到端冒烟测试（//go:build smoke，需先起服务）
├── docs/                    # 设计、运行手册、错误码、测试报告
├── openspec/
│   ├── specs/               # 已归档的能力规格（user-auth、posts）
│   └── changes/             # 进行中与归档的变更（当前 add-comments-and-production-baseline；归档见 2026-11-29-add-user-login、2026-11-30-add-post-crud）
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
4. [x] `main.go` 里调用 `db.AutoMigrate(&models.User{}, &models.Post{})`
5. [x] `service/auth.go`：注册（归一化、校验、bcrypt、唯一冲突映射）+ 测试
6. [x] `service/auth.go`：登录、JWT 签发（含 `POST /api/v1/login` 与 handler 测试）
7. [x] `service/post.go`：创建/列表/详情/更新/删除，更新删除校验作者
8. [x] `handlers/` + `router/`：参数绑定、响应 DTO、错误映射、`POST /api/v1/register` 注册
9. [x] `main.go` 装配完成，冒烟通过（201/409/400，见 `docs/test-report.md`）
10. [x] 按 `docs/api.md` 跑通完整冒烟（登录、文章依赖第 6、7 项）

迭代 1 会把 AutoMigrate 换成版本化迁移，并补评论、健康检查、Request-ID 与优雅关闭；文档见 `openspec/changes/add-comments-and-production-baseline/`，实现后目录会新增 `migrations/`、`cmd/migrate/`、`Makefile` 与 `handlers/comment*.go`、`service/comment.go`。
