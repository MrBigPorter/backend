# Blog 后端 — 设计文档

Gin + GORM + PostgreSQL 的博客后端，按迭代演进。当前阶段：**迭代 0 开发中**（模型层已完成）。

## 文档

| 文档 | 内容 |
|---|---|
| [docs/requirements.md](docs/requirements.md) | 作业要求映射、功能与非功能需求 |
| [docs/architecture.md](docs/architecture.md) | 技术选型、分层、部署与请求链路、并发设计 |
| [docs/database.md](docs/database.md) | ER 图、表结构、Schema 演进、迁移规范 |
| [docs/environment.md](docs/environment.md) | Viper 配置、环境变量与工具清单 |
| [docs/api.md](docs/api.md) | 接口清单、请求/响应、冒烟脚本 |
| [docs/testing.md](docs/testing.md) | 测试分层与每轮测试用例 |
| [docs/roadmap.md](docs/roadmap.md) | 迭代路线与交付节点 |

## 功能规格（OpenSpec）

功能级需求与验收场景用 [OpenSpec](https://github.com/Fission-AI/OpenSpec) 管理，放在 `openspec/`；总体设计仍在 `docs/`。

```bash
openspec list                              # 进行中的变更
openspec show add-user-registration        # 查看注册规格
openspec validate add-user-registration    # 校验规格
```

当前变更：`add-user-registration`（注册，迭代 0）。实现完成后用 `openspec archive` 归档到 `openspec/specs/`。

## 实施状态

- 已完成：七份设计文档、OpenSpec 注册规格；迭代 0 的 `go.mod` 依赖、`models` 模型、`pkg/response` 统一响应、Viper `config` 配置、`db` 连接与 AutoMigrate、`service` 注册逻辑与测试（`build`/`vet`/`test` 通过）
- 进行中：迭代 0 其余代码。实现顺序见 [docs/roadmap.md](docs/roadmap.md)
- 运行说明、测试结果等迭代 0 完成后补充到本文件

## 目录

```
docs/           设计文档
config/         Viper 配置（config.dev.yaml）
models/         GORM 模型（User、Post）
service/        业务逻辑（auth、post）
handlers/       HTTP 层（参数绑定、返回）
pkg/response/   统一返回结构
docker-compose.yml / .env.example / .gitignore
README.md       本文件
```

## 迭代 0 实现清单（进行中）

1. [x] `models/models.go`：`User`（username/email 唯一、password 存 bcrypt）、`Post`（user_id 外键索引）
2. [x] `pkg/response`：统一响应结构 + 成功/错误封装
3. [x] `config/`：Viper 读取 `config.dev.yaml`，环境变量可覆盖
4. [x] `main.go` 里调用 `db.AutoMigrate(&models.User{}, &models.Post{})`
5. [ ] `service/auth.go`：注册、登录、JWT 签发
6. [ ] `service/post.go`：创建/列表/详情/更新/删除，更新删除校验作者
7. [ ] `handlers/`：参数绑定 + 调 service + `pkg/response` 返回
8. [ ] 在 `main.go` 注册 `/api/v1` 路由，按 `docs/api.md` 跑通冒烟脚本

迭代 1 会把 AutoMigrate 换成版本化迁移，并补评论、测试、健康检查等。
