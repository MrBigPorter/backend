# 迭代路线图

本文档描述项目从 MVP 到企业化服务的演进顺序。每一轮都可独立运行、验收和回滚。

## 总览

| 迭代 | 主题 | 新需求 | 技术/架构升级 | 迁移演练 | 可交付 |
|---|---|---|---|---|---|
| 0 | MVP | 注册/登录、文章 CRUD | 项目骨架、Viper 配置、handler/service、统一返回、Compose 起 PG、AutoMigrate | 无（故意留技术债） | 可演示 |
| 1 | 评论 + 生产基线 | 评论 | golang-migrate、优雅关闭、Request-ID、healthz、Makefile、首批测试 | 基线迁移、建表+外键+索引、down | **作业交付点** |
| 2 | 文章生命周期 | 草稿/发布、软删除、浏览量 | 状态机、GORM 软删除、atomic 计数+Ticker、异步日志、超时中间件 | 加列+默认值+回填、数据迁移、索引 | 可交付 |
| 3 | 规模与查询 | 分页、标题搜索、热门文章 | 分页、Preload 防 N+1、EXPLAIN、Redis 缓存、限流 | 索引、pg_trgm、并发建索引的坑 | 可交付 |
| 4 | 用户体系 | 昵称/头像、角色、改密码 | RBAC、JWT claims 兼容旧 token | 加列回填、大小写不敏感唯一索引 | 可交付 |
| 5 | 标签系统 | 标签、按标签筛选 | GORM many2many | 关联表、复合主键、唯一约束 | 可交付 |
| 6 | 生产化收尾 | 无新业务 | Prometheus、Swagger、CORS、CI、lint、全量测试、发布演练 | 版本升级演练、兼容旧代码发布 | 可交付 |

## 每轮固定动作

1. 更新需求与 API（`docs/requirements.md`、`docs/api.md`）
2. 设计数据变更 → 写 `migrations/xxxxxx_*.up.sql` / `.down.sql`
3. `make migrate-up`，跑旧测试确认兼容
4. 改 models/service/handlers，补测试
5. `make test`、`go test -race ./...`
6. `make migrate-down` 验证回滚（有数据风险时只在测试库演练）
7. 更新 README 变更记录

## 作业交付

迭代 1 结束时即可提交作业（覆盖作业全部 6 项要求）。迭代 2–6 属于个人工程能力升级，不影响交作业。

## 企业级后续（不在本作业范围）

MQ（RabbitMQ/NATS：评论通知、异步任务）→ OpenTelemetry 链路追踪 → CI/CD 与灰度 → K8s/服务网格 → 分库分表/多机房容灾。每项注明"解决什么问题"，不堆名词。
