# Blog 后端 — 设计文档

Gin + GORM + PostgreSQL 的博客后端，按迭代演进。当前阶段：**设计文档**，代码尚未开始。

## 文档

| 文档 | 内容 |
|---|---|
| [docs/requirements.md](docs/requirements.md) | 作业要求映射、功能与非功能需求 |
| [docs/architecture.md](docs/architecture.md) | 技术选型、分层、部署与请求链路、并发设计 |
| [docs/database.md](docs/database.md) | ER 图、表结构、Schema 演进、迁移规范 |
| [docs/environment.md](docs/environment.md) | 本机、容器、环境变量与工具清单 |
| [docs/api.md](docs/api.md) | 接口清单、请求/响应、冒烟脚本 |
| [docs/testing.md](docs/testing.md) | 测试分层与每轮测试用例 |
| [docs/roadmap.md](docs/roadmap.md) | 迭代路线与交付节点 |

## 实施状态

- 已完成：需求、架构、数据库、接口、测试、迭代路线六份文档 + 环境配置
- 未开始：代码。实现顺序见 [docs/roadmap.md](docs/roadmap.md)，从迭代 0 开始
- 运行说明、依赖安装、测试结果等代码完成后补充到本文件

## 目录

```
docs/           设计文档
config/         读取环境变量
models/         GORM 模型（User、Post）
service/        业务逻辑（auth、post）
handlers/       HTTP 层（参数绑定、返回）
pkg/response/   统一返回结构
docker-compose.yml / .env.example / .gitignore
README.md       本文件
```

## 迭代 0 实现清单（待开始）

1. `models/models.go`：`User`（username/email 唯一、password 存 bcrypt）、`Post`（user_id 外键索引）
2. `main.go` 里调用 `db.AutoMigrate(&models.User{}, &models.Post{})`
3. `service/auth.go`：注册、登录、JWT 签发
4. `service/post.go`：创建/列表/详情/更新/删除，更新删除校验作者
5. `handlers/`：参数绑定 + 调 service + `pkg/response` 返回
6. 在 `main.go` 注册 `/api/v1` 路由，按 `docs/api.md` 跑通冒烟脚本

迭代 1 会把 AutoMigrate 换成版本化迁移，并补评论、测试、Viper、健康检查等。
