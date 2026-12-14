# 架构设计

## 一、技术选型

| 领域 | 选型 | 理由 |
|---|---|---|
| Web 框架 | Gin | 作业要求；中间件模型清晰 |
| ORM | GORM | 作业要求；关联、软删除、钩子齐全 |
| 数据库 | PostgreSQL 18（Docker，宿主机 5433） | 真实项目常用；本机 5432 已被占用 |
| 认证 | JWT（golang-jwt/jwt/v5） | 作业要求；v5 为维护中的版本 |
| 密码 | bcrypt | 作业要求；自带盐 |
| 配置 | Viper（config.dev.yaml / config.prod.yaml + 环境变量覆盖） | 一步到位：多环境只换文件，密钥仍走环境变量 |
| 迁移 | AutoMigrate（迭代 0）→ golang-migrate（迭代 1） | 先跑通，再补版本化 |
| 缓存 | Redis（迭代 3） | 详情热点缓存、限流 |
| 日志 | log/slog（迭代 1 结构化，迭代 2 异步） | 标准库，零依赖 |
| 指标 | Prometheus（迭代 6） | 企业标配 |
| 文档 | Swagger（迭代 6） | 接口可调试 |

## 二、分层

```
HTTP 层    handlers/   参数绑定、校验、调 service、组装响应
业务层     service/    业务规则、事务、作者/角色校验、密码哈希、JWT 签发
数据层     repository/ SQL 收口：查询列投影、ErrNotFound 翻译、context 透传
模型层     models/     GORM 模型与关系；User 含密码，UserPublic 只含公开列
通用       pkg/        response、apperr、logqueue、counter、cache
```

**为什么有 repository**：迭代 2 之前 service 直接持有 `*gorm.DB`，`Preload("User")` 默认 `SELECT *` 会把 `password` 哈希读进内存，同类查询散落在文章 5 处、评论 2 处。现在 SQL 只出现在 `repository/`：展示查询统一用 `selectUserPublic` 只选 `id`、`username`；`gorm.ErrRecordNotFound` 翻译成 `repository.ErrNotFound`；所有方法接收 `context.Context`，请求取消/超时能传导到 SQL。service 只依赖接口，不感知 GORM。

**依赖方向**：handler → service → repository → models/GORM；pkg 不依赖上层。service 通过 `NewXxxService(repo)` 构造注入。`main` 只管信号与退出码，`internal/app` 负责组装与进程生命周期。

### 2.1 迭代 0 目录结构（子集）

```
homework4/
├── go.mod / go.sum          # 模块与依赖
├── main.go                  # 信号 + 退出码
├── internal/app/            # 启动编排、依赖装配、HTTP 生命周期、结构检查
├── router/router.go         # gin.Engine、中间件、路由注册
├── docker-compose.yml       # db 服务（迭代 3 加 redis）
├── .env.example             # 环境变量模板
├── .gitignore               # .env、*.log
├── config/
│   ├── config.go            # Viper 加载、默认值、环境变量覆盖
│   ├── config.dev.yaml      # 开发默认配置
│   └── config.prod.yaml     # 生产骨架（密钥留空，走环境变量）
├── models/models.go         # User、Post
├── middleware/              # bodylimit.go、auth.go（已挂到文章受保护路由组）
├── service/                 # auth.go、post.go（业务逻辑）
├── handlers/                # auth.go、post.go（HTTP 层）
├── pkg/response/            # 统一返回
├── pkg/token/               # JWT 签发与解析（登录迭代新增）
└── docs/                    # 设计文档与运行/错误手册
```

职责：根目录只放启动入口和部署文件；每个 Go 包只负责一层；`main` 只做信号与退出码，装配和生命周期在 `internal/app`，路由集中在 `router/`；`pkg/` 不反向依赖上层；`docs/` 只放文档。

后续迭代增加：
- 迭代 1（本次）：`migrations/`（`//go:embed` SQL）、`cmd/migrate/`、`Makefile`、`middleware/{requestid,accesslog,recovery}.go`、`pkg/logger/`、`pkg/requestid/`、`handlers/comment*.go`、`handlers/health.go`、`service/comment.go`、`models.Comment`、`internal/app/`；`/healthz`（含 2 秒 DB ping）与优雅关闭（`http.Server` 四个超时 + SIGTERM 处理）均已在 `internal/app` 实现（tasks 8.1）
- 迭代 2：`pkg/apperr`、`pkg/logqueue`、`pkg/counter`
- 迭代 3：`pkg/cache`（Redis）
- 迭代 3.5：`pkg/storage`（R2/Disabled）、`pkg/kafka`（franz-go 封装 + fake）、`cmd/outbox-relay`、`cmd/transcode-worker`、`handlers/upload.go`、`repository/{file,outbox,transcode}.go`、`service/{file,janitor}.go`、`migrations/000006_files`

## 三、部署架构

### 3.1 三种运行形态

| 形态 | 用途 | 组成 | 数据库地址 |
|---|---|---|---|
| 开发 | 日常写代码 | 宿主机 `go run .` + 容器 db/redis | `localhost:5433` |
| 容器联调 | 演示、验收、CI | compose 起 app + db + redis | `db:5432`（容器网络） |
| 生产（后续） | 上线 | 镜像 + 托管 PG/Redis + 反向代理/K8s | 由平台注入 |

开发形态迭代最快；容器形态保证环境一致；生产形态只多出编排和运维，不改应用代码。

### 3.2 Docker Compose 服务设计

| 服务 | 镜像 | 端口映射 | 数据卷 | 健康检查 | 依赖 |
|---|---|---|---|---|---|
| app | 本地多阶段构建 | 127.0.0.1:8081/8080（本地观测 api） | 无（无状态） | `GET /healthz` | db、redis（观测 api 还依赖 kafka healthy） |
| db | postgres:18-alpine | 开发期 127.0.0.1:5433 → 5432 | pg_data → /var/lib/postgresql（18+ 布局） | `pg_isready -U blog -d blog` | — |
| redis | redis:7-alpine | 开发期 127.0.0.1:6380 → 6379 | redis_data → /data | `redis-cli ping` | — |
| kafka | 单节点 KRaft | 开发期 127.0.0.1:19092 → 29092（避开本机 kafka-lab 的 9092） | kafka_data → /var/lib/kafka/data | broker API 探测 | — |
| kafka-init | 同 kafka 镜像 | 无 | 无 | 一次性建 topic 后退出 | kafka healthy |
| outbox-relay | 本地多阶段构建 | 无 | 无 | 进程存活 | db、kafka healthy |
| transcode-worker | 本地多阶段构建 | 无 | 无（临时目录在容器内） | 进程存活 | db、kafka healthy |
| mailpit | axllent/mailpit | 开发期 127.0.0.1:1025（SMTP）、127.0.0.1:8025（Web UI） | 无 | `GET /livez` | — |
| mail-worker | 本地多阶段构建 | 无 | 无 | 进程存活 | db、kafka、mailpit healthy（只本地 compose） |
| loki | grafana/loki:3.3.2 | 127.0.0.1:3100 | loki_data → /loki；配置/规则只读挂载 | `wget /ready` | — |
| alloy | grafana/alloy:v1.7.5 | 无 | 只读 Docker socket + 配置 | 本地 HTTP 12345 端口探测 | loki healthy |
| prometheus | prom/prometheus:v2.55.1 | 127.0.0.1:9090 | prom_data → /prometheus；配置/规则只读挂载 | `wget /-/ready` | — |
| alertmanager | prom/alertmanager:v0.27.0 | 127.0.0.1:9093 | alertmanager_data → /alertmanager；模板/入口脚本只读挂载 | `wget /-/ready` | 根 compose 本地依赖 mailpit；部署走 egress 连 SMTP |
| grafana | grafana/grafana:11.4.0 | 127.0.0.1:3000 | grafana_data → /var/lib/grafana；provisioning/看板只读挂载 | `curl /api/health` | — |
| kafka-exporter | danielqsj/kafka-exporter:v1.7.0 | 无（9308 仅容器网络） | 无 | `wget :9308/metrics` | 根 compose 额外接 `default`；deploy 额外接 `internal` 访问 `kafka:9092` |

kafka/kafka-init/outbox-relay/transcode-worker/mailpit/mail-worker 均已接入根 compose；镜像、健康检查与资源限额见本节表格。部署 `deploy/compose.base.yml` 包含 `api`、`relay`、`worker`（逻辑服务名 `transcode-worker`）、`mail-worker`（后三者在 `profiles: ["full"]`），SMTP 由 `runtime.env` 的 `SMTP_*` 指向外部服务，不随部署启动 Mailpit。

观测栈六个服务（`loki`、`alloy`、`prometheus`、`alertmanager`、`grafana`、`kafka-exporter`）定义在共享 `deploy/observability/compose.observability.yml`，根 `docker-compose.yml` 与 `deploy/compose.base.yml` 都用 `include` 引入，全部带 `profiles: ["observability"]` 且无宿主端口。日志采集用通用标签 `blog_logs=<service>`（`api`/`relay`/`transcode-worker`/`mail-worker`），Alloy 以标签值生成 `service`；根/部署的 `api` 与三个 worker 各自带标签并加入 `observability` 网络，Prometheus 按逻辑服务抓取 9091，不发布 9091/9308 到宿主。`kafka-exporter` 在共享文件里仅接观测网络，根 compose 覆盖后接入 `default`、deploy 覆盖后接入 `internal`；Kafka 本身不加入观测网络。设计细节见 [observability.md](observability.md)。

关键约定：

- 服务名即主机名：容器内连 `db:5432`、`redis:6379`，不写 `localhost`
- `depends_on: condition: service_healthy` 保证启动顺序
- 应用无状态；数据卷只给有状态组件
- 生产环境不映射 db/redis 的宿主端口

### 3.3 网络与数据流

```
宿主机 / 客户端
   │ :8080
   ▼
┌────────────────── blog-net (bridge) ─────────────┐
│                                                  │
│   app:8080 ──────► db:5432 ──► volume pg_data    │
│       │                                          │
│       └──────────► redis:6379 ──► volume redis   │
│                                                  │
└──────────────────────────────────────────────────┘

开发期额外映射：宿主 5433 → db 5432，宿主 6379 → redis 6379
```

迭代 3.5 增加异步转码链路（容器形态在 11 组接入）：

```text
app ──写 outbox（与 files/video_transcodes 同事务）──► db
outbox-relay ──读未发布行 / 标记 published_at──► db
outbox-relay ──Produce（key=file_id）──► kafka:9092
transcode-worker ──PollFetches / 手动 Commit──► kafka:9092
transcode-worker ──下载原文件 / 上传 HLS──► R2（HTTPS，外部）
app ──读 manifest / 生成签名 GET──► R2（HTTPS，外部）
```

Kafka 只在后台进程之间流转任务，API 进程不连 Kafka；R2 是外部 HTTPS 服务，不加入 `blog-net`。

迭代 4.5 增加邮件通知链路，复用同一套 outbox：

```text
app ──写 notification_deliveries + outbox（与业务同事务）──► db
outbox-relay ──Produce（key=user_id，payload 只有 delivery_id）──► kafka:9092
mail-worker ──Claim / Render / SMTP Send / MarkSent──► db、SMTP
mail-worker ──失败按 1m/5m/15m 写延迟 outbox，耗尽进 DLQ──► db、kafka
SMTP ──收信──► Mailpit（开发）或外部邮件服务（生产）
```

邮件正文与收件人只存在 `notification_deliveries`，Kafka 消息体只有 `{"delivery_id":N}`；worker 领取后回表读取。完整链路见 [mail-flow.md](mail-flow.md)。

迭代 6b/6d 增加观测与告警链路（`--profile observability`，与业务容器同 compose/网络）：

```text
api / outbox-relay / transcode-worker / mail-worker stdout JSON
  ──► Alloy（discovery.docker 按 blog_logs 标签，值匹配 ^[a-z][a-z0-9-]*$）
        └─ service 取标签值 / project / container ──► loki:3100
loki ruler（ApiPanic / ApiLogSilence，API 日志）──► alertmanager:9093
prometheus:9090 ── scrape api:9091 + relay/transcode-worker/mail-worker:9091
                    + kafka-exporter:9308
                ──► 13 条规则（API 3 + worker/Kafka 10；含积压/心跳/DLQ/lag）
                    └──► alertmanager:9093 ──► SMTP（本地 mailpit:1025 / 生产 egress）
grafana:3000 ──► prometheus:9090 + loki:3100（预置数据源、API 与 worker 两张看板）
```

网络：根 `observability` 为普通桥接网络，部署 `observability` 设为 `internal: true`；`alertmanager` 额外加入 `egress` 以访问外部 SMTP，本地 `mailpit` 加入 `observability`（不放入共享配置，避免生产带上无认证 SMTP）。`kafka-exporter` 在共享配置只接观测网络，根 compose 覆盖接入 `default`、deploy 覆盖接入 `internal` 以连接 `kafka:9092`，Kafka 自身不加入观测网络。Alloy 通过只读挂载 Docker socket 发现容器，有宿主机权限风险，只在受信环境启用。所有观测宿主端口只绑 `127.0.0.1`；Prometheus 在观测网络内抓 api/worker 的 9091 与 exporter 的 9308，不把指标端口发布到宿主。API/worker 日志标签与网络、Prometheus 目标映射（根 `outbox-relay`/`transcode-worker`，deploy `relay`/`worker`）、告警抑制（`WorkerDown` 按 `service` 抑制心跳/采样/积压告警，Kafka 告警保持可见）见 [observability.md](observability.md)。

**新 worker 接入可观测基线清单**（迭代 6d 标准）：

1. 指标：复用 `internal/metrics` 指标 server 生命周期与 `internal/workerobs.New`/`StartRuntime`，使用标准指标与白名单枚举（`outcome`/`stage`/`kind`/`scope`）；记录处理结果、耗时、inflight、循环错误、stale 回收与心跳，不把 ID/邮箱/token/消息体放进标签。
2. 积压（如适用）：实现基于数据库 `now()` 的聚合查询，不用 scrape 时查库；固定周期采样、独立超时、失败置 NaN 并递增 `worker_backlog_sample_errors_total`，不读取敏感/大字段；SQL 与 EXPLAIN 落测试。
3. 日志与容器：stdout JSON，使用统一字段（`event`/`outcome`/`stage`/`worker_id` 等）并脱敏；根与 deploy compose 加 `blog_logs=<逻辑服务名>` 标签、`observability` 网络、`LOG_FORMAT=json`、`LOG_LEVEL=info`、`METRICS_BIND=0.0.0.0:9091`，不发布宿主端口；deploy 通过 `runtime.env` 取这些变量。
4. 抓取：在 `prometheus.yml` 与 `prometheus.dev.yml` 增加目标并注入 `service=<逻辑名>`；若新增 Kafka 消费组/topic，同步 `kafka-exporter` 的 group/topic filter 与规则过滤条件。
5. 告警与看板：复用/新增规则必须带 `severity`、`component`/`service`、`runbook_url` 指向 runbook 真实锚点；配置 `WorkerDown` 等价抑制策略（不抑制 Kafka lag）；`worker-pipeline.json` 增加面板，保持 API 看板不回归。
6. 测试与校验：补 `*_test.go`（指标契约、标签安全、采样失败/超时、生命周期、并发），更新七行矩阵；扩展 `scripts/check-observability-config.sh` 与 `scripts/test-observability-config.sh` 负例；更新 runbook/observability 文档并在隔离项目演练后写 `docs/drills/` 记录。

容器内用服务名互相访问；宿主只通过映射端口访问，二者互不影响。

### 3.4 端口规划

| 端口 | 服务 | 暴露范围 |
|---|---|---|
| 8080 | app HTTP | 生产经反向代理（`127.0.0.1:8080`），本地观测 api 用 `127.0.0.1:8081`；不提供 `/metrics` |
| 9091 | 指标 HTTP（独立 server） | 默认只绑 `127.0.0.1:9091`，只提供 `GET /metrics`；由 `METRICS_ENABLED` / `METRICS_BIND` 控制，主端口不暴露；容器内 api、relay、transcode-worker、mail-worker 都监听 `0.0.0.0:9091` 供同观测网络 Prometheus 抓取，不发布到宿主（本地仅 api 回环调试映射 `127.0.0.1:9091`）；worker 验证走 Prometheus 或观测网络内访问 |
| 9308 | kafka-exporter 指标 | 不发布宿主端口，仅 `observability` 网络内被 Prometheus 抓取；broker 网络由根 `default` / deploy `internal` 覆盖接入 |
| 5433 → 5432 | PostgreSQL | 仅开发期且只绑 `127.0.0.1`；生产不映射 |
| 6380 → 6379 | Redis | 仅开发期且只绑 `127.0.0.1`；生产只走内网或不映射 |
| 19092 → 29092 | Kafka | 仅开发期且只绑 `127.0.0.1`；容器内仍走 `kafka:9092`，生产走内网，不映射宿主 |
| 1025 | Mailpit SMTP | 仅开发期且只绑 `127.0.0.1`；worker/Alertmanager 容器内走 `mailpit:1025` |
| 8025 | Mailpit Web UI | 仅开发期且只绑 `127.0.0.1`；生产不启动 Mailpit |
| 3000 | Grafana（`GRAFANA_PORT`） | 观测 profile，本地与部署都只绑 `127.0.0.1`；生产无默认密码，需 `GRAFANA_ADMIN_PASSWORD` |
| 9090 | Prometheus（`PROMETHEUS_PORT`） | 观测 profile，只绑 `127.0.0.1` |
| 3100 | Loki（`LOKI_PORT`） | 观测 profile，只绑 `127.0.0.1` |
| 9093 | Alertmanager（`ALERTMANAGER_PORT`） | 观测 profile，只绑 `127.0.0.1` |

同机多环境可覆盖 `GRAFANA_PORT`/`PROMETHEUS_PORT`/`LOKI_PORT`/`ALERTMANAGER_PORT`；所有发布端口都必须显式 `127.0.0.1:`（由 `make observability-config` 校验）。

### 3.5 持久化与备份

- `pg_data`、`redis_data` 用命名卷：删容器不丢数据，删卷才丢
- PostgreSQL 每日 `pg_dump` + 异地保存，并定期做恢复演练
- Redis 只放缓存和计数，允许丢失，不作为唯一数据源
- 生产环境执行迁移前先备份
- 观测卷：`loki_data`、`prom_data`、`grafana_data`、`alertmanager_data`；`docker compose down`（不带 `-v`）后保留。Loki 保留 7 天（`retention_period: 168h` + compactor 清理），Prometheus 保留 15 天（`--storage.tsdb.retention.time=15d`）；卷占用由宿主磁盘上限兜底，需监控磁盘容量

### 3.6 启动与关闭顺序

**启动**

```
compose up
  → db 启动，healthcheck 通过
  → redis 启动，healthcheck 通过
  → 执行迁移（独立 job，或 app 启动时检查版本）
  → app 启动，/healthz 返回 200（/readyz 拆分留到迭代 6）
  → kafka 启动，kafka-init 建 `video.transcode.jobs` / `video.transcode.dlq` / `notification.email` / `notification.email.dlq` 后退出
  → outbox-relay、transcode-worker 启动（连 db + kafka）
  → mailpit 启动，`/livez` 通过
  → mail-worker 启动（连 db + kafka；`mail_enabled=false` 时直接退出）
  → 接入流量
```

**关闭（SIGTERM）**

```
signal.NotifyContext 收到信号
  → srv.Shutdown：停止接收新请求，等在途请求（上限 35s，`config.HTTPShutdownTimeout`）
  → close(viewStop)，等待落库 goroutine 退出
  → FlushAllViews：把内存剩余浏览量循环写库（上限 2s）
  → close(dropStop)：停止访问日志丢弃数上报
  → 日志队列 CloseTimeout：先 close(ch) 排空，超时 5s 后放弃剩余日志
  → sqlDB.Close：关闭连接池
  → 进程退出（退出码 0）
```

顺序由 `internal/app.Run` 里的 defer LIFO 保证：`d.close` 最先注册、最后执行；浏览量收尾最后注册、最先执行，所以 `FlushAllViews` 执行时连接池还活着。日志排空带 5 秒超时——stdout 卡住时进程最多多等 5 秒，不会被永久挂住。

worker / relay 是独立进程，不随 app 退出：

- `outbox-relay` 收到 SIGTERM 后停止轮询，等待当前批发布与标记完成再关 producer/连接池；未标记的行下一轮照常重发（至少一次）。
- `transcode-worker` 收到 SIGTERM 先停止 poll，给当前任务最多 `transcode_shutdown_timeout`（30s）收尾；超时则取消任务 ctx，`ffmpeg` 以进程组（`Setpgid` + 负 pid）被 SIGKILL。未完成的任务留在 `processing`，由 stale 回收（`locked_at` 超过 `transcode_stale_lock`）重新入队，不丢任务。
- `mail-worker` 收到 SIGTERM 先停止 poll，已领取的邮件在 `mail_shutdown_timeout`（15s）内发完并写回状态；超时后取消发送 ctx。未 Commit 的 Kafka 消息下次重投，重复领取由 `Claim` 条件更新吞掉。状态写回用独立 `persistCtx`，不随停机 ctx 一起取消。

要点：迁移先于 app；未就绪不接流量；关闭必须有超时兜底，不能无限等待。

启动侧分工：`main` 只创建信号 ctx 并决定退出码；`internal/app.Run` 负责配置、日志、连库、结构检查、装配、监听和关闭；`internal/app.serve` 只管 HTTP 生命周期（四个超时 + `Shutdown`），`ErrServerClosed` 视为正常。`/healthz` 含 2 秒 DB ping（503/`50301`）；`/readyz` 拆分与指标留到迭代 6。

装配顺序：config → logger → db → storage（R2 或 Disabled）→ repository → service → handler → router。`deps.close` 按依赖反序关闭独立限流器、缓存和连接池；janitor 在第 8 组接入后位于 service 与 handler 之间，随 `deps` 统一关闭。

### 3.7 配置与密钥

| 变量 | 说明 | 生产来源 |
|---|---|---|
| `DATABASE_URL` | PG 连接串 | Secret |
| `REDIS_ADDR` | `redis:6379` | Secret / ConfigMap |
| `JWT_SECRET` | 签名密钥，≥32 字节；prod 拒绝开发默认值，轮换会使全部 token 失效 | Secret |
| `PORT` | 8080 | ConfigMap |
| `LOG_LEVEL` | `debug` / `info` / `warn` / `error`；dev 默认 info，prod 默认 warn | ConfigMap |
| `LOG_FORMAT` | `text` / `json`；dev 默认 text，prod 默认 json | ConfigMap |
| `REQUEST_TIMEOUT` | 单请求处理时限，默认 `3s`；校验范围 `(0, 10s)` | ConfigMap |
| `VIEW_FLUSH_INTERVAL` | 浏览量批量落库间隔，默认 `5s` | ConfigMap |
| `VIEW_FLUSH_TIMEOUT` | 单次落库与停机清空的超时，默认 `2s` | ConfigMap |
| `VIEW_FLUSH_BATCH_SIZE` | 单批落库文章数，默认 `500` | ConfigMap |
| `LOG_QUEUE_SIZE` | 访问日志队列容量，默认 `1024`；手工构造 `Config` 时 `0` 退化为同步写 | ConfigMap |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | 连接池上限 / 空闲数，默认 `25` / `10` | ConfigMap |
| `DB_CONN_MAX_LIFETIME` / `DB_CONN_MAX_IDLE_TIME` | 连接寿命 / 空闲回收，默认 `30m` / `10m` | ConfigMap |
| `CONFIG_ENV` | dev / test / prod；决定加载哪个 yaml 与 gin 模式 | 环境变量 |
| `CONFIG_DIR` | 配置目录，默认 `config` | 环境变量 / ConfigMap |

运行模式与代理边界：`Env=prod` 时 `router.New` 在 `gin.New()` 之前调用 `gin.SetMode(gin.ReleaseMode)`，启动日志不再打印 `[GIN-debug]` 路由表；dev/test 保持 debug。`router.New` 按 `WithTrustedProxies` 传入的 `cfg.TrustedProxyList()` 调用 `SetTrustedProxies`：默认 `trusted_proxies` 为空，等价于 `SetTrustedProxies(nil)`，不信任任何代理，`ClientIP()` 使用 TCP 对端地址，客户端伪造 `X-Forwarded-For` / `X-Real-IP` 不会影响访问日志与限流桶；配置了可信 CIDR 后仅来自这些地址的转发头被采信（设置失败回退为不信任任何代理）。生产 Compose 默认 `TRUSTED_PROXIES=127.0.0.1/32`，对应宿主机 Caddy 反代到 `127.0.0.1:8080`。

原则：配置与镜像分离（12-factor）；密钥不进仓库、不进镜像；不同环境只改配置不改代码。

### 3.8 镜像与构建

- 多阶段构建：builder 编译静态二进制 → 运行阶段用 alpine/distroless
- 非 root 用户运行，只复制二进制和必要配置
- 镜像 tag 用 git sha，`:latest` 仅作别名
- 容器内只跑一个进程；日志写 stdout，由平台采集

### 3.9 迁移在部署中的位置

```
备份 → migrate up → 部署新版本 app → 健康检查通过 → 切流量
```

- 迁移独立成 job/init container，不塞进 app 启动（多副本会重复执行）
- 迁移必须向后兼容：旧版 app 在新 schema 上仍可运行
- 回滚：应用回滚旧镜像；schema 用"向前修复"，不依赖 down

### 3.10 生产环境差异

| 项 | 开发 / 演示 | 生产 |
|---|---|---|
| 端口 | 全部映射到宿主 | 只暴露 8080（经 Nginx + TLS） |
| 数据库 | 容器 | 托管 PostgreSQL，多可用区 |
| Redis | 容器 | 托管 Redis / 集群 |
| 编排 | compose | K8s 或云平台 |
| 探针 | `/healthz`、`/readyz` | liveness / readiness 分开配置 |
| 日志 | stdout，slog 结构化（dev text / prod JSON） | 采集到 Loki / ELK；高吞吐时经 Kafka 缓冲，见 [roadmap.md](roadmap.md)「日志与可观测链路」 |
| 指标 | `/metrics` | Prometheus 抓取 + 告警 |
| 资源 | 不限制 | CPU/内存 requests + limits |
| 密钥 | .env | Secret 管理（Vault / KMS） |

### 3.11 部署检查清单

- [ ] 镜像版本固定（git sha），可回滚
- [ ] 迁移先于应用执行，且向后兼容
- [ ] `/healthz`、`/readyz` 正常
- [ ] db/redis 端口未对公网暴露
- [ ] 密钥来自 Secret，未硬编码
- [ ] 数据卷有备份与恢复演练
- [ ] 优雅关闭超时已设置
- [ ] 日志、指标、告警可用
- [ ] 资源 limits 已设置

## 四、请求处理链路

```
全局（所有请求）：RequestID → AccessLog → Recovery → BodyLimit → CORS
  ├─ public    ：Timeout(3s) → RateLimit(ClientIP) → Handler
  ├─ protected ：Timeout(3s) → Auth → Handler
  ├─ upload    ：Auth → Timeout(30s) → RateLimit(user:<id>) → Handler
  └─ /healthz  ：直接挂根路由，只经过全局中间件（无 Timeout、无限流）
       ↓
  Handler → Service → Repository → GORM → PostgreSQL
```

| 中间件 | 迭代 | 作用 |
|---|---|---|
| RequestID | 1 | 生成或沿用 `X-Request-ID`，写入上下文、响应头、响应体与日志；必须最先执行 |
| AccessLog | 1（2 起异步） | 记录方法、路径、状态、耗时、client_ip、size 与 `request_id`；2xx/3xx info、4xx warn、5xx error。位于 Recovery 外层，才能记录 panic 后的 500；迭代 2 起 2xx/3xx/4xx 投递到异步队列，5xx 仍同步写 |
| Recovery | 1 | 自定义 Recovery：记录 panic 与堆栈，未写响应时转 500 统一 JSON，已写响应不重复写，并 `Abort` |
| BodyLimit | 0 | 全局请求体上限 1MB，超限按 400 处理；上传控制请求是 JSON 或空体，不豁免 |
| Timeout | 2（3.5 调整） | 不再全局挂载：`public`/`protected` 各 3s（`REQUEST_TIMEOUT`），`upload` 组 30s（`UPLOAD_REQUEST_TIMEOUT`）。超时且未写出时返回 504/`50400`。`context.WithTimeout` 不能把父组 3s 延长，所以上传组必须自己挂、不能继承公开组 |
| Auth | 0 | 解析 Bearer JWT，校验 `ver`，注入 user_id/username；失效 401，数据库故障 503。挂在 `protected`（文章/评论写接口）与 `upload` 组；上传组先鉴权、再进超时中间件 |
| CORS | 6 | 按配置的完整 origin 精确匹配：命中才回 `Access-Control-Allow-Origin` / `Expose-Headers`，不启用凭据；预检 `OPTIONS` 在鉴权与限流之前直接 204，空列表不发任何 CORS 头 |
| RateLimit | 3（3.5 扩展） | 公开组按 `ClientIP()` 令牌桶，只覆盖公开读与登录/注册；上传组用独立 `RateLimiter` 实例、按 `user:<id>` 限流（`UPLOAD_RATE_*`）。超限 429/`42900` + `Retry-After`；`OPTIONS` 与 healthz 不消耗令牌，受保护写与上传组互不占用对方的桶 |

HTTP 服务器硬超时（`internal/app/server.go`）：`ReadHeaderTimeout=5s`、`ReadTimeout=10s`、`WriteTimeout=45s`、`IdleTimeout=60s`，优雅关闭等待 35s；后两者从 `config.HTTPWriteTimeout` / `HTTPShutdownTimeout` 读取。配置校验保证 `upload_request_timeout + 5s` 不超过这两个上限（当前实际上限 30s），避免 handler 已超时但响应写不出去或被 Shutdown 截断。

### 4.1 公开详情缓存与拦截（迭代 3–4）

只覆盖 `GET /api/v1/posts/:id`。列表、搜索、热门、`GET /api/v1/posts/mine/:id` 都不经过缓存，直接查库。

```
布隆过滤器（可能不存在 → 直接 404）
  → 详情快照 blog:v1:post:detail:<id>（命中 → 实时补 view_count 与作者资料 → 返回）
  → 负缓存   blog:v1:post:miss:<id>  （命中 → 直接 404）
  → singleflight（同 id 并发合并为一次）
  → 查库 → 回填详情快照 → 返回
```

| 项 | 规则 |
|---|---|
| 详情快照 TTL | `cache_ttl_seconds`（默认 60s）+ 0–15s 随机抖动（`detailTTL()`），避免一批 key 同时过期 |
| 负缓存 TTL | 10s，只缓存「已确认不存在」，挡住同一 ID 的重复穿透 |
| 缓存命中 | 快照只存标题/正文等不常变字段；`view_count` 与作者 `username`/`nickname`/`avatar_url` 每次用一条 `posts JOIN users` 实时读取（`FindPublishedMeta`），命中仍只有 1 次 DB 查询 |
| 资料一致性 | 用户改昵称/头像**不失效**文章详情缓存；下次命中就从 `users` 读新值，因此无需维护「用户 → 文章」的反向索引 |
| 缓存故障 | `Get/Set/Del` 报错只记 warn，按 miss 继续查库；响应不因 Redis 故障变 5xx |
| 未配置 Redis | `REDIS_ADDR` 为空或启动 Ping 失败时注入 `cache.Noop{}`，行为等于每次查库 |

**失效规则**（写成功后才删，删失败只 warn）：

| 操作 | 删除的 key | 原因 |
|---|---|---|
| `Update` 成功 | `detail` + `miss` | 标题/内容变化 |
| `Delete` 成功 | `detail` + `miss` | 已删文章不能再命中快照 |
| `Publish` 成功（含幂等分支） | `detail` + `miss` | 草稿期可能留下负缓存 |
| `Create` | 不删 | 新 ID 没有旧快照 |

**并发与存在性**：`singleflight` 只包住「查库 + 回填」，缓存命中不合并；等待者拿到共享指针后先拷贝再改 `view_count`。布隆过滤器在启动时全量载入已发布 ID，发布/发布态创建后补 `Add`，删除不删位；多实例部署若无法跨实例同步事件，应关闭过滤器。

### 4.2 上传与转码链路（迭代 3.5）

文件字节不经过 Go 进程：浏览器拿预签名 PUT 直传 R2 私有桶 `incoming/`；`complete` 时 API 只做 HEAD、读前 256 KiB、CopyObject，并在**一个事务**里写 `files`、`video_transcodes`、`outbox`。完整逐步讲解见 [upload-flow.md](upload-flow.md)，这里只记架构边界。

```mermaid
flowchart LR
    B[浏览器] -->|presign| A[Go API]
    A -->|pending 行 + 签名 PUT| DB[(PostgreSQL)]
    B -->|PUT 字节| R2[(R2 私有桶)]
    B -->|complete| A
    A -->|HEAD/Range/Copy| R2
    A -->|一个事务: files ready<br/>+ transcode queued + outbox| DB
    RELAY[outbox-relay] -->|读 outbox / 标记已发| DB
    RELAY -->|Produce key=file_id| K[(Kafka)]
    W[transcode-worker] -->|PollFetches / Commit| K
    W -->|下载原文件 / 上传 HLS| R2
    W -->|ClaimJob / MarkReady / FailJob| DB
    B -->|GET manifest| A
    A -->|读 index.m3u8 + 逐行签名| R2
    B -->|segment 签名 GET| R2
```

**三张表的职责**

| 表 | 职责 | 关键约束 |
|---|---|---|
| `files` | 文件生命周期：`pending → ready / rejected → deleted` | `status='ready'` 只代表上传完成，不代表 HLS 可播 |
| `video_transcodes` | 转码任务：`queued → processing → ready / failed` | `file_id` 唯一；`attempts`、`next_run_at`、`worker_id`、`locked_at` 支撑幂等与重试 |
| `outbox` | 待发消息：`published_at IS NULL → 已发布` | 与业务同事务写入；relay 至少一次发布，重复由 worker 条件更新消化 |

**worker 一次任务的固定顺序**（`cmd/transcode-worker`）：

1. 解析消息 `{job_id,file_id,attempt}`；`ClaimJob` 用一条 `UPDATE ... WHERE status='queued' AND attempts<max_attempts AND next_run_at<=now() RETURNING ...` 抢占，0 行直接提交 offset（重复消息、退避未到或次数耗尽）。
2. `validateFile`：必须是本人的 `attachment`、`status=ready`、`mp4/webm`。
3. 建临时目录并检查剩余磁盘 > 3× 文件大小；下载原文件。
4. `ffprobe` 读时长/编码/宽高；无视频流、时长超限直接判定永久失败。
5. H.264 + AAC（或无音轨）走 `-c copy` remux；其他编码统一转 H.264/AAC，高度不超过 `transcode_max_height`（默认 720）。
6. 只接受 `index.m3u8` 与 `seg_NNNNN.ts`：先上传全部切片，最后上传 manifest，避免播放器拿到指向不存在切片的清单。
7. `MarkReady` 条件更新（`status='processing' AND worker_id=?`）写结果；失败则 `FailJob` 在同一事务里改状态并写重试/死信 outbox。

**HLS 目录**（R2 私有桶，不公开）：

```text
hls/{userID}/{fileID}/
├── index.m3u8        # worker 生成；播放接口读取并改写
├── seg_00000.ts
├── seg_00001.ts
└── ...
```

`GET /api/v1/files/:id/hls/index.m3u8` 只允许本人、只允许 `ready`：读取私有 manifest，把每行 `seg_NNNNN.ts` 换成 `transcode_segment_url_ttl`（默认 6h）的签名 GET；`#EXT-*` 原样保留；绝对 URL、`../`、非白名单文件名、带 `URI=` 的标签一律 500，不返回半成品。响应 `Cache-Control: no-store`。原文件 `GET /files/:id/stream` 保留为 HLS 未就绪/失败时的兜底。

**资源边界**

| 边界 | 取值 | 目的 |
|---|---|---|
| worker 并发 | `transcode_workers`（1–8，默认 2），每个 consumer 同时只跑一个任务 | CPU/内存有上限 |
| ffmpeg 线程 | `transcode_ffmpeg_threads`（默认 2） | 多任务不互相抢满 CPU |
| 单任务时长 | `transcode_job_timeout`（30m）+ `transcode_max_duration`（2h） | 防卡死与超长视频 |
| 临时磁盘 | 下载前检查剩余 > 3× 文件大小；`MkdirTemp` + `defer RemoveAll` | 不写满盘、不残留 |
| 容器限额 | compose 中 worker `cpus: 2`、`mem_limit: 1g`（11 组接入） | OOM 前先由并发与时长限制拦住 |
| 停机 | 停 poll → 最多等 30s → 杀 ffmpeg 进程组 | 不丢任务，交给 stale 回收 |

**失败分类**：`invalid_file`、`no_video_stream`、`duration_exceeded`、`empty_output` 为永久失败，直接 `failed` + DLQ；`download_failed`、`ffprobe_failed`、`ffmpeg_failed`、`timeout`、`disk_full`、`upload_failed` 可重试，按 `transcode_retry_backoff`（1m/5m/15m）重新入队；`attempts` 耗尽后进 `video.transcode.dlq`。

### 4.3 邮件通知链路（迭代 4.5a）

API 请求里**不直接连 SMTP**：业务事务先登记投递行和 outbox，relay 发 Kafka，mail-worker 才发信。发信慢或 SMTP 挂掉只影响邮件晚到，不影响注册/登录/改密/审核接口的成功与响应时间。完整逐步讲解见 [mail-flow.md](mail-flow.md)。

```mermaid
flowchart LR
    U[注册 / 登录 / 改密 / 审核] --> A[Go API]
    A -->|一个事务: 业务变更<br/>+ delivery + outbox| DB[(PostgreSQL)]
    RELAY[outbox-relay] -->|读 outbox / 标记已发| DB
    RELAY -->|Produce key=user_id<br/>payload={delivery_id}| K[(Kafka)]
    W[mail-worker] -->|PollFetches / Commit| K
    W -->|Claim / MarkSent / Fail| DB
    W -->|Render + SMTP| S[Mailpit / 外部 SMTP]
```

**四类事件**

| `event_type` | 触发点 | `event_id` 去重键 |
|---|---|---|
| `register_verify` | 注册成功（迭代 4.5b 起替代欢迎信） | `register_verify:<user_id>` |
| `register_verify`（重发） | 重发验证邮件 | `register_verify:<user_id>:<uuid>`（每次重发都是新事件） |
| `login_alert` | 登录成功 | `login_alert:<user_id>:<uuid>`（每次登录都是独立事件） |
| `password_changed` | 改密成功 | `password_changed:<user_id>:<token_version>` |
| `comment_moderation` | 审核通过/拒绝 | `comment_moderation:<comment_id>:<status>` |

`event_id` 唯一索引 + `INSERT ... ON CONFLICT DO NOTHING RETURNING id`：重复事件不写 outbox，worker 不会重复发同一封信。

**worker 一次投递的固定顺序**（`cmd/mail-worker`）：

1. 解析消息 `{delivery_id}`；0 或坏 JSON 记日志后直接 Commit（毒消息不阻塞分区）。
2. `Claim` 条件更新：`status='pending' AND attempts<max_attempts AND next_run_at<=now() AND locked_at IS NULL`，`attempts+1` 并写 `worker_id/locked_at` 后 `RETURNING`；0 行说明重复、退避未到或已被接管，直接 Commit。
3. 回表读 `recipient_email` 与 `template_data`，按 `event_type` 渲染主题/纯文本/HTML。验证信在**发送这一步**才由 worker 调 `CreateToken` 生成明文 token（作废旧 token、写入新哈希），明文只拼进链接；其余模板不含密码、token、评论正文，库、outbox、日志都不出现明文。
4. `context.WithTimeout(shutdownCtx, mail_send_timeout)` 内调 SMTP；成功用独立 `persistCtx` 执行 `MarkSent`。
5. 失败按 `IsRetryable` 与剩余次数分流：可重试且有次数 → `pending` + `next_run_at=now+backoff` + 同时间延迟 outbox；否则 → `failed` + `last_error` + 一条 `notification.email.dlq`。

**状态机**

| 状态 | 含义 | 出口 |
|---|---|---|
| `pending` | 待领取；`next_run_at` 控制退避 | Claim → `processing` |
| `processing` | 已被某 worker 持有；`locked_at` 超时由 janitor 回收 | `sent` / `failed` / 回 `pending` |
| `sent` | 已交给 SMTP；`sent_at` 落库 | 保留期内清理 |
| `failed` | 次数耗尽或不可重试；DLQ 留档 | 人工重放 |

**停机与故障边界**

- 停机用双 context：`pollCtx` 停止拉取，`shutdownCtx` 给在途邮件宽限期；宽限期到后取消发送，但状态写回仍用 Background 派生的 `persistCtx`，避免「邮件已发出、库里还停在 processing」。
- 停机时发送被取消不算一次投递失败：不调 `Fail`，行留在 `processing`，由 janitor 按 stale 回收。
- janitor 每分钟 `RecoverStale`（未耗尽回 `pending` 并补 outbox，耗尽标 `failed` + DLQ），每小时按 `mail_retention`（默认 720h）批删 `sent`/`failed`。
- 多副本安全：Claim 条件更新 + `FOR UPDATE SKIP LOCKED` 的 stale 回收；同一 `delivery_id` 的重复消息最多被领取一次。

## 五、目录结构（最终态）

```
homework4/
├── main.go                      # 信号、退出码
├── internal/app/                # Run 编排、装配、serve、checkSchema
├── router/router.go             # gin.Engine、中间件、路由注册
├── config/{config.go,config.dev.yaml,config.prod.yaml}
├── models/models.go             # User / Post / Comment / Tag
├── middleware/
│   ├── requestid.go  accesslog.go  recovery.go
│   ├── cors.go  ratelimit.go  auth.go  timeout.go
│   └── metrics.go
├── cmd/
│   ├── migrate/                 # 版本化迁移入口
│   ├── outbox-relay/            # outbox → Kafka + stale 回收
│   ├── transcode-worker/        # Kafka consumer + ffprobe/ffmpeg + HLS 上传
│   └── mail-worker/             # Kafka consumer + 模板渲染 + SMTP 发送 + janitor
├── handlers/{auth,post,comment,tag,upload,user}.go
├── repository/{errors,user,post,comment,file,outbox,transcode,notification}.go
├── service/{auth,post,comment,tag,file,user,janitor}.go
├── pkg/
│   ├── apperr/errors.go  response/response.go
│   ├── logger/logger.go  requestid/requestid.go
│   ├── logqueue/logqueue.go  counter/counter.go  cache/redis.go
│   ├── kafka/                  # franz-go producer/consumer 封装 + kafkatest
│   ├── mailer/                 # Mailer 接口、SMTP 实现、四类模板、mailertest
│   ├── storage/                # Store 接口、R2、Disabled
│   └── lru/lru.go
├── migrations/000001..000008_*.sql
├── docs/{requirements,architecture,database,api,testing,roadmap,upload-flow,mail-flow}.md
├── docker-compose.yml  Dockerfile  Makefile
├── .golangci.yml  .github/workflows/ci.yml  .env.example
└── README.md
```

## 六、错误处理

响应结构与 code 总表见 **[errors.md](errors.md)**，此处不重复维护。

- 请求绑定失败：handler 直接 `response.BadRequest`
- service 哨兵错误：`ErrInvalidInput`、`ErrUsernameTaken`、`ErrEmailTaken`、`ErrInvalidCredentials`、`ErrPostNotFound`、`ErrCommentNotFound`、`ErrForbidden` 集中在 `service/errors.go`，handler 用 `errors.Is` 映射
- 401 分两种文案：登录凭据错误「用户名或密码错误」；token 失效「登录已失效，请重新登录」
- 鉴权时数据库故障返回 503 / `50301`，不能当成 401
- 未知错误只记日志，响应固定「服务器内部错误」，不泄露 SQL 或内部细节

迭代 2 起可改为 service 返回 `*apperr.Error`，handler 统一转换；迭代 0 的哨兵错误已足够。

## 七、认证与 token 契约

- 算法 HS256，`iss=blog`，有效期 24 小时；claims：`user_id`、`username`、`ver`、`iat`、`exp`
- 签发与解析集中在 `pkg/token`；解析强制 HMAC 算法、issuer、`exp`、`iat`，并拒绝 `user_id=0`
- 单端登录：登录成功使 `users.token_version + 1`，token 带 `ver`；中间件只查该列与 `ver` 比对，旧 token 立即失效
- 数据库只存版本号，不存 token；无登出接口，退出登录靠再次登录或等待过期
- 中间件已挂到文章与评论的写路由：`POST/PUT/DELETE /api/v1/posts`、`POST /api/v1/posts/:id/comments`、`DELETE /api/v1/comments/:id`；公开读接口不经过鉴权
- 压测（2026-11-29）：中间件附加开销约 0.23ms（一次主键查询），串行 P99 0.43ms，低于 1ms 目标；暂不加缓存
- `role` 不加入 claims；迭代 4 起鉴权时从数据库读取当前角色，旧 token 无需变更

**邮箱验证 token（迭代 4.5b）**

- 与登录 JWT 完全独立：32 字节 crypto/rand，base64url 编码；数据库只存 SHA-256 哈希
- 24 小时过期、单次使用；有效期判断用数据库 `now()`，不依赖应用服务器时钟
- 明文只在 mail-worker 发送时生成，只进入邮件正文的 `verify_url`；DB、outbox、Kafka 消息、日志都只有哈希或 delivery_id
- 每用户最多一个未使用 token（部分唯一索引）；`CreateToken` 在同一事务里作废旧 token 再插新行，重发成功后旧链接立即失效
- 消费是一条 CTE：`UPDATE ... WHERE token_hash=? AND used_at IS NULL AND expires_at>now() RETURNING user_id`，再据此更新 `users.email_verified_at`；并发点同一链接只有一条能拿到行
- 登录门禁：密码正确但 `email_verified_at IS NULL` → 403/`40301`，不签发 JWT、不递增 `token_version`

## 八、并发设计

| 场景 | 实现 | 覆盖知识点 |
|---|---|---|
| 异步日志 | 有界 channel + 1 个 worker + select 非阻塞投递 + atomic 丢弃计数 + done 关闭信号 | goroutine、channel、关闭排空 |
| 浏览量 | atomic 计数 + Ticker 批量落库 + 退出 flush | atomic、mutex、ticker |
| 请求超时 | context.WithTimeout + db.WithContext | context |
| 优雅关闭 | signal.NotifyContext + Server.Shutdown + WaitGroup | context、WaitGroup |
| 限流（迭代 3） | x/time/rate 令牌桶 | 并发限速 |
| LRU（可选） | map + container/list + RWMutex | 算法 #18 |
| 缓存击穿（迭代 3） | singleflight 按 post_id 合并 + TTL 抖动 + 写后双删 | 去重、缓存一致性 |
| 随机 ID 穿透（迭代 3） | 进程内布隆过滤器，启动全量载入、发布补位 | 位数组、误判与降级 |
| 上传 janitor（迭代 3.5） | 每分钟固定 batch（100）领取过期 pending，逐条删对象并标 rejected | 批量处理、幂等清理 |
| outbox relay（迭代 3.5） | `FOR UPDATE SKIP LOCKED` 批量领取 + ProduceSync + 标记 published_at；多副本安全 | 行锁、至少一次发布 |
| 转码 worker（迭代 3.5） | consumer group 分区分摊；条件 UPDATE 抢占；手动提交 offset；SIGTERM 宽限 + 进程组 kill | 幂等消费、背压、优雅退出 |
| stale 回收（迭代 3.5） | `processing` 且 `locked_at` 超阈值时改回 queued 并补 outbox，attempts 耗尽则 failed | 崩溃恢复、超时判定 |
| 邮件 worker（迭代 4.5） | consumer group 分区分摊；条件 UPDATE 抢占 + attempts+1；手动 Commit；双 context 停机；状态写回用独立 persistCtx | 幂等消费、停机宽限 |
| 邮件 janitor（迭代 4.5） | 每分钟 stale 回收（`FOR UPDATE SKIP LOCKED`），每小时按保留期批删终态行 | 崩溃恢复、批量清理 |
| 验证链接消费（迭代 4.5b） | 单条条件 UPDATE CTE：`used_at IS NULL AND expires_at>now()`，`RETURNING user_id`；并发点同一链接只有一条成功 | 条件更新、并发仲裁 |
| 重发冷却（迭代 4.5b） | 数据库 `created_at` 60 秒兜底 + Redis `SetNX` 专门拦截并发双发；Redis 故障放行不挡正常重发 | 双层限流、降级 |
| 详情页聚合（迭代 7） | errgroup.WithContext + 超时 + 可选依赖降级 | context 取消、并发收集 |
| 审核/通知队列（迭代 7） | 有界 channel + worker pool + WaitGroup + 重试 + 幂等 + drain | 背压、重试、优雅退出 |
| 计数分片（迭代 7） | 分片 atomic.Uint64 + Ticker 批量落库 + 关闭 flush | 分片、批量写 |
| 压测与泄漏检测（迭代 7） | testing.B、pprof、goleak、连接池参数 | 性能观测 |

原则：并发代码必须有 `-race` 测试；关闭路径必须能排出所有 worker。

迭代 7 的场景细节、依赖顺序与验收标准见 `docs/roadmap.md` 的「迭代 7 — 并发与高负载」，此处只保留实现要点，避免两处维护两份清单。

## 九、已知安全风险

| 风险 | 影响 | 处理 |
|---|---|---|
| 无登出 / token 吊销 | token 被偷后在下次登录或过期前一直可用 | 已知限制；迭代 3 已评估黑名单但未落地，当前只能靠重新登录或改密失效 |
| 无限流 / 验证码 | 可暴力破解密码，bcrypt 持续消耗 CPU | 迭代 3 已对公开组限流；验证码仍未做 |
| 明文 HTTP | 密码与 token 可被窃听 | 生产必须由反向代理终止 TLS |
| 注册 409 可枚举账号 | 与登录的枚举防护不对称 | 已知残余风险；迭代 3 已用公开组限流缓解，仍可枚举 |
| token 无设备绑定 | 同一 token 可在多设备使用 | 单端登录只能限制“最新一次”，不区分设备 |
| 并发登录先返回者可能立即失效 | 客户端刚拿到 token 就 401 | 单端策略固有行为，文档写明 |
| 密码策略仅长度 | 弱密码、泄露库密码可通过 | 后续评估；迭代 4 只做改密长度校验 |
| 每请求查一次 `token_version` | 增加数据库读压力 | 主键单列查询，开销低；Redis 缓存未排期 |
| 密钥轮换使全部 token 失效 | 所有用户需重新登录 | 当前无 kid/多密钥，作业阶段接受 |
| HLS segment 签名 URL 是 bearer token | 泄露后 TTL 内可被任意人拉流 | TTL 默认 6h；manifest 响应 `no-store`；不写日志；私有桶只允许签名 GET |
| manifest 行注入 / 路径穿越 | 可让播放器请求任意 URL | 只改写精确匹配 `seg_NNNNN.ts` 的行；绝对 URL、`../`、`URI=` 标签直接 500 |
| ffmpeg 命令注入 | 恶意参数执行命令 | 参数数组调用、不经 shell；输入路径由服务端临时目录生成，文件名不来自用户 |
| Kafka 消息泄露文件内容 | 日志/消息中出现隐私数据 | 消息只含 `job_id/file_id/attempt`；日志不记消息体、签名 URL、R2 密钥 |
| 邮件消息泄露收件人与正文 | Kafka 或日志里出现邮箱、验证码、评论内容 | 消息只含 `delivery_id`；正文只存库；日志邮箱脱敏（`a***@example.com`）；模板不含密码/token |
| 邮件收件人头注入 | 换行注入额外收件人或头字段 | 收件人来自库中已校验邮箱；发送前 `mail.ParseAddress`，非法地址按永久失败处理 |
| SMTP 密码泄漏 | 配置或日志中出现邮件账号密码 | 只从配置/环境变量读取，不打印；`.env.example` 只留空变量名 |
| 验证 token 泄漏 | 拿到链接即可验证邮箱 | 32 字节随机、24h 过期、单次使用；只存哈希；明文只进邮件；重发即作废旧 token |
| 访问日志泄漏验证 token | 邮件链接的 query 进日志 | 访问日志只记 path，不记 query；handler 不打印 token |
| 重发接口被滥用/枚举 | 替他人刷信、探测邮箱是否注册 | 必须同时提供密码；账号不存在与密码错误统一 401；已验证也返回 200；IP 限流 + 60 秒冷却 |

## 十、迭代 4 用户体系（已落地，2026-12-10 归档）

- 注册、登录、资料接口共用同一份八字段用户视图：`id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at`；不返回 `password`、`token_version`、`avatar_file_id`、`deleted_at`
- `GET /api/v1/users/me` 读资料，`PUT /api/v1/users/me` 更新昵称和/或绑定头像，`DELETE /api/v1/users/me/avatar` 解绑头像，`PUT /api/v1/users/me/password` 改密；四者都挂在 `RequireAuth` 之后
- 昵称规则：trim 后 1–50 个 rune，拒绝 NUL/换行等控制字符；只写 `nickname` 一列，不整行 `Save`
- 头像绑定只能选本人、`purpose=avatar`、`status=ready` 的文件（来自 presign → 直传 → complete 流程）；昵称与头像在同一个事务里完成：锁 `users` 行、新文件写 `files.attached_at`、旧文件清 `attached_at`、更新 `users.avatar_file_id`/`avatar_url`，失败整体回滚
- `avatar_url` 由 `R2_PUBLIC_BASE_URL + "/" + files.final_key` 纯字符串拼接，不调用 R2 签名；八字段视图不暴露 `avatar_file_id`
- 换头像/解绑后，旧文件的记录与公开桶对象在事务提交后 best-effort 清理；失败只记 warn（`cleanup old avatar failed`，带 `file_id`），不影响响应；重复绑定同一文件跳过清理
- `files.attached_at` 非空的头像受删除保护（`DELETE /files/:id` 返回 409），解绑或换头像后自动清空
- 改密成功执行 `token_version + 1`，当前 token 在内的所有旧 token 立即失效；响应 `data=null` 且带 `Cache-Control: no-store`
- `role` 不加入 JWT；`RequireAuth` 每次按 `user_id` 查询 `token_version` 与 `role`，版本不符 401，数据库故障 503；`RequireAdmin` 基于上下文中从数据库读到的角色判断

## 十一、迭代 4.5 通知与邮箱验证（4.5a 已落地；4.5b 已实现，2026-12-13）

- 新表 `notification_deliveries`（迁移 000008）：业务事务内按 `event_id` 去重登记，与 `outbox` 同事务写入；API 不连 Kafka、不连 SMTP
- 四类事件：`register_verify`、`login_alert`、`password_changed`、`comment_moderation`；模板在 `pkg/mailer`，除验证信外不含密码、token、评论正文
- `notification.email`（3 分区，key=`user_id`）消息体只有 `{"delivery_id":N}`；`notification.email.dlq`（1 分区）留档耗尽/永久失败
- `mail-worker`：Claim 条件更新 → 渲染 → SMTP 发送 → MarkSent；可重试失败按 1m/5m/15m 延迟重投，耗尽或不可重试写 `failed` + DLQ
- 配置以 `mail_*` / `smtp_*` 为前缀；`mail_enabled=false` 时 worker 启动即退出，dev 默认指向 Mailpit
- 4.5b（邮箱验证）：注册事件已切换为 `register_verify`；新增 `POST /auth/resend-verification` 与 `GET /auth/verify-email`；登录新增未验证门禁（403/`40301`）；迁移 000009 加 `users.email_verified_at` 与 `email_verification_tokens`
- 存量用户迁移时回填 `email_verified_at = now()`，避免上线即全员锁死；新注册用户为空，必须点验证链接
- 重发接口只登记投递（`register_verify:<uid>:<uuid>`），token 在 worker 发送时生成；60 秒冷却 + Redis SetNX 双层防并发

## 十二、迭代 5 标签系统（change `add-tags`）

- 数据模型：`tags(id, name UNIQUE)` + `post_tags(post_id, tag_id)`；复合主键 `(post_id, tag_id)` 防重复，两个外键均 `ON DELETE CASCADE`，`idx_post_tags_tag_id` 支撑按标签反查；迁移 `000010_tags`，down 有损
- 依赖关系：`PostRepository` 的 `CreateWithTags`/`UpdateFieldsWithTags*` 在事务内直接调用同包包级函数 `upsertTags(tx, names)`，不持有 `TagRepository`，避免跨 repository 组合；`TagRepository` 只负责标签统计读取；HTTP 层新增 `TagHandler` 挂 public 组，复用既有 IP 限流
- 写入：标签名先归一化（trim、Unicode 小写、连续空白折叠、1–30 rune、拒绝控制字符、去重），再批量 `INSERT ... ON CONFLICT (name) DO UPDATE ... RETURNING` upsert；文章、标签与关联在同一 repository 事务内完成
- 更新语义：`tags` 三态（缺失/`null` 不改、`[]` 清空、非空整体替换）；替换先删 `post_tags` 再按 `tag_id` 升序插入，降低并发死锁概率，最终为 last-write-wins
- 读取：`FindByID`/`FindPublishedByID`/列表/作者列表/热门统一 `Preload("Tags")`，一页只多一条 `IN` 查询；DTO 按标签名升序输出，空集合为 `[]`
- 筛选：`PostListOptions.Tag` 在 `applyFilters` 中 `JOIN post_tags JOIN tags` 精确匹配，count 与列表共用条件；`GET /api/v1/tags` 用 `LEFT JOIN posts` 只统计已发布且未删除文章，按 `post_count DESC, name ASC` 排序
- 缓存：`postSnapshot` 增加 `Tags []string`，详情缓存命中直接返回；更新/删除/发布沿用 `invalidatePostCache`，标签变更无需额外失效逻辑

## 十三、迭代 6 生产化与观测告警（6a/6b-1/6b-2/6d 已实现；6b-2 已归档，6d change `add-worker-observability` 已实现待归档）

- 6a 接口生产化：Swagger、CORS、可信代理、`/readyz`、API 镜像与 CI 构建/扫描（不展开，见测试与部署文档）。
- 6b-1 应用指标：独立 `METRICS_BIND` 指标 server（`GET /metrics`），`http_requests_total`/`http_request_duration_seconds`/`http_inflight_requests`/`access_log_dropped_total`/`db_pool_*`；每 5 分钟 `msg="heartbeat"` INFO 日志。
- 6b-2 观测与告警（只改 Compose/观测配置/脚本/文档，不改 Go 代码与迁移）：
  - 共享 `deploy/observability/compose.observability.yml` 在 6b-2 时定义五服务（`loki`/`alloy`/`prometheus`/`alertmanager`/`grafana`，profile `observability`；6d 新增第六个 `kafka-exporter`），根与 deploy 都通过长语法 `include` 复用；配置目录由 include 的 `env_file`（`dev.env`/`deploy.env`）提供 `OBSERVABILITY_CONFIG_DIR=.`，相对挂载按共享文件所在目录解析。
  - 日志：Alloy `discovery.docker` 在 6b-2 时按标签 `blog_logs=api` 采集 stdout，附加 `service="api"`/`project`/`container` 写入 Loki；不采集其它项目容器（6d 通用化为 `blog_logs=<service>`，覆盖 api 与三个 worker）。Loki 本地 ruler 规则 `ApiPanic`（`panic recovered`）与 `ApiLogSilence`（10 分钟无 heartbeat）。
  - 指标告警：Prometheus 抓取 `blog-api`（`api:9091`，15s）；规则 `ApiHigh5xxRatio`（>5% 且速率 >0.1/s，5m）、`ApiDown`（`up==0`，1m）、`AccessLogDropped`（`increase>0`，1m）；本地挂 `alerts.dev.yml` 缩短 `for` 到 10s，部署用 `alerts.yml`。
  - 告警投递：所有规则带 `severity`、`service="api"` 与 `runbook_url`（指向 [runbook.md](runbook.md)「告警处置」）；Alertmanager 邮件 receiver，`send_resolved: true`，按 `alertname` 分组，`ApiDown` 抑制同服务 `ApiHigh5xxRatio`/`ApiPanic`。`alertmanager.yml` 只含 `${ALERT_*}` 变量，入口脚本启动时在容器内渲染 0600 临时配置（官方镜像不支持配置内环境变量展开）；密码只来自 `runtime.env`/本地默认，不落仓库。
  - Grafana：预置 Prometheus/Loki 数据源与 API 总览看板（QPS、5xx 比例、p95、inflight、DB 连接池、日志量、最近 5xx 日志）。
  - 端口与安全：所有发布端口显式 `127.0.0.1` 且可变量覆盖；`make observability-config`（`scripts/check-observability-config.sh`）在 CI lint job 校验 compose 解析、服务/端口、规则名、保留期、数据源与无密码字面量。
  - 部署：`deploy.sh prod` 追加 `--profile full --profile observability` 与 `--env-file .env --env-file runtime.env`，启动前检查观测必填变量非空且不打印值；staging 默认不启用观测栈；`LOG_LEVEL=info` 是 heartbeat/`ApiLogSilence` 前提。
- 6d worker / Kafka / 邮件可观测性（`add-worker-observability`，已实现待归档）：
  - 共享库：`internal/metrics/server.go` 抽出可复用指标 server 生命周期；新增 `internal/workerobs`（`Metrics`、`StartRuntime`、`BacklogSampler`、心跳循环）统一注册 `worker_processed_total{outcome}`（六值预置）、`worker_processing_duration_seconds`（长桶至 1800s）、`worker_inflight`、`worker_loop_errors_total{stage}`、`worker_stale_recovered_total{kind}`、`worker_heartbeat_timestamp_seconds`、`worker_backlog_sample_timestamp_seconds{scope}`、`worker_backlog_sample_errors_total{scope}` 及 `go_*`/`process_*`/`db_pool_*`。
  - worker 接入：`outbox-relay`、`transcode-worker`、`mail-worker` 按白名单映射记录 outcome/循环错误/inflight/耗时/stale 回收，输出带 `event`/`outcome`/`stage`/`job_id` 或 `delivery_id`/`attempt`/`worker_id` 的结构化日志并脱敏；启动 15s 后台积压采样（2s 超时、失败置 NaN+计数+限频错误日志、scrape 不查库），`outbox_*`/`mail_deliveries_*`/`transcode_jobs_*` gauge 暴露积压与最老 due 年龄。
  - 采集与拓扑：共享 `compose.observability.yml` 增加第六个服务 `kafka-exporter`（固定 `danielqsj/kafka-exporter:v1.7.0`，只读 group/topic filter，无宿主端口，仅观测网络；根/deploy 覆盖接入 broker 网络）；根与 deploy 的 worker 加 `blog_logs` 标签、观测网络与 JSON/指标环境；Alloy 改为通用标签规则（`service` 取值匹配 `^[a-z][a-z0-9-]*$`）；Prometheus 扩为五任务（`blog-api`/`relay`/`transcode-worker`/`mail-worker`/`kafka-exporter`）并统一 `service` 标签。
  - 告警/看板/runbook：规则扩为 13 条（新增 `WorkerDown`、`WorkerHeartbeatStale`、`WorkerBacklogSampleStale`、`OutboxBacklogStuck`、`MailDeliveryBacklogStuck`、`TranscodeBacklogStuck`、`KafkaConsumerLagHigh`、`KafkaExporterDown`、`WorkerDlqAdded`、`WorkerLoopErrors`，dev 缩短 `for`）；Alertmanager 增加 `WorkerDown` 按 `service` 抑制心跳/采样/积压告警（不抑制 Kafka 告警）；新增 `worker-pipeline.json` 18 面板看板；`docs/runbook.md` 增加对应 10 个处置小节与通用排查。
  - 校验与演练：`scripts/check-observability-config.sh` 扩展六服务/worker 拓扑/规则/看板/Alloy/无凭据检查；新增 `scripts/test-observability-config.sh` 14 个临时副本负例；固定镜像执行 Alloy `fmt --test` 与配置图加载校验、promtool/amtool 配置校验；隔离 Compose 项目完成正常/故障/并发/采样失败/生命周期/数据量/安全演练并记录于 `docs/drills/2026-12-15-worker-observability.md`。
