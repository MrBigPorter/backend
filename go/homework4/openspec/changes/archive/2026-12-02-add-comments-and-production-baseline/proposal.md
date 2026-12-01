# Proposal

## Why

迭代 0 已完成注册、登录、鉴权与文章 CRUD，但文章只能被作者自己更新删除，读者无法参与；同时应用仍靠 `AutoMigrate` 建表，缺少健康检查、请求追踪与优雅关闭，离可部署状态还有距离。迭代 1 同时补上评论能力与生产基线：评论是作业要求的核心功能，也是第一个「公开读 + 登录写 + 软删除」组合；迁移、healthz、Request-ID、优雅关闭则是后续每次迭代都要依赖的基础设施。

评论审核（pending/approved/rejected）的完整流程本轮只做设计与建表，管理员身份与审核接口留到后续迭代；阶段 1 创建即自动通过，公开列表只返回已通过且未删除的评论。

同时补齐作业要求的错误处理与日志记录：错误出口目前还漏掉未知路由（Gin 默认纯文本 404）、方法不允许（默认 404）与 panic；运行日志分散在标准库 `log`、`gin.Logger` 和 GORM 自带 logger，没有级别、结构化字段和 Request-ID。本轮把三者统一为 `log/slog` 并让响应、日志共用同一个 `request_id`。

## What Changes

- 新增 3 个接口：
  - `GET /api/v1/posts/:id/comments` 公开
  - `POST /api/v1/posts/:id/comments` 需要 Bearer token
  - `DELETE /api/v1/comments/:id` 需要 Bearer token，仅评论作者
- 评论内容 `TrimSpace` 后 1–1000 个字符（按 rune 计），存 trim 后的值；超限/空白 400
- `comments` 表新增 `status`（pending/approved/rejected）、`deleted_at` 软删除、`updated_at`；阶段 1 写 `approved`
- 公开列表只返回 `status=approved AND deleted_at IS NULL`，按 `created_at ASC, id ASC`，空结果 `[]`；判断顺序：创建 400 → 404，删除 400 → 404 → 403
- 新增 `ErrCommentNotFound` 哨兵，复用 `ErrPostNotFound`、`ErrForbidden`
- **BREAKING**（内部装配）：移除 `main.go` 的 `AutoMigrate`，改用 golang-migrate 版本化迁移（`migrations/` + `cmd/migrate` + Makefile）；应用启动只校验表是否存在，缺失时快速失败，不在启动时执行迁移
- 新增生产基线：`GET /healthz`（含 DB ping，200/503）、Request-ID 中间件（`X-Request-ID` + 响应体 `request_id`）、`http.Server` 超时与 SIGTERM 优雅关闭（10s 上限）
- 统一结构化日志：新增 `pkg/logger`（`log/slog`，dev text/info、prod JSON/warn，`LOG_LEVEL`/`LOG_FORMAT` 覆盖，只写 stdout）；访问日志记录 method/path/status/latency/client_ip/size/request_id，2xx/3xx info、4xx warn、5xx error；GORM 改用 `gormlogger.NewSlogLogger`，保留参数化 SQL、200ms 慢查询与 `IgnoreRecordNotFoundError`
- 统一错误出口：未知路由 404/`40400`、方法不允许 405/`40500`（新增 `response.MethodNotAllowed`）、panic 恢复为 500/`50000`（自定义 Recovery，已写响应不重复写，必须 `Abort`）
- 评论创建的外键错误 `23503` 只把文章外键（`comments_post_id_fkey`）映射为 `ErrPostNotFound`，用户外键仍返回 500
- `router.New` 的 `Handlers` 增加 `Comment`；响应体新增 `request_id`（`omitempty`）；`db.New`/`router.New` 用可变参数选项接收 logger
- `docs/api.md`、`docs/errors.md`、`docs/testing.md`、`docs/database.md`、`docs/architecture.md`、`docs/environment.md`、`docs/runbook.md`、`docs/roadmap.md`、`README.md` 同步

## Capabilities

### New Capabilities

- `comments`: 评论的创建、公开列表、作者软删除、内容校验、状态列与可见性规则、错误行为
- `production-baseline`: 版本化迁移、健康检查、Request-ID 追踪、结构化日志、统一错误出口（404/405/panic）、优雅关闭

### Modified Capabilities

（无）

## Impact

**接口**：新增 3 个评论接口和 `GET /healthz`；现有响应体增加 `request_id` 字段（不影响成功/错误语义）；新增 405/`40500` 错误码，未知路由改为统一 JSON `40400`。

**代码**（本变更只写文档，代码按 tasks 分阶段实现）：新增 `models.Comment`、`service/comment.go`、`handlers/comment.go`、`handlers/comment_dto.go`、`middleware/requestid.go`、`middleware/accesslog.go`、`middleware/recovery.go`、`pkg/logger/`、`pkg/requestid/`、`migrations/`、`cmd/migrate/`、`Makefile`；修改 `service/errors.go`、`service/comment.go`、`router/router.go`、`main.go`、`config/`、`db/db.go`、`pkg/response`、各 handler 的日志调用、现有测试的建库方式与断言。

**数据库**：首次引入版本化迁移。`000001_baseline` 对齐当前 AutoMigrate 生成的 `users`/`posts`；`000002_comments` 新建评论表，`post_id` 外键 `ON DELETE CASCADE`（文章本轮仍硬删除，避免删文章 500）。

**依赖**：新增 `github.com/golang-migrate/migrate/v4` 及其 `pgx/v5` 驱动、`iofs` source。

**Non-Goals**：
- 审核接口、管理员身份、审核队列（后续迭代）
- 评论分页、楼中楼回复、点赞、敏感词过滤
- 文章草稿/发布状态（迭代 2），本轮所有存在的文章都视为可评论
- `/readyz` 与 liveness/readiness 拆分（迭代 6）
- Swagger、指标（迭代 6）
- 日志采集、存储、告警（Loki/Vector/Grafana、Kafka 缓冲）：本轮只做到应用侧 stdout 结构化输出，链路见 `docs/roadmap.md`「日志与可观测链路」
- 把 `request_id` 注入 GORM SQL 日志（service 尚未接收 `context.Context`，列为后续项）

以上非目标已逐项登记在 `docs/roadmap.md`；归档后以路线图为准，不在本变更的归档目录里另找。

**已知风险**：评论列表无分页，热帖响应会变大；baseline 使用 `IF NOT EXISTS`，与现有库的漂移需要靠 runbook 的核对查询发现；Request-ID 会让响应体不再逐字节固定，相关测试需固定入站 ID；`40500` 是新增契约，客户端需按 code 分支；prod 默认 warn 会隐藏 2xx 访问日志，排障时临时 `LOG_LEVEL=info`。
