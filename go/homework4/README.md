# Blog 后端 — 设计文档

Gin + GORM + PostgreSQL 的博客后端，按迭代演进。当前阶段：**迭代 0 开发中**（模型层已完成）。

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
| [docs/test-report.md](docs/test-report.md) | 迭代 0 注册接口测试报告（用例、实际响应、结果） |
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

当前状态：`add-user-registration` 已完成并归档为 `openspec/specs/user-auth/`（2026-11-28）。`add-user-login` 的规格与文档已完成（proposal/design/spec/tasks + `docs/errors.md`），代码待按 `openspec/changes/add-user-login/tasks.md` 分阶段实现。

## 实施状态

- 已完成：八份设计文档 + 测试报告、OpenSpec 注册规格；迭代 0 的 `go.mod` 依赖、`models` 模型、`pkg/response` 统一响应、Viper `config` 配置、`db` 连接与 AutoMigrate；**注册功能端到端**——`service` 业务与 10 个测试、`handlers` + DTO、`router` 路由装配、`main` 启动装配；冒烟 9 条用例与数据库校验通过，详见 [docs/test-report.md](docs/test-report.md)
- **登录（文档阶段）**：OpenSpec 变更 `add-user-login`（登录、单端 token、鉴权中间件、错误矩阵）与 `docs/errors.md` 已完成；生产代码按 tasks 分阶段实现，助手负责文档与测试
- 进行中：登录与 JWT 签发、文章 CRUD（见下方清单）
- 运行说明见 [docs/runbook.md](docs/runbook.md)；测试结果见 [docs/test-report.md](docs/test-report.md)；每轮更新本文件

## 目录

```
docs/           设计文档（含 test-report.md）
config/         Viper 配置（config.dev.yaml）
models/         GORM 模型（User、Post）
service/        业务逻辑（auth、post）
handlers/       HTTP 层（参数绑定、DTO、返回）
router/         gin.Engine、中间件、路由注册
pkg/response/   统一返回结构
docker-compose.yml / .env.example / .gitignore
README.md       本文件
```

## 迭代 0 实现清单（进行中）

1. [x] `models/models.go`：`User`（username/email 唯一、password 存 bcrypt）、`Post`（user_id 外键索引）
2. [x] `pkg/response`：统一响应结构 + 成功/错误封装
3. [x] `config/`：Viper 读取 `config.dev.yaml`，环境变量可覆盖
4. [x] `main.go` 里调用 `db.AutoMigrate(&models.User{}, &models.Post{})`
5. [x] `service/auth.go`：注册（归一化、校验、bcrypt、唯一冲突映射）+ 测试
6. [ ] `service/auth.go`：登录、JWT 签发
7. [ ] `service/post.go`：创建/列表/详情/更新/删除，更新删除校验作者
8. [x] `handlers/` + `router/`：参数绑定、响应 DTO、错误映射、`POST /api/v1/register` 注册
9. [x] `main.go` 装配完成，冒烟通过（201/409/400，见 `docs/test-report.md`）
10. [ ] 按 `docs/api.md` 跑通完整冒烟（登录、文章依赖第 6、7 项）

迭代 1 会把 AutoMigrate 换成版本化迁移，并补评论、测试、健康检查等。
