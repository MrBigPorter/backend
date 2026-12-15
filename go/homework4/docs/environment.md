# 环境配置

本文讲配置项与工具清单；启动、测试、模拟生产的具体命令见 [runbook.md](runbook.md)。

## 1. 本机基础环境（一次性）

| 项 | 现状 | 要做 |
|---|---|---|
| Go | 1.27.4 已装 | — |
| Docker CLI | 29.6.1 已装 | — |
| Docker daemon（colima） | 运行中（Virtualization.Framework，aarch64） | 重启电脑后先 `colima start` |
| Docker Compose | v5.3.1 已装 | — |
| curl | 已装 | 冒烟脚本 |
| jq | 1.7.1 已装 | 从登录响应提取 token |
| psql | 18.4 已装 | 连 5433 验证 |
| make | GNU Make 3.81 已装 | 迭代 1 起用 |
| 端口 5432 | 本机 PG 18.4 占用 | 项目统一用 5433 |
| 端口 8080 | 空闲 | app HTTP |
| Git | homework4 不是仓库 | 迭代 6 加 CI 前再 init（可选） |

## 2. 数据库容器（compose 设计）

| 项 | 值 |
|---|---|
| 镜像 | postgres:18-alpine |
| 容器名 | blog-db |
| 账号/密码/库 | blog / blog / blog |
| 端口 | 宿主机 `127.0.0.1:5433` → 容器 5432（仅开发期映射，只绑回环） |
| 数据卷 | pg_data:/var/lib/postgresql（18+ 新布局，数据在子目录 `18/docker`） |
| 健康检查 | pg_isready -U blog -d blog（5s 间隔） |

## 3. 应用配置（Viper，迭代 0 起）

配置文件在 `config/`，`CONFIG_ENV` 选择环境（默认 dev，只允许 `dev/test/prod`），`CONFIG_DIR` 可改配置目录（默认 `config`）：

| 文件 | 用途 |
|---|---|
| config.dev.yaml | 开发默认值，克隆即可跑 |
| config.prod.yaml | 生产骨架，密钥留空，由环境变量注入 |

`config.dev.yaml` 的核心项：

```yaml
port: 8080
database_url: "host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable"
jwt_secret: "dev-secret-change-me-at-least-32-bytes"
log_level: info       # dev 默认 info
log_format: text      # dev 默认 text；prod 用 json
db_max_open_conns: 25         # 连接池上限；PG max_connections=100，按实例数分摊
db_max_idle_conns: 10         # 空闲连接；默认值 2 会导致频繁建连
db_conn_max_lifetime: 30m     # 定期换连接，规避 DNS 变更与 idle timeout
db_conn_max_idle_time: 10m    # 空闲连接保留时间，超时归还 PG 槽位
request_timeout: 3s           # 单请求处理时限；超过且未写出响应 → 504
view_flush_interval: 5s       # 浏览量内存计数批量落库间隔
view_flush_timeout: 2s        # 单次落库 / 停机 FlushAllViews 的超时
view_flush_batch_size: 500    # 单批落库的文章数
like_flush_interval: 5s       # 点赞计数内存分片批量落库间隔
like_flush_timeout: 2s        # 单次点赞落库 / 停机 FlushAllLikes 的超时
like_flush_batch_size: 500    # 单批落库的文章数
log_queue_size: 1024          # 访问日志异步队列容量；满了立即丢弃并计数
event_queue_size: 256         # 审核审计事件队列容量；满了立即拒绝并计数
event_queue_workers: 4        # 审核审计事件 worker 数
redis_addr: "localhost:6380"  # 开发期容器（宿主 6380）；置空禁用缓存，容器联调写 redis:6379
redis_password: ""            # 本地为空；生产由平台注入
redis_db: 0
cache_ttl_seconds: 60         # 详情缓存基础 TTL；实际写入再加 0–15s 抖动
rate_limit_enabled: true      # 公开读与登录/注册按 IP 限流；false 时 router 不挂中间件
rate_limit_rps: 5             # 平均速率：每秒补 5 个令牌
rate_limit_burst: 10          # 桶容量：瞬时最多放行 10 个请求
rate_limit_idle_seconds: 300  # 超过 5 分钟未出现的 IP 从 map 中回收
rate_limit_max_entries: 10000 # 每个限流器 map 最多保留的记录数，满了淘汰最久未出现的 key
```

- 连接池：`db.New` 通过 `db.WithPool` 调用 `SetMaxOpenConns` / `SetMaxIdleConns` / `SetConnMaxLifetime` / `SetConnMaxIdleTime`，不设置时 `database/sql` 默认 `MaxOpenConns=0`（无上限），1000 并发就会打满 PostgreSQL 的 `max_connections`。超出上限的请求排队等待，等待超过请求超时则返回 504，而不是 `connection refused`
- 启动校验：`db_max_open_conns >= 1`、`0 <= db_max_idle_conns <= db_max_open_conns`、`db_conn_max_lifetime > 0`、`db_conn_max_idle_time > 0`，非法值在连库前退出
- 请求与后台任务校验：`request_timeout` 必须在 `(0, 10s)` 之间（10s 是迭代 2 定下的保守上限，远小于 35s 的优雅关闭等待）；`view_flush_interval > 0`、`view_flush_timeout > 0`、`view_flush_batch_size > 0`、`like_flush_interval > 0`、`like_flush_timeout > 0`、`like_flush_batch_size > 0`、`log_queue_size > 0`、`event_queue_size > 0`、`event_queue_workers > 0`
- 缓存：`redis_addr` 为空表示禁用，启动时注入 `cache.Noop{}`；非空但 500ms 内 Ping 失败只 warn，服务照常启动。缓存只覆盖公开详情，key、TTL、失效与降级规则见 [architecture.md](architecture.md) §4.1
- 缓存校验：`cache_ttl_seconds > 0`、`redis_db >= 0`；详情 TTL = `cache_ttl_seconds` + 0–15s 抖动，由 `PostService.detailTTL()` 计算，启动时经 `WithCacheTTL` 注入
- 限流：只挂公开读接口与 `POST /login`、`POST /register`；同一 IP 共享令牌桶，`rate_limit_rps` 管平均速率、`rate_limit_burst` 管瞬时突发，`OPTIONS` 与 `/healthz` 不消耗令牌。超限返回 429/`42900` 并带 `Retry-After`，见 [errors.md](errors.md) §2.1
- 限流校验：即使 `rate_limit_enabled=false`，`rate_limit_rps > 0`、`rate_limit_burst > 0`、`rate_limit_idle_seconds > 0`、`rate_limit_max_entries > 0` 仍会在启动时校验；`rate_limit_idle_seconds/2` 为回收 ticker 间隔，最小 1s。公开 IP 与上传 `user:<id>` 两个限流器各自最多保存 `rate_limit_max_entries` 条记录，插入新 key 且已满时淘汰 `lastSeen` 最早的记录；被淘汰的 key 再次出现时重新计数
- 行为约定：请求超过 `request_timeout` 且 handler 还没写出响应时返回 504/`50400`；浏览量每 `view_flush_interval` 批量落库一次，停机时在 `view_flush_timeout` 内把剩余增量写完；点赞计数每 `like_flush_interval` 批量落库一次，停机时在 `like_flush_timeout` 内排空 `FlushAllLikes`，未落库增量会丢失（已知近似边界）；访问日志队列有界，满了立即丢弃并累计 `access_log_dropped_total`，由后台周期上报

### 3.1 文件上传（Cloudflare R2）

上传配置在 `config.dev.yaml` / `config.prod.yaml` 与 `.env` 中，键名与默认值：

| key | 默认 | 说明 |
|---|---|---|
| `UPLOAD_ENABLED` | `true` | `false` 时注入 Disabled，上传接口返回 503/`50301` |
| `R2_ACCOUNT_ID` | 空 | 用于拼 endpoint |
| `R2_ENDPOINT` | 空 | 留空时用 `https://<account_id>.r2.cloudflarestorage.com` |
| `R2_REGION` | `auto` | R2 固定 `auto` |
| `R2_ACCESS_KEY_ID` / `R2_SECRET_ACCESS_KEY` | 空 | 只从环境注入，绝不写进 yaml |
| `R2_PRIVATE_BUCKET` | 空 | 暂存 `incoming/`、附件 `files/`、HLS `hls/` |
| `R2_PUBLIC_BUCKET` | 空 | 只放已校验头像 |
| `R2_PUBLIC_BASE_URL` | 空 | 公开桶域名，必须 `https://` 且末尾不带 `/` |
| `UPLOAD_PRESIGN_TTL` | `15m` | 图片/文档预签名 PUT 有效期 |
| `UPLOAD_PRESIGN_TTL_VIDEO` | `1h` | 视频预签名 PUT；100 MB 慢网需要更久 |
| `UPLOAD_PENDING_TTL` | `24h` | pending 行清理期限 |
| `UPLOAD_FILE_URL_TTL` | `15m` | 附件下载/播放签名 GET 有效期 |
| `UPLOAD_REQUEST_TIMEOUT` | `30s` | complete/delete 组请求超时 |
| `UPLOAD_AVATAR_MAX_BYTES` | `2097152` | 头像 2 MiB |
| `UPLOAD_IMAGE_MAX_BYTES` | `10485760` | 图片 10 MiB |
| `UPLOAD_VIDEO_MAX_BYTES` | `104857600` | 视频 100 MiB |
| `UPLOAD_DOCUMENT_MAX_BYTES` | `26214400` | PDF/ZIP 25 MiB |
| `UPLOAD_AVATAR_MAX_DIMENSION` | `1024` | 头像每边像素上限 |
| `UPLOAD_IMAGE_MAX_DIMENSION` | `8192` | 通用图片每边像素上限 |
| `UPLOAD_MAX_PENDING_PER_USER` | `20` | 每用户未完成上传数上限 |
| `UPLOAD_USER_QUOTA_BYTES` | `1073741824` | 每用户原始文件配额 1 GiB |
| `UPLOAD_RATE_RPS` / `UPLOAD_RATE_BURST` | `1` / `10` | 上传接口按用户令牌桶 |

- 启动校验：TTL 范围 `presign`/`file_url` 1m–1h、`pending` 1h–7d、`request_timeout` 5–60s；大小与数量必须为正；`avatar ≤ image ≤ video`；头像尺寸上限不大于通用图片；公开域名必须 https 且无尾斜杠。`upload_request_timeout` 还要满足「加 5s 余量 ≤ `WriteTimeout` 45s」且「≤ 优雅关闭等待 35s」，因此实际上限是 30s（`31s`/`45s` 启动失败）。所有非法项用 `errors.Join` 一次报全
- R2 降级：`upload_enabled=false` → Disabled；`upload_enabled=true` 且 R2 字段**全空**时，`dev`/`test` 降级 Disabled 并 warn，`prod` 启动失败（`storage: upload_enabled=true 但 R2 配置为空`）；字段**部分缺失**时所有环境启动失败，错误列出缺少项（`storage: R2 配置不完整，缺少 ...`）。同一开关会传给 `UserService`：关闭时带 `avatar_file_id` 的资料更新返回 503/`50301`，只改昵称和解绑头像不受影响
- 生产必填：`UPLOAD_ENABLED=true` 时必须提供 `R2_ACCOUNT_ID`（或 `R2_ENDPOINT`）、`R2_ACCESS_KEY_ID`、`R2_SECRET_ACCESS_KEY`、`R2_PRIVATE_BUCKET`、`R2_PUBLIC_BUCKET`、`R2_PUBLIC_BASE_URL`
- 日志脱敏：只记 `request_id/file_id/user_id/purpose/size/status`；预签名 URL、`Authorization`、R2 access key/secret 绝不进日志
- 上传组中间件顺序：`RequireAuth` → `Timeout(UPLOAD_REQUEST_TIMEOUT=30s)` → 按 `user:<id>` 限流。超时必须由上传组自己挂：`context.WithTimeout` 只能收紧、不能延长父组 deadline，公开组的 3s 无法继承成 30s。上传组与公开组各用独立的 `RateLimiter` 实例，桶互不消耗，关闭时随 `deps.close` 一起 `Close`
- HTTP 硬超时：`ReadHeaderTimeout=5s`、`ReadTimeout=10s`、`WriteTimeout=45s`、`IdleTimeout=60s`；SIGTERM 后优雅关闭最多等 35s。`WriteTimeout`/关闭等待与 `UPLOAD_REQUEST_TIMEOUT` 的预算校验见 §3.1 启动校验

- 优先级：环境变量 > 配置文件（Viper `AutomaticEnv` + `SetEnvKeyReplacer(".", "_")`）
- 生产用 `DATABASE_URL`、`JWT_SECRET`、`PORT`、`LOG_LEVEL`、`LOG_FORMAT` 覆盖 yaml，不把密钥写进文件；连接池用 `DB_MAX_OPEN_CONNS`、`DB_MAX_IDLE_CONNS`、`DB_CONN_MAX_LIFETIME`、`DB_CONN_MAX_IDLE_TIME`（如 `30m`）覆盖；请求与后台任务用 `REQUEST_TIMEOUT`、`VIEW_FLUSH_INTERVAL`、`VIEW_FLUSH_TIMEOUT`、`VIEW_FLUSH_BATCH_SIZE`、`LIKE_FLUSH_INTERVAL`、`LIKE_FLUSH_TIMEOUT`、`LIKE_FLUSH_BATCH_SIZE`、`LOG_QUEUE_SIZE` 覆盖；缓存用 `REDIS_ADDR`、`REDIS_PASSWORD`、`REDIS_DB`、`CACHE_TTL_SECONDS` 覆盖；限流用 `RATE_LIMIT_ENABLED`、`RATE_LIMIT_RPS`、`RATE_LIMIT_BURST`、`RATE_LIMIT_IDLE_SECONDS` 覆盖；指标用 `METRICS_ENABLED`、`METRICS_BIND` 覆盖
- 日志只写 stdout，不落文件、不进数据库；`LOG_LEVEL` 支持 `debug/info/warn/error`，`LOG_FORMAT` 支持 `text/json`，非法值启动失败
- prod 默认 `warn`：2xx 访问日志不出；**启用观测栈告警的环境必须设 `LOG_LEVEL=info`**，否则每 5 分钟的 `heartbeat` 日志被过滤，Loki `ApiLogSilence` 会误报，worker 心跳日志也缺失。排障时临时 `LOG_LEVEL=info`；采集、存储与告警链路见 [observability.md](observability.md)
- 启动校验：`env` 只能是 `dev/test/prod`；端口 1–65535；`DATABASE_URL` 去空白后非空；`JWT_SECRET` 非空，且 prod 拒绝开发默认值。任一不满足都在连库、监听前退出
- 运行模式：prod 时 `router.New` 在创建 engine 前设 `gin.ReleaseMode`，日志不再打印路由表；dev/test 为 debug
- 可信代理：由 `trusted_proxies` 配置，空值等价于 `SetTrustedProxies(nil)`，不信任任何代理；`ClientIP()` 取 TCP 对端地址，`X-Forwarded-For` / `X-Real-IP` 不会被采信。反代与 Swagger / CORS 详见 §3.3
- `.env` 可选：本地临时覆盖时 `set -a; source .env; set +a`；不加载也能跑，yaml 已有默认值

### 3.2 通知邮件（SMTP / Mailpit）

邮件链路配置在 `config.dev.yaml` / `config.prod.yaml` 与 `.env` 中，键名与默认值：

| key | 默认 | 说明 |
|---|---|---|
| `MAIL_ENABLED` | `true`（dev）/ `false`（prod yaml） | `false` 时 mail-worker 直接退出，不连 DB/SMTP |
| `KAFKA_MAIL_TOPIC` | `notification.email` | relay 发布、worker 订阅 |
| `KAFKA_MAIL_DLQ_TOPIC` | `notification.email.dlq` | 耗尽或永久失败的消息 |
| `KAFKA_MAIL_CONSUMER_GROUP` | `mail-workers` | 同组多 consumer 分摊分区 |
| `MAIL_WORKERS` | `2` | consumer 数量，1–8 |
| `MAIL_MAX_ATTEMPTS` | `4` | 配置契约；投递行登记使用迁移默认值 4 |
| `MAIL_RETRY_BACKOFF` | `1m,5m,15m` | 第 N 次失败用第 N 个间隔 |
| `MAIL_SEND_TIMEOUT` | `10s` | 单封邮件发送 deadline，1–30s |
| `MAIL_STALE_LOCK` | `2m` | `processing` 超过该时长视为 worker 已死 |
| `MAIL_SHUTDOWN_TIMEOUT` | `15s` | SIGTERM 后等在途邮件的宽限 |
| `MAIL_RETENTION` | `720h` | `sent`/`failed` 记录保留期，1–365 天 |
| `SMTP_HOST` | `localhost` | dev 指向 Mailpit；prod 由环境变量注入 |
| `SMTP_PORT` | `1025`（dev）/ `587`（prod） | 1–65535 |
| `SMTP_USERNAME` / `SMTP_PASSWORD` | 空 | 只从环境注入，绝不写进 yaml 或日志 |
| `SMTP_FROM` | `no-reply@blog.local` | 发件地址，必须是合法邮箱 |
| `SMTP_FROM_NAME` | `博客` | 显示名，按 QEncoding 编码 |
| `SMTP_TLS_MODE` | `none`（dev）/ `starttls`（prod） | `none` / `starttls` / `tls` |
| `MAIL_VERIFY_BASE_URL` | `http://localhost:8080` | 验证邮件链接前缀，必须是 http/https 完整地址；prod 必须改成对外可访问的域名（如 `https://blog.example.com`），否则用户收到的链接打不开 |

- 启动校验：`mail_verify_base_url` 非空且为 http/https 完整地址；`mail_workers` 1–8；`mail_max_attempts` 1–10；发送超时 1–30s；stale lock 1–30m 且大于发送超时；关闭宽限 5s–1m；保留期 1–365 天；topic/消费组非空；退避可解析；SMTP 端口 1–65535、TLS 模式三选一。`mail_enabled=true` 时 `smtp_host`、`smtp_from` 必填，且 `smtp_from` 必须能通过 `mail.ParseAddress`
- 关闭邮件功能：`mail_enabled=false` 时 worker 在连库、连 SMTP 之前正常退出，进程不会反复重启
- 本地 Mailpit：`docker compose up -d mailpit mail-worker`；`127.0.0.1:1025` 是 SMTP 端口，`http://127.0.0.1:8025` 是 Web UI。Mailpit 无认证、明文，只用于本地
- 优先级与其它配置一致：环境变量 > yaml。生产只通过环境变量注入 `SMTP_*`，yaml 里保持空值
- 日志脱敏：只记 `delivery_id/event_type/attempt`；收件邮箱、`template_data`、SMTP 密码绝不进日志

### 3.3 接口生产化（Swagger / CORS / 可信代理）

三项配置在 `config/config.dev.yaml` / `config.prod.yaml` 与 `.env` 中，键名与默认值：

| key | 默认 | 说明 |
|---|---|---|
| `SWAGGER_ENABLED` | dev/test `true`，prod `false` | 开启时托管 `GET /swagger/index.html` 与 `/swagger/doc.json`；关闭时不注册该路由，返回 404 |
| `CORS_ALLOWED_ORIGINS` | 空 | 逗号分隔的完整 origin（如 `https://app.example.com`）；空 = 不发任何 CORS 头（仅同源）。不能写 `*`、带路径或尾斜杠 |
| `TRUSTED_PROXIES` | 空 | 逗号分隔的 IP/CIDR（如 `127.0.0.1/32,10.0.0.0/8`）；空 = 不信任任何代理，`ClientIP()` 用 TCP 对端地址 |

- 启动校验：`cors_allowed_origins` 每项必须是 `http://` 或 `https://` 完整 origin，拒绝 `*`、路径、尾斜杠、查询串、fragment、userinfo；`trusted_proxies` 每项必须是合法 IP 或 CIDR；非法值在连库、监听前退出，用 `errors.Join` 一次报全
- 可信代理语义：仅当 TCP 来源地址命中名单时才采信 `X-Forwarded-For` / `X-Real-IP`（多级代理取最右侧非可信 IP）；不在名单的来源照样能访问，但转发头被忽略，`ClientIP()` 仍取真实连接地址。它决定限流桶与访问日志的 `client_ip`，不负责拒绝请求
- Caddy 反代示例（与本机同宿主机，Caddy 反代到 `127.0.0.1:8080`）：`trusted_proxies: "127.0.0.1/32"`；生产 Compose 已在 `deploy/compose.prod.yml` 默认注入 `TRUSTED_PROXIES: ${TRUSTED_PROXIES:-127.0.0.1/32}`。容器视角下若来源是 Docker 网桥网关（如 `172.18.0.1`），改为实际网段（如 `172.18.0.0/16`），只填真实反代网段，切勿写 `0.0.0.0/0`
- CORS 行为：只对名单内 origin 回 `Access-Control-Allow-Origin`、`Vary: Origin`、`Access-Control-Expose-Headers: X-Request-ID`；不启用 `Access-Control-Allow-Credentials`（认证走 Bearer）。预检 `OPTIONS` 在鉴权与限流之前直接返回 204；不在名单的 origin 不发 CORS 头，业务请求照常处理
- 生产示例：前端与 API 不同 origin 时设 `CORS_ALLOWED_ORIGINS=https://app.example.com`（多个用逗号分隔）；同域经 Caddy 反代则留空。验证：`curl -i -X OPTIONS http://127.0.0.1:8080/api/v1/posts -H 'Origin: https://app.example.com' -H 'Access-Control-Request-Method: POST'`，期望 204 且带 `Access-Control-Allow-Origin`

### 3.4 可观测性指标（Prometheus）

| key | 默认 | 说明 |
|---|---|---|
| `METRICS_ENABLED` | `true` | 是否启动独立指标 server；`false` 时完全不监听 |
| `METRICS_BIND` | `127.0.0.1:9091` | 指标监听 `host:port`；不能带 `http://` 前缀，端口 1–65535；启动前校验 |

- 指标只走独立端口 `GET /metrics`，主端口 8080 不提供 `/metrics`（404）
- 监听失败（端口占用等）直接让启动失败，不静默降级；关闭超时只记日志，不改变退出码
- 同一组 `METRICS_ENABLED` / `METRICS_BIND` 也适用于三个 worker（迭代 6d `add-worker-observability`）：API 与 worker 各自注册独立 registry/指标 server，指标清单、worker 标准指标与积压采样见 [observability.md](observability.md) 第 5 节
- 容器部署（`deploy/runtime.env`）设 `METRICS_ENABLED=true`、`METRICS_BIND=0.0.0.0:9091`、`LOG_FORMAT=json`、`LOG_LEVEL=info`，由同 `observability` 网络的 Prometheus 分别抓取 `api:9091`、`relay:9091`、`worker:9091`（逻辑 `service=transcode-worker`）、`mail-worker:9091`；**不要把 9091 发布到宿主**。本地根 compose 的 `api`/`outbox-relay`/`transcode-worker`/`mail-worker` 在容器内同样监听 `0.0.0.0:9091`，仅 `api` 发布回环 `127.0.0.1:9091` 方便调试；worker 无宿主端口，用 Prometheus 或观测网络内访问验证
- 完整指标清单、标签规则与排错见 `docs/observability.md`
- 验证：API `curl -s http://127.0.0.1:9091/metrics | grep -E 'http_requests_total|db_pool_'`；worker 用 `docker compose exec -T prometheus wget -qO- http://outbox-relay:9091/metrics | grep -E '^worker_|^outbox_'` 等（本地根 compose 示例）

### 3.5 可观测栈与告警邮件（`--profile observability`）

| key | 默认 | 说明 |
|---|---|---|
| `GRAFANA_ADMIN_PASSWORD` | 根 compose 本地默认 `blog-local-admin`；prod 无默认 | Grafana 管理员密码，只从环境注入；prod 启用观测栈前必须在 `runtime.env` 填写 |
| `ALERT_EMAIL_TO` | 根 compose `ops@blog.local` | 告警收件地址；prod 必填 |
| `ALERT_SMTP_HOST` | 根 compose `mailpit` | Alertmanager SMTP 主机；prod 必填 |
| `ALERT_SMTP_PORT` | 根 compose `1025`；示例模板 `587` | Alertmanager SMTP 端口 |
| `ALERT_SMTP_USER` / `ALERT_SMTP_PASSWORD` | 空 | 需要认证时成对填写；只在 `runtime.env` / 根 compose 本地默认中，绝不进仓库配置与日志 |
| `ALERT_SMTP_FROM` | 根 compose `alertmanager@blog.local` | 告警邮件发件地址；prod 必填 |
| `ALERT_SMTP_REQUIRE_TLS` | 根 compose `false`；示例模板 `true` | 根本地 Mailpit 无 TLS；生产真实 SMTP 通常为 `true` |

- 与 mail-worker 的 `SMTP_*` 分开：`ALERT_SMTP_*` 专供 Alertmanager 发告警邮件，`SMTP_*` 供业务通知邮件
- 本地演练用根 compose 的 Mailpit（`mailpit:1025`，无认证/无 TLS），根 compose 已注入本地默认值；生产由 `deploy/compose.base.yml` 通过 `runtime.env` 注入，`deploy.sh prod` 启动前检查必填变量非空且报错不打印值
- `LOG_LEVEL=info` 是日志告警前提，见 §3.4 与 §3 日志说明；worker 日志使用同一 `LOG_FORMAT=json` / `LOG_LEVEL=info` 运行时变量，容器标签 `blog_logs=<service>`（`api`/`relay`/`transcode-worker`/`mail-worker`）
- 观测栈六个服务（`loki`/`alloy`/`grafana`/`prometheus`/`alertmanager`/`kafka-exporter`）由共享 Compose 统一定义；`kafka-exporter` 只读过滤 `transcode-workers`/`mail-workers` 与四个业务/DLQ topic，无宿主端口，broker 网络由根 `default` / deploy `internal` 覆盖接入，Kafka 不加入观测网络
- Prometheus 规则共 13 条（API 3 条 + worker/Kafka 10 条），Loki ruler 保留 `ApiPanic`/`ApiLogSilence`；Grafana 文件夹 Blog 含 API 与 worker 两张看板；`WorkerDown` 按 `service` 抑制同服务心跳/采样/积压告警，Kafka 告警不被抑制
- 完整组件、端口、保留期、静态校验与排查见 [observability.md](observability.md)，告警处置见 [runbook.md](runbook.md)

## 4. Go 模块与依赖

- `go mod init blog`
- 依赖：gin、gorm.io/gorm、gorm.io/driver/postgres、golang-jwt/jwt/v5、golang.org/x/crypto（bcrypt）、spf13/viper
- 迭代 1 新增：`github.com/golang-migrate/migrate/v4`（含 `database/pgx/v5`、`source/iofs`）；不需要单独安装 migrate CLI，统一走 `go run ./cmd/migrate` / `make migrate-*`
- 迭代 3.5 新增：`github.com/aws/aws-sdk-go-v2`（`credentials`、`service/s3`），用于 R2 预签名与对象操作；不需要安装 AWS CLI
- 国内网络可设 `GOPROXY=https://goproxy.cn,direct`
- 验证：`go mod tidy && go build ./...`

## 5. 工具按迭代引入

| 迭代 | 工具 | 用途 |
|---|---|---|
| 0 | curl、jq、Postman（可选）、Viper、air（热重载） | 冒烟测试、配置加载、改代码自动重启 |
| 1 | make、golang-migrate（Go 库 + `cmd/migrate`，不装 CLI） | 迁移、命令入口 |
| 3 | redis-cli（容器内） | 查缓存 key |
| 6 | swag CLI、golangci-lint | 生成 Swagger、静态检查 |

## 6. 环境文件与忽略

- `.env`：本地文件，**不随仓库分发**（`.gitignore` 已忽略）；新克隆先 `cp .env.example .env`，需要时再 `set -a; source .env; set +a` 导入
- `.env.example`：随仓库分发的完整模板，包含 `CONFIG_ENV`、`CONFIG_DIR`、`DATABASE_URL`、`JWT_SECRET`、`PORT`、`LOG_LEVEL`、`LOG_FORMAT`、可选的连接池变量，以及 `REQUEST_TIMEOUT`、`VIEW_FLUSH_*`、`LOG_QUEUE_SIZE`、`RATE_LIMIT_*`、`UPLOAD_*`、`R2_*`，只放开发默认值与空占位，不放真实凭据
- `.gitignore`：`.env`、`*.log`、`.DS_Store`、`tmp/`（air 产物）、`/blog`（构建产物）、`*.test`
- 不使用 SQLite，不产生 blog.db

## 7. 验证清单

```bash
go version                                # go1.27.4
docker compose version                    # v5.x
colima status                             # running
docker compose up -d --wait db            # 拉起并等 healthy
psql "host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable" -c 'select 1'
set -a; source .env; set +a            # 可选：先 cp .env.example .env，再用它覆盖 yaml 默认值
go build ./...
make migrate-up                           # 迭代 1 实现后：先迁移
go run .
curl -s localhost:8080/healthz            # 迭代 1 已实现：含 2 秒数据库 ping；可用 200，不可用 503
curl -si -H 'X-Request-ID: trace-123' localhost:8080/api/v1/posts | head -1
LOG_LEVEL=debug LOG_FORMAT=json go run .  # 临时看调试日志（JSON 输出）
```

## 8. 常见坑

| 坑 | 现象 | 解法 |
|---|---|---|
| 5432 被本机 PG 占用 | 端口冲突/连错库 | 统一用 5433 |
| colima 未启动 | cannot connect to docker daemon | `colima start` |
| `.env` 没被加载 | 连库用默认值或报错 | `source .env` 或用 direnv（yaml 有默认值时可不加载） |
| 改了 yaml 不生效 | 仍是旧值 | 环境变量优先级更高，先 `printenv DATABASE_URL` 检查 |
| 首次拉镜像慢 | up 卡住 | 等 pull，或先 `docker pull postgres:18-alpine` |
| 删卷丢数据 | 数据消失 | 备份 pg_data，别随意 `down -v` |
| sslmode=disable 用于生产 | 安全风险 | 仅本地开发 |
| 默认 JWT_SECRET 上线 | token 可伪造 | 生产换 Secret 并轮换 |

## 9. 阶段 1 不需要

Redis（迭代 3）、Prometheus/Swagger（迭代 6）、K8s/CI（迭代 6）；`migrate` CLI 也不需要——迁移以 Go 库方式编译进 `cmd/migrate`。测试库 `blog_test` 是迭代 1 的必备项。
