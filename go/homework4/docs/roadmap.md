# 迭代路线图

本文档描述项目从 MVP 到企业化服务的演进顺序。每一轮都可独立运行、验收和回滚。

## 总览

| 迭代 | 主题 | 新需求 | 技术/架构升级 | 迁移演练 | 可交付 |
|---|---|---|---|---|---|
| 0 | MVP | 注册/登录、文章 CRUD | 项目骨架、Viper 配置、handler/service、统一返回、Compose 起 PG、AutoMigrate | 无（故意留技术债） | 可演示 |
| 1 | 评论 + 生产基线 | 评论 | golang-migrate、优雅关闭、Request-ID、healthz、slog 结构化日志、统一错误出口、Makefile、首批测试 | 基线迁移、建表+外键+索引、down | **作业交付点** |
| 2 | 文章生命周期 | 草稿/发布、软删除、浏览量 | 状态机、GORM 软删除、atomic 计数+Ticker、异步日志、超时中间件 | 加列+默认值+回填、数据迁移、索引 | 可交付 |
| 3 | 规模与查询 | 公开/作者列表分页、评论分页、标题搜索、热门文章 | 六字段分页信封、`pg_trgm` 搜索、热门 Top N、Redis 缓存（TTL 抖动/负缓存/singleflight/布隆）、IP 令牌桶限流 | 索引、`pg_trgm` 扩展、并发建索引的坑 | 已交付并归档（2026-12-05） |
| 3.5 | 文件上传、HLS 与转码 Kafka | 头像/附件预签名直传、校验、文件生命周期；视频异步转码与 HLS | R2 直传、暂存+CopyObject、事务性 outbox、Kafka consumer group、独立 ffmpeg worker、分组超时与按用户限流 | 000006 三张新表、up/down、对象存储不随迁移删除 | 已完成并归档（2026-12-08） |
| 4 | 用户体系 | 昵称、头像绑定、角色、改密码、评论审核/管理员 | RBAC（DB 权威 role，不入 JWT）、RequireAdmin、评论审核状态机 | 加列回填、`avatar_file_id` 外键、大小写不敏感唯一索引 | 已完成并归档（2026-12-10，迁移 000007） |
| 4.5a | 异步邮件/通知 | 注册欢迎、登录提醒、改密通知、评论审核结果 | 复用事务性 outbox 与 Kafka，`mail-worker` + SMTP，失败重试与死信 | 000008 通知投递表、唯一事件键 | 已完成并归档（2026-12-11，`add-notification-pipeline`）；唯一未验证：compose 内 Mailpit 受 Docker Hub 阻断，收信以宿主机二进制补验 |
| 4.5b | 邮箱验证 | 一次性验证链接、重发、未验证登录门禁 | token 只存哈希、发送时生成与轮换、存量用户回填、双层冷却 | 000009 `users.email_verified_at` + `email_verification_tokens` | 已实现并验收（2026-12-13，`add-email-verification`） |
| 5 | 标签系统 | 标签、按标签筛选 | GORM many2many | 关联表、复合主键、唯一约束 | 已完成并归档（`2026-12-14-add-tags`；迁移 000010_tags） |
| 6 | 生产化收尾 | 无新业务 | Prometheus、Swagger、CORS、CI、lint、全量测试、日志采集（Alloy → Loki → Grafana）、发布演练 | 版本升级演练、兼容旧代码发布 | 已完成并归档（2026-12-15）：6a/6b/6c 全部归档，主 spec `release-process` 已同步 |
| 7 | 并发与高负载专项 | 详情聚合、缓存击穿防护、审核/通知队列、计数分片 | errgroup、singleflight、worker pool、atomic 分片、pprof/goleak、连接池调优、Kafka 日志缓冲演练 | 无新增结构（点赞分片依赖点赞功能） | 压测报告 + 并发测试 |

## 迭代 3 交付状态（2026-12-05）

`add-scale-and-query` 已实现第 1–9 节，集成与对抗性验收通过并归档（2026-12-05）。证据见 `openspec/changes/archive/2026-12-05-add-scale-and-query/tasks.md`；`docs/test-report.md` 只记录最近一次全量运行。规格已并入 `posts`、`comments`、`production-baseline`。

**已交付能力**

- 公开列表、作者列表、评论列表统一分页：`page/size` 归一化，默认 `1/10`，`size` 上限 100，返回 `items/total/page/size/total_pages/has_next` 六字段信封。
- 公开列表标题搜索：`q` 走 `pg_trgm` GIN 索引，空 `q` 视为不过滤；非法 UTF-8、NUL、超长查询返回 400。
- 热门文章：`GET /api/v1/posts/hot?limit=`，按 `view_count` 取已发布文章 Top N，同分按 `id` 倒序。
- 迁移 000005：`pg_trgm` 扩展与标题 GIN 索引、列表复合索引（并发建索引注意事项见迁移注释）。
- Redis 详情缓存：`cache_ttl_seconds` 为基础 TTL（默认 60s）+ 0–15s 抖动；负缓存 10s；singleflight 合并同 key 回源；布隆过滤器在缓存前挡不存在的 ID。Redis 未配置或故障时降级直查数据库。
- 公开读与登录/注册按 `ClientIP()` 令牌桶限流：`rate_limit_rps/burst/idle_seconds` 可配，超限 429/`42900` + `Retry-After`；OPTIONS、`/healthz` 与受保护写不消耗令牌。

**已知边界**

- 分页基于 `OFFSET`：翻到很深时数据库仍需扫描并丢弃前 N 行，成本随页码增长；游标分页未实现。
- 热门排序是近似的：`view_count` 来自迭代 2 的进程内计数 + 5 秒批量落库，最多滞后一个刷新周期；进程被强杀时未落库的增量会丢。
- 限流是单实例语义：每个进程各自维护 IP 限流器 `map`，多实例部署时实际阈值是「单实例阈值 × 实例数」；同一 NAT 出口的多个用户共享一个 IP 配额。
- 布隆过滤器只适合单实例：本实例看不到其他实例的发布事件，多实例须关闭或改为共享/定期重建；删除不从位图移除，残留只会多查一次库。

## 迭代 3.5 — 文件上传、HLS 与转码 Kafka（已完成，2026-12-08 归档）

`add-file-upload` 排在迭代 4 前，交付两个 capability：`file-upload` 与 `video-hls`。迁移 `000006_files` 建 `files`、`video_transcodes`、`outbox`；所有文件字节由浏览器预签名直传 R2，后端只做校验、元数据与访问授权。视频 complete 在同一事务写 outbox，`outbox-relay` 发布到 Kafka，`transcode-worker` 用 consumer group 消费并生成单码率 HLS。API 不连 Kafka、不跑 ffmpeg，Kafka 故障时上传仍成功。头像上限 2 MiB、图片 10 MiB、视频 100 MiB、文档 25 MiB；HLS 为私有桶，播放接口动态签发 segment 地址。详见 `openspec/changes/archive/2026-12-08-add-file-upload/`。

**边界**：单节点 KRaft、PLAINTEXT；不做多码率、DRM、HLS 加密、缩略图、病毒扫描、分片上传。异步邮件与日志 Kafka 缓冲不在本 change 内。

## 迭代 4 — 用户体系（已完成，已归档 2026-12-10）

`add-user-system` 交付 `user-profile` 与 `comment-moderation` 两个 capability，并修改 `user-auth`、`posts`、`comments`、`user-data-access`、`production-baseline`。迁移 000007 增加 `users.nickname`（回填为 username）、`avatar_file_id`/`avatar_url`（绑定 `files`）、`role`（DB 权威，不进 JWT）、`password_updated_at`，以及 email 大小写不敏感唯一索引和 pending 评论部分索引。

已实现：资料八字段（注册/登录/查询共用）、昵称与头像绑定（`users` 两列 + `files.attached_at` 同事务，换头像后 best-effort 清理旧文件）、`RequireAdmin`（改库后下一请求立即生效）、改密码（`token_version + 1`，旧 token 全失效）、评论创建默认 `pending` 与管理员分页审核队列（条件更新，重复审核 409）、admin 改删任意文章、详情缓存命中用一条 `posts JOIN users` 实时补 `view_count` 与作者资料、文件服务关闭时头像绑定 503、SIGTERM 在途写请求回归。

**边界**：不做敏感词过滤、异步通知、头像上传本身（归 `add-file-upload`）、多实例共享限流/布隆。第 9 组验收已通过：权限矩阵、审核混合并发、头像对抗、迁移生命周期（含 `CONCURRENTLY` 中断恢复）、10 万用户/20 万 pending 数据量 `EXPLAIN`、依赖故障与 `request_id` 可观测性；测试报告见 `docs/test-report.md` 第 9 节。change 已归档到 `openspec/changes/archive/2026-12-10-add-user-system/`。

## 迭代 4.5 — 异步邮件/通知与邮箱验证（4.5a 已归档，4.5b 已实现）

迭代 4.5 拆成两个串行 change，先投递链路、后验证门禁。4.5a 已完成实现、集成验收并归档（2026-12-11，全量 635 顶层 / 0 失败）；4.5b 已实现、验收并归档（2026-12-13，`add-email-verification`）。

### 4.5a — `add-notification-pipeline`

topic `notification.email`（3 分区，key=`user_id`），`mail-worker` 消费并通过 SMTP 发信；注册欢迎、登录提醒、改密通知、评论审核结果都走事务性 outbox。邮件失败按 1m/5m/15m 重试，耗尽进死信；`notification_deliveries` 用唯一 `event_id` 去重；迁移 000008。本 change 不改任何 HTTP 契约。

### 4.5b — `add-email-verification`

在 4.5a 之上把注册邮件从欢迎信切换为验证信：`register_verify` 投递、一次性验证链接（`GET /api/v1/auth/verify-email`）、重发接口（`POST /api/v1/auth/resend-verification`）与未验证登录门禁（403/`40301`）。token 由 `mail-worker` 发送时生成，数据库只存 SHA-256 哈希，24 小时有效、单次使用；迁移 000009 增加 `users.email_verified_at`（存量用户回填为已验证）与 `email_verification_tokens`。注册响应仍为 201、八字段、无 JWT。

邮箱+密码登录本身是同步鉴权，不走 Kafka；邮箱验证码登录另开 `add-email-otp`，Kafka 只负责发信。

## 迭代 6 — 生产化收尾（已完成并归档，2026-12-15）

迭代 6 拆成串行 change，均不新增业务功能：

- 6a `add-api-production`：Swagger、CORS、`TRUSTED_PROXIES`，主 spec `api-documentation`、`cross-origin-access`（2026-12-14 归档）。
- 6b-1 `add-metrics`：独立 `9091/metrics` 端点、核心 HTTP/DB/日志队列指标与 5 分钟 `heartbeat`，主 spec `runtime-observability`（2026-12-14 归档）。
- 6b-2 `add-log-alerting`：共享 `deploy/observability/` Compose 起 Alloy → Loki → Grafana 日志链路，Prometheus 抓取指标，Alertmanager 邮件告警；五条告警 `ApiHigh5xxRatio`、`ApiDown`、`AccessLogDropped`、`ApiPanic`、`ApiLogSilence` 均本地演练触发与恢复；观测端口只绑回环，SMTP/Grafana 密码只从环境变量注入；主 spec `log-pipeline`、`alerting`（2026-12-14 归档）。配置与告警说明见 `docs/observability.md`、`docs/runbook.md`，演练记录见 `docs/drills/2026-12-14-observability-alerting.md`。
- 6c `add-release-drill`（已完成并归档，2026-12-15）：新增并同步主 spec `release-process`，固化发布顺序（备份并校验 → 迁移非 dirty → expand 迁移 → 新镜像 → 健康/冒烟）、向前兼容迁移要求、切回旧镜像且保留新 schema 的回滚策略与演练隔离；在一次性隔离环境用 `000010_tags` 完成真实 9→10 升级、旧镜像兼容 schema 10、回滚/再前滚与故障注入演练（记录见 `docs/drills/2026-12-14-release-upgrade-rollback.md`），并补齐 `docs/runbook.md` §3.6 与 `deploy/README.md` §3–§4。

## 热门文章（迭代 3）

热门按 `view_count` 取 Top N（`GET /api/v1/posts/hot?limit=`），只含 `status=published` 且未软删除的文章，同浏览量按 `id` 倒序。`view_count` 由迭代 2 的内存计数 + 5 秒 Ticker 批量落库维护，因此排序是**近似**的：最多滞后约一个刷新周期，刚产生的浏览可能还没计入；正常停机前会 `FlushAllViews` 排空，只有进程被强杀时未落库的增量才会丢。规模再大时再引入 Redis 排行榜或定时物化 `hot_posts` 表，不在迭代 3 做。

## 评论后续项（迭代 1 非目标）

迭代 1 只交付评论核心（发表、公开列表、作者软删除）。以下项目从 `add-comments-and-production-baseline` 的 proposal 中登记到这里，归档后以本表为准：

| 项目 | 安排 | 依赖 / 说明 |
|---|---|---|
| 评论审核接口（approve/reject） | 迭代 4（已完成） | 复用 `status` 列：`pending → approved/rejected`，终态不可再改，重复审核 409 |
| 管理员身份 | 迭代 4（已完成） | `users.role`（数据库权威，不入 JWT）；复用 `RequireAuth`，新增 `RequireAdmin` |
| 审核队列 | 迭代 4（已完成） | 管理员分页查看 pending 评论；与评论分页共用分页方案 |
| 评论分页 | 迭代 3（已完成） | `page/size` + 六字段信封，默认 1/10、上限 100；与文章分页共用 `pkg/pagination` |
| 敏感词过滤 | 未排期（迭代 4 非目标） | 审核配套；命中可转 `pending` 或直接 `rejected` |
| 楼中楼回复 | 未排期（候选「互动增强」） | 需迁移加 `parent_id`，先定层级上限与父评论删除策略 |
| 点赞 | 迭代 7 第 6 项（已完成） | `post_likes` 复合主键幂等 + 分片计数 + 批量落库；仅点赞与计数，不提供取消/列表 |
| 文章草稿/发布状态 | 迭代 2（已完成） | 迭代 2 起评论只允许已发布且未删除的文章；迭代 1 所有存在的文章都视为可评论 |

迭代 1 的表结构已为审核预留：`comments.status`（默认 `pending`，阶段 1 写入 `approved`）、`deleted_at`、`updated_at`、内容与状态 CHECK。后续审核迭代只加接口、权限和查询，不重建表；切换人工审核只需把创建时的写入值从 `approved` 改为 `pending` 并补审核接口。

## 日志与可观测链路

日志分四段演进，每段可独立验收；迭代 1 只交付第一段，后三段按迭代推进。

| 阶段 | 迭代 | 内容 | 验收 |
|---|---|---|---|
| 应用侧 | 1（本变更） | `log/slog` 结构化、`LOG_LEVEL`/`LOG_FORMAT`、访问日志、`request_id` 贯穿响应与日志、GORM 同 logger、统一 404/405/panic | 日志为单行 JSON/text，可按 `request_id` 串起一次请求；无敏感信息 |
| 异步与上下文 | 2 | service 接收 `context.Context`，SQL 日志带 `request_id`；异步日志队列与满队列策略 | 慢请求可同时看到 HTTP、SQL 日志；队列满可观测 |
| 采集、存储与告警 | 6（已完成，`add-log-alerting`） | Docker API → Alloy → Loki（单机 filesystem，保留 7 天）→ Grafana LogQL；Prometheus 抓取 9091 `/metrics`，Prometheus/Loki ruler 告警经 Alertmanager 邮件通知 | 应用无需改代码即可集中查询；5xx 比例、panic、日志断流有告警 |
| 运行时可观测标准 | 6d（已实现，`add-worker-observability`） | 为 worker/Kafka/邮件链路落地标准：共享 `internal/metrics` server 生命周期与 `internal/workerobs` 指标/心跳/积压采样、结构化日志 `blog_logs=<service>` 通用采集、独立 `kafka_exporter` 消费 lag、worker/Kafka 告警、worker 看板、runbook 与隔离演练；不改顺序/重试语义 | 已实现：api/relay/transcode-worker/mail-worker `/metrics` 可抓，outbox/mail/transcode 积压与 Kafka lag 可见，13 条告警 + 抑制 + 两看板 + 10 个处置小节，配置静态检查/负例与隔离演练记录完成；新 worker 按 architecture 接入清单接入；先于迭代 7 日志缓冲演练落地 |
| 高吞吐缓冲 | 7（`add-log-pipeline`） | 应用只写 stdout → Vector → Kafka（`key=request_id` 保序）→ collector/Loki；观察积压与恢复 | 已实现并完成隔离演练（2026-12-15）：D0–D5 全通过，20,000 条批次/故障恢复/`acks=0/1/all` 对比/查询/保留清理均有真实记录；见 [`deploy/log-pipeline/README.md`](../deploy/log-pipeline/README.md) 与 [`docs/drills/2026-12-15-log-pipeline.md`](drills/2026-12-15-log-pipeline.md) |

企业环境里常见的选择：小规模直接 Docker 日志驱动 + Alloy/Vector 推 Loki；规模大或下游易抖动时在中间加 Kafka 做缓冲和削峰，Loki 只负责存储与查询。NATS/JetStream 是更轻的备选，功能近似但生态与运维经验不如 Kafka 普遍。

### 迭代 7 演练：Kafka 日志缓冲（`add-log-pipeline`）

目标是在本机把「高并发下日志不丢、可回放」跑通，不做生产级集群。日志缓冲独立为一个 change：应用不引入 Kafka producer，只写 stdout，由 Vector/Alloy 采集后写入 Kafka。

- **实施与演练状态（2026-12-15）**：已完成实现与 D0–D5 隔离演练，配置/脚本见 `deploy/log-pipeline/README.md`、`scripts/log-pipeline/`，真实输出与排障记录见 `docs/drills/2026-12-15-log-pipeline.md`；OpenSpec 变更 `add-log-pipeline`（`log-buffering` capability）已归档（`openspec/changes/archive/2026-12-15-add-log-pipeline/`），主规格已同步到 `openspec/specs/log-buffering/spec.md`，提交 `f89b966`、`9db40d0` 并已推送。关键取舍：使用 `deploy/log-pipeline/` 独立 Compose 项目/网络/卷/回环端口，不改共享观测栈；用确定性生成器输出 application JSON stdout 与控制样本；Vector 拆为 shipper（Docker 日志→Kafka，`request_id` key）与 consumer（Kafka→Loki，Loki 确认后提交 offset）；单节点 RF=1 下的 `acks=all` 不等同于多副本高可用，演练已如实记录边界。
- **拓扑**：单节点 KRaft（无 ZooKeeper），应用 → topic `app-logs` → Vector consumer → Loki → Grafana。
- **实测结果**：Colima 4 CPU / 8GiB；20,000 条批次积压/恢复、Loki 停机、强杀消费者与 shipper 缓冲均无丢失；`acks=0/1/all` 三轮均 60,000/60,000（中位数约 6.2k–6.3k records/s）；broker 非优雅停机三组均 20,000/20,000；Grafana trace `seq=[1,2,3,4]`，Loki labels 仅 `job`/`service`；短 TTL 23s 过期；清理后共享容器/卷基线无变化。
- **保留策略**：topic `retention.ms=1h`、`retention.bytes=1GB`、`segment.bytes=128MB`；Loki 保留 24h；演练结束 `docker compose -p blog-log-pipeline ... down -v --remove-orphans` 清理项目卷。
- **演练项**：
  1. 生产者用 `request_id` 作消息 key，验证同一请求日志落在同一分区、消费端顺序一致。
  2. 关掉 Vector，用压测产生积压，观察 consumer lag；恢复后确认积压追平、无丢失。
  3. 对比 `acks=0/1/all` 下的吞吐与模拟 broker 故障时的丢失情况。
  4. Vector 从 Kafka 读出后写 Loki，用 `{job="blog"} | json | request_id="trace-123"` 还原一次请求链路。
- **已记录边界**：`docker_logs` 无 checkpoint（shipper 停机窗口不补采）、不处理时间戳回退（Lima/Colima 时钟回退属环境异常，演练时临时停 VM `systemd-timesyncd` 后已恢复）、容器退出重复末行由 shipper `dedupe` 抑制；至少一次语义允许极端窗口重复；单节点 RF=1 不能证明多副本高可用。
- **不在本轮做**：多副本、跨机房、日志加密与脱敏流水线、长期归档。

## 迭代 7 — 并发与高负载（迭代 0–6 完成后）

**前置**：迭代 2 的浏览量计数与异步日志、迭代 3 的 Redis 缓存与限流、迭代 4 的审核状态机已落地。迭代 7 不新增业务功能，只把已有场景从「能跑」加固到「并发正确、可观测、扛得住压测」；点赞分片依赖点赞功能先排期，未排期则跳过。

| # | 场景 | 核心问题 | Go 原语 | 验收 |
|---|---|---|---|---|
| 0 | 压测与观测基线 | 没有基线无法证明改动有效；先暴露连接池/goroutine 泄漏 | `testing.B`、`-race`、goleak、pprof（CPU/mem/block/mutex）、连接池参数 | p50/p99、QPS、连接池占用有记录；goleak 无泄漏；压测脚本入库 |
| 1 | 热帖阅读计数（已实现并归档） | 每请求 UPDATE 会锁行、写放大 | `atomic.Uint64`、按文章分片、`time.Ticker` 批量落库、关闭时 flush、`WaitGroup` | 1 万 goroutine 并发 +1 最终精确；落库次数远小于请求数；停机不丢计数 |
| 2 | 详情页并发聚合（已实现并归档） | 文章/作者/评论数/标签/浏览量串行查询，延迟叠加 | `errgroup.WithContext`、`context.WithTimeout`、可选依赖降级 | 4 个 100ms 依赖总耗时接近 100ms；单依赖卡住时 300ms 内返回；ctx 取消可传导 |
| 3 | 缓存击穿与一致性（已实现并归档） | 热点 key 过期瞬间打穿 DB；更新后旧缓存 | `singleflight.Group`、缓存版本号保护回填、TTL 抖动、更新/删除双失效 | 1000 并发请求过期 key 只回源 1 次；更新/发布后旧快照/负缓存不回填；Redis 故障降级 DB 仍 200 |
| 4 | 接口限流加固（已实现并归档） | 限流器 map 的并发安全与生命周期易错 | `x/time/rate`、`sync.Map` 或 RWMutex + 清理 ticker、`429 + Retry-After` | 突发 N 次放行、第 N+1 次 429；并发打点无 race；空闲 limiter 被回收，map 不无限增长 |
| 5 | 异步事件与审核队列（已实现并归档） | 审核/通知不该阻塞请求；要背压、重试、幂等、优雅退出 | 有界 `chan`、`select`、worker pool、`WaitGroup`、退避重试、事件幂等键、关闭 drain | 入队成功的事件不丢；队列满有明确策略且可观测；重复事件只处理一次；停机 10s 内排空 |
| 6 | 点赞/计数分片（可选，已实现并归档） | 热帖计数分片的进阶案例 | 唯一索引幂等 + 分片 atomic + 批量落库 | 重复点赞不重复计数；并发点赞无丢失；分片 flush 正确 |

**第 0 项已实现并归档（2026-12-15）**：`add-performance-baseline` 已落地 `BenchmarkGetPost`/`BenchmarkCreateComment` 串行与并行基线、p50/p99/QPS/分配与连接池记录、`-race` 并发正确性、`goleak` 生命周期检查与 pprof 采样脚本；真实基线报告见 [benchmarks/2026-12-15-iteration7-baseline.md](benchmarks/2026-12-15-iteration7-baseline.md)，入口脚本为 [scripts/bench-baseline.sh](../scripts/bench-baseline.sh)、[scripts/bench-profile.sh](../scripts/bench-profile.sh)，按需运行、不接入 `make verify`/CI。变更已归档到 `openspec/changes/archive/2026-12-15-add-performance-baseline/`，主规格同步为 `openspec/specs/performance-baseline/spec.md`。未改动产品业务代码；迭代 7 第 1–6 项仍未完成。

**第 4 项已实现并归档（2026-12-15）**：change `harden-rate-limiter`（新 capability `rate-limit-hardening`）新增 `rate_limit_max_entries`（默认 10000）给每个限流器 map 加硬上限，满时删 `lastSeen` 最早的记录；`Close()` 用 `WaitGroup` 等待清理 goroutine 退出。不改 429/`Retry-After`、路由或指标。变更已归档到 `openspec/changes/archive/2026-12-15-harden-rate-limiter/`，主规格同步为 `openspec/specs/rate-limit-hardening/spec.md`；`middleware/config/router/internal/app` 测试与 `make check-matrix ALL=1`、`make check-tests` 已通过。

**第 1 项已实现并归档（2026-12-15）**：change `shard-view-counter`（修改 `posts` 规格）将 `pkg/counter.Counter` 改为每篇文章固定 16 分片 `atomic.Int64`，`Inc` 读锁查表并随机分片累加，`Pending`/`TakeBatch` 汇总 16 片；保留 5 秒 ticker 批量落库、失败回加与停机 `FlushAllViews`。新增 `TestCounterConcurrent10000`、`TestPostServiceFlushViewsBatchesManyRequests` 等测试；变更已归档到 `openspec/changes/archive/2026-12-15-shard-view-counter/`，主规格已同步为 `openspec/specs/posts/spec.md`。

**第 2 项已实现并归档（2026-12-15）**：change `parallelize-post-detail`（修改 `posts` 规格）在缓存未命中路径用 `errgroup.WithContext` 并发查询文章+作者（`FindPublishedWithAuthor` 一条 JOIN）与标签（`FindPostTags`），整体 300ms 超时；通用聚合函数支持必选失败取消其他任务、可选失败降级与 context 取消传导；缓存命中路径和响应契约不变。测试见 `docs/testing.md` 迭代 7 第 2 项；变更已归档到 `openspec/changes/archive/2026-12-15-parallelize-post-detail/`，主规格已同步为 `openspec/specs/posts/spec.md`。

**第 3 项已实现并归档（2026-12-15）**：change `harden-post-cache-consistency`（修改 `posts` 规格）在 `PostService` 增加单个 `cacheEpoch uint64`：写操作成功先递增版本再双删缓存，读 miss 查库前记录版本、回填后版本变化则删除刚写入的 detail/miss key，阻止更新/发布与回填竞态留下旧值；新增确定性竞态测试 `TestDetailBackfillSkippedAfterUpdate`、`TestNegativeCacheBackfillSkippedAfterPublish`、1000 并发单飞回源测试 `TestCacheBreakdown1000ConcurrentOneSource`、并发版本测试 `TestCacheEpochConcurrentInvalidateAndFill`，并把并发读更新测试从 `time.Sleep` 改为信号触发。测试说明见 `docs/testing.md` 迭代 7 第 3 项；变更已归档到 `openspec/changes/archive/2026-12-15-harden-post-cache-consistency/`，主规格已同步为 `openspec/specs/posts/spec.md`。

**第 5 项已实现并归档（2026-12-15）**：change `add-async-event-queue`（新 capability `async-event-queue`）新增 `pkg/eventqueue` 有界事件队列，包含 worker pool、幂等键去重（TTL 10m、上限 10000 条）、指数退避最多 3 次重试、panic 恢复、`Stats()`、`Close(ctx)` 超时取消与放弃计数；审核成功（approved/rejected）后非阻塞提交 `comment_moderation_audit` 审计事件，handler 只写结构化审计日志，队列满/关闭/重复不影响审核响应与 outbox 通知。Prometheus 暴露 enqueued/processed/retries/failed/duplicates/abandoned/rejected{reason}/pending/inflight 指标，应用关闭时在 HTTP 停止后、limiter/cache/DB 前最多等 10 秒排空。测试说明见 `docs/testing.md` 迭代 7 第 5 项；变更已归档到 `openspec/changes/archive/2026-12-15-add-async-event-queue/`，主规格已同步为 `openspec/specs/async-event-queue/spec.md`。

**第 6 项已实现并归档（2026-12-15）**：change `add-post-likes`（新 capability `post-likes`）新增迁移 `000011_post_likes`：`posts.like_count`（非负 CHECK）与 `post_likes` 复合主键 `(user_id, post_id)`、级联外键和 `idx_post_likes_post_id`；新增受保护接口 `POST /api/v1/posts/:id/like`，只允许登录用户对已发布未软删文章点赞，唯一键幂等且仅首次插入计数，响应仅含 `post_id/liked/like_count`；`LikeService` 复用 `pkg/counter.Counter` 16 分片计数，按 `like_flush_interval` 批量 `UPDATE`，失败整批回加，停机排空；配置新增 `like_flush_interval/timeout/batch_size`。测试说明见 `docs/testing.md` 迭代 7 第 6 项；变更已归档到 `openspec/changes/archive/2026-12-15-add-post-likes/`，主规格已同步为 `openspec/specs/post-likes/spec.md`。已知边界：不取消点赞、不做点赞列表、不改现有文章 DTO；单实例内存计数强杀会丢失未 flush 增量。

**最终压测报告与并发测试归档已完成（2026-12-15）**：最终报告见 [benchmarks/2026-12-15-iteration7-final.md](benchmarks/2026-12-15-iteration7-final.md)，对应提交 `77a626a`；使用同一夹具复测 GetPost/CreateComment 串并行并对比基线，采集 CPU/heap/block/mutex pprof，归档 `go test -race -p 1 ./... -count=1` 全量并发与生命周期结果。结论：GetPost 串/并行中位数约为基线 2.5–2.7 倍，CreateComment 基本持平，连接池无等待，全量 `-race` 通过；按需压测脚本与报告不进入 `make verify`、`make test` 或 CI。

**实施顺序**：0 压测基线 → 1/3/4 加固 → 2 聚合 → 5 队列 → 6 可选 → 日志链路 Kafka 缓冲演练 → 最终压测报告与并发测试归档（可作为迭代 7 的验收材料，不进 CI 的压测单独存放）。

**非目标**：分布式锁、多实例任务协调、跨实例计数一致性——这些留到迭代 7 之后的「企业级后续」再评估。本项目已在 3.5（转码）、4.5（邮件）、日志缓冲三处使用 Kafka；此外不引入其他 MQ。

## 每轮固定动作

0. 设计前按 [timing.md](timing.md) §3 填跨层副作用表、回答三问，结论写进对应 change 的 tasks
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

更多消息场景（延迟队列、领域事件扇出、跨服务订阅）→ OpenTelemetry 链路追踪 → CI/CD 与灰度 → K8s/服务网格 → 分库分表/多机房容灾。每项注明"解决什么问题"，不堆名词。跨实例一致性、分布式锁与多副本 Kafka 在迭代 7 完成并明确单实例边界后再评估。
