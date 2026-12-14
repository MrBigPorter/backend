# 需求规格

## 一、作业要求映射

| # | 作业要求 | 本项目实现 | 验收点 |
|---|---|---|---|
| 1 | 项目初始化、依赖管理 | `go mod`，Gin + GORM + PostgreSQL 驱动 | `go mod tidy` 可复现 |
| 2 | 数据库与模型 | users / posts / comments 三表 + GORM 模型 | `AutoMigrate`（迭代 0）/ 迁移文件（迭代 1+） |
| 3 | 用户认证与授权 | bcrypt 存密码，登录发 JWT，中间件校验 | 无 token 401，错密码 401 |
| 4 | 文章管理 | 创建/列表/详情/更新/删除；更新删除仅作者 | 非作者 403，不存在 404 |
| 5 | 评论功能 | 登录用户评论，所有人看评论列表 | 未登录 401，文章不存在 404 |
| 6 | 错误处理与日志 | 统一返回结构 + 业务错误码；slog 结构化日志 | 状态码正确，日志可追踪 |
| 7 | README 与测试 | README 运行说明；测试用例与结果 | `make test` 通过 |

## 二、功能需求（按迭代）

### 迭代 0 — MVP
- 用户注册（用户名、邮箱唯一；密码 bcrypt）
- 用户登录，返回 JWT（24 小时有效）
- 已登录用户创建文章、更新/删除自己的文章
- 所有人查看文章列表和详情

### 迭代 1 — 评论 + 生产基线
- 已登录用户对存在的文章发表评论（迭代 2 起要求文章已发布且未删除）
- 所有人查看某篇文章的评论列表（按时间排序）
- 评论作者软删除自己的评论
- 引入版本化数据库迁移，替代 AutoMigrate
- 健康检查、Request-ID、优雅关闭、Viper 配置

### 迭代 2 — 文章生命周期
- 文章草稿/发布状态；草稿仅作者可见
- 删除进入回收站（软删除），列表与详情过滤已删除
- 评论只允许针对已发布且未删除的文章发表与查看
- 文章浏览量统计（内存计数 + 定时落库）
- 异步日志、请求超时

### 迭代 3 — 规模与查询
- 文章列表分页（page/size，公开列表与作者列表共用）
- 评论分页（与文章分页共用参数规范）
- 标题搜索
- 热门文章（按浏览量）
- 缓存文章详情（Redis）
- 公开接口限流

### 迭代 3.5 — 文件上传、HLS 与转码 Kafka
- 头像 ≤2 MiB、图片 ≤10 MiB、视频 ≤100 MiB、PDF/ZIP ≤25 MiB；全部预签名直传 R2，后端不代理文件字节
- 所有类型先写私有桶 `incoming/`，服务端校验后 CopyObject 到最终 key；最终 key 永不预签名
- `files` 状态机 `pending → ready | rejected`，删除为 `deleted`；过期 pending 由 janitor 清理
- 校验链：类型允许列表、声明大小、HEAD 实际大小、前 256 KiB 魔法字节、图片 `DecodeConfig`、每用户配额与 pending 上限
- 视频 complete 同事务写 `video_transcodes` 与 `outbox`；outbox-relay 发布 Kafka，transcode-worker 消费并生成 HLS
- H.264/AAC 优先 remux，否则 720p 转码；HLS 私有桶，manifest 动态签发 segment 地址
- 上传组 30 秒超时、按用户限流；公开/受保护组仍 3 秒
- 非目标：多码率、DRM、HLS 加密、缩略图、病毒扫描、EXIF 清理、分片上传、文章附件绑定

### 迭代 4 — 用户体系
- 用户资料：昵称、头像绑定（复用 `file-upload` 的 `avatar_file_id`，不重复实现上传；上传本身归 `add-file-upload`）
- 角色：admin / user；`role` 以数据库为准、不进 JWT，admin 可管理任意文章
- 首个 admin 由运维执行一次 SQL 指定，之后下一请求立即生效：`UPDATE users SET role='admin' WHERE username='<用户名>';`
- 评论审核：普通用户创建评论默认 `pending`；管理员查看 pending 队列，approve/reject，重复审核 409
- 修改密码（校验旧密码，`token_version + 1` 使旧 token 全部失效）
- 非目标：敏感词过滤（留待后续，命中可转 pending 或 rejected）、异步邮件/通知（迭代 4.5）、头像上传实现（归 `add-file-upload`）

### 迭代 4.5 — 异步邮件/通知与邮箱验证（4.5a 已归档，4.5b 已实现）
- 4.5a `add-notification-pipeline`：注册欢迎、登录提醒、改密通知、评论审核结果通过 outbox → Kafka → `mail-worker` 异步发送；失败按 1m/5m/15m 重试，耗尽进死信；`event_id` 唯一键去重（已归档 2026-12-11）
- 4.5b `add-email-verification`：注册改为发送一次性验证链接，未验证账号不能登录（403/`40301`）；提供验证与重发接口，token 只存哈希、24 小时有效、单次使用；重发要求邮箱+密码，60 秒冷却（已实现，2026-12-13）
- 邮箱+密码登录是同步鉴权，不走 Kafka；验证码登录另开 `add-email-otp`
- 非目标：修改邮箱、退信处理、验证码/OTP 登录、前端验证页面、多语言模板

### 迭代 5 — 标签系统（已完成并归档，2026-12-14，`add-tags`）
- 文章打标签（支持新建/复用）：创建与更新文章可选传 `tags: ["go"]`，服务端归一化后按名字 upsert，不要求预建标签
- 按标签筛选文章：`GET /api/v1/posts?tag=go` 精确匹配，可与 `q`、分页组合；另有只读 `GET /api/v1/tags` 返回标签与已发布文章数
- 规则：标签名 trim + Unicode 小写 + 连续空白折叠，1–30 rune，拒绝控制字符，请求内去重；每篇最多 5 个
- 更新语义：`tags` 缺失/`null` 不改，`[]` 清空，非空整体替换；标签与文章写入同事务
- 非目标：多标签 AND/OR、标签云/分页、标签重命名/合并/删除、无文章标签自动清理

### 迭代 6 — 生产化
- 6a 接口生产化（已完成并归档，2026-12-14）：Swagger 文档生成与托管、CORS 允许列表、可信代理配置化、配置启动校验；无数据库迁移
- 6b 可观测性（已完成并归档，2026-12-14）：独立 `9091/metrics` Prometheus 指标与 `heartbeat`、Docker 日志 → Alloy → Loki → Grafana、Prometheus/Loki 规则经 Alertmanager 邮件告警（五条告警本地演练触发/恢复）
- 6c 发布演练（已完成并归档，2026-12-15）：固定发布顺序（备份校验 → 非 dirty → expand 迁移 → 新镜像 → 健康/冒烟）、兼容旧代码的 schema 迁移、只切旧镜像并保留新 schema 的回滚策略、真实 `000010_tags` 9→10 升级/回滚/故障注入演练与记录；主 spec `release-process` 已同步

### 迭代 7 — 并发与高负载
- 压测与观测基线：`testing.B`、`-race`、goleak、pprof、连接池口径
- 阅读计数分片：`atomic` + Ticker 批量落库 + 停机 flush
- 详情页并发聚合：`errgroup` + 超时 + 可选依赖降级
- 缓存击穿防护：singleflight + 本地 LRU/RWMutex + TTL 抖动 + 双失效
- 限流加固：并发安全 limiter map + 清理 ticker + 429/Retry-After
- 异步审核/通知队列：有界 channel + worker pool + 背压 + 重试 + 幂等 + 优雅 drain
- 点赞分片计数（依赖「点赞」功能先排期；未排期则不做）

### 迭代 7 前置说明
迭代 2/3 已有浏览量、异步日志、Redis 缓存与限流的**基础版**；迭代 7 不新增业务，只加固并发正确性、分片、背压、降级与压测。场景与验收见 `docs/roadmap.md` 迭代 7。

## 三、非功能需求

| 维度 | 要求 |
|---|---|
| 安全 | 密码 bcrypt；JWT 签名密钥从配置读取；参数化查询（GORM）；作者/角色校验；统一 401/403 提示不泄露细节 |
| 可维护 | handler/service 分层；统一错误码；版本化迁移；配置分环境 |
| 可观测 | 结构化日志 + request_id；Prometheus 指标；健康/就绪探针 |
| 性能 | 列表分页；关键查询有索引；详情缓存；并发计数不阻塞请求；迭代 7 起并发场景需有 `-race` 与 goleak 通过、压测基线与 p99 目标 |
| 质量 | service 覆盖率 ≥ 70%；`go test -race` 无竞态；lint 通过 |

## 四、非目标

Kafka 只用于三处：迭代 3.5 的视频转码、迭代 4.5 的异步邮件、迭代 7 的日志缓冲；不做 Kafka 事务/exactly-once、多副本、SASL/TLS、跨机房。其他消息队列、K8s、服务网格、分库分表、熔断降级、多机房容灾仍不进入本作业代码，写入 `docs/roadmap.md` 的后续路线。

文件上传的非目标：多码率自适应、DRM、HLS 加密、缩略图、病毒扫描、EXIF 清理、分片上传（>5 GiB）、文章附件绑定、多实例配额一致性。
