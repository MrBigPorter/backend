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
| app | 本地多阶段构建 | 8080:8080 | 无（无状态） | `GET /healthz` | db、redis healthy |
| db | postgres:18-alpine | 开发期 5433:5432 | pg_data → /var/lib/postgresql（18+ 布局） | `pg_isready -U blog -d blog` | — |
| redis | redis:7-alpine | 开发期 6379:6379 | redis_data → /data | `redis-cli ping` | — |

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

容器内用服务名互相访问；宿主只通过映射端口访问，二者互不影响。

### 3.4 端口规划

| 端口 | 服务 | 暴露范围 |
|---|---|---|
| 8080 | app HTTP | 开发、生产都暴露（生产经反向代理） |
| 5433 → 5432 | PostgreSQL | 仅开发期；生产不映射 |
| 6379 | Redis | 仅开发期；生产只走内网或不映射 |

### 3.5 持久化与备份

- `pg_data`、`redis_data` 用命名卷：删容器不丢数据，删卷才丢
- PostgreSQL 每日 `pg_dump` + 异地保存，并定期做恢复演练
- Redis 只放缓存和计数，允许丢失，不作为唯一数据源
- 生产环境执行迁移前先备份

### 3.6 启动与关闭顺序

**启动**

```
compose up
  → db 启动，healthcheck 通过
  → redis 启动，healthcheck 通过
  → 执行迁移（独立 job，或 app 启动时检查版本）
  → app 启动，/healthz 返回 200（/readyz 拆分留到迭代 6）
  → 接入流量
```

**关闭（SIGTERM）**

```
signal.NotifyContext 收到信号
  → srv.Shutdown：停止接收新请求，等在途请求（上限 10s）
  → close(viewStop)，等待落库 goroutine 退出
  → FlushAllViews：把内存剩余浏览量循环写库（上限 2s）
  → close(dropStop)：停止访问日志丢弃数上报
  → 日志队列 CloseTimeout：先 close(ch) 排空，超时 5s 后放弃剩余日志
  → sqlDB.Close：关闭连接池
  → 进程退出（退出码 0）
```

顺序由 `internal/app.Run` 里的 defer LIFO 保证：`d.close` 最先注册、最后执行；浏览量收尾最后注册、最先执行，所以 `FlushAllViews` 执行时连接池还活着。日志排空带 5 秒超时——stdout 卡住时进程最多多等 5 秒，不会被永久挂住。

要点：迁移先于 app；未就绪不接流量；关闭必须有超时兜底，不能无限等待。

启动侧分工：`main` 只创建信号 ctx 并决定退出码；`internal/app.Run` 负责配置、日志、连库、结构检查、装配、监听和关闭；`internal/app.serve` 只管 HTTP 生命周期（四个超时 + `Shutdown`），`ErrServerClosed` 视为正常。`/healthz` 含 2 秒 DB ping（503/`50301`）；`/readyz` 拆分与指标留到迭代 6。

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

运行模式与代理边界：`Env=prod` 时 `router.New` 在 `gin.New()` 之前调用 `gin.SetMode(gin.ReleaseMode)`，启动日志不再打印 `[GIN-debug]` 路由表；dev/test 保持 debug。`gin.New()` 之后调用 `SetTrustedProxies(nil)`，默认不信任任何代理，`ClientIP()` 使用 TCP 对端地址，客户端伪造 `X-Forwarded-For` / `X-Real-IP` 不会影响访问日志；接入反向代理后再配置可信 CIDR。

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
RequestID → AccessLog → Recovery → BodyLimit → Timeout → [Auth] → Handler
          → Service → Repository → GORM → PostgreSQL
```

| 中间件 | 迭代 | 作用 |
|---|---|---|
| RequestID | 1 | 生成或沿用 `X-Request-ID`，写入上下文、响应头、响应体与日志；必须最先执行 |
| AccessLog | 1（2 起异步） | 记录方法、路径、状态、耗时、client_ip、size 与 `request_id`；2xx/3xx info、4xx warn、5xx error。位于 Recovery 外层，才能记录 panic 后的 500；迭代 2 起 2xx/3xx/4xx 投递到异步队列，5xx 仍同步写 |
| Recovery | 1 | 自定义 Recovery：记录 panic 与堆栈，未写响应时转 500 统一 JSON，已写响应不重复写，并 `Abort` |
| BodyLimit | 0 | 全局请求体上限 1MB，超限按 400 处理 |
| Timeout | 2 | 每请求默认 3s（`REQUEST_TIMEOUT`），超时且未写出时返回 504/`50400`；ctx 传给鉴权与 GORM。位于 BodyLimit 之后、Auth 之前 |
| Auth | 0 | 解析 Bearer JWT，校验 `ver`，注入 user_id/username；失效 401，数据库故障 503。挂在受保护路由组（文章/评论写接口） |
| CORS | 6（未挂载） | 跨域，规划中 |
| RateLimit | 3 | 按 `ClientIP()` 的令牌桶，只挂公开读与登录/注册；超限 429/`42900` + `Retry-After`；`OPTIONS` 与 healthz 不消耗令牌，受保护写不挂 |

### 4.1 公开详情缓存与拦截（迭代 3）

只覆盖 `GET /api/v1/posts/:id`。列表、搜索、热门、`GET /api/v1/posts/mine/:id` 都不经过缓存，直接查库。

```
布隆过滤器（可能不存在 → 直接 404）
  → 详情快照 blog:v1:post:detail:<id>（命中 → 回填 view_count → 返回）
  → 负缓存   blog:v1:post:miss:<id>  （命中 → 直接 404）
  → singleflight（同 id 并发合并为一次）
  → 查库 → 回填详情快照 → 返回
```

| 项 | 规则 |
|---|---|
| 详情快照 TTL | `cache_ttl_seconds`（默认 60s）+ 0–15s 随机抖动（`detailTTL()`），避免一批 key 同时过期 |
| 负缓存 TTL | 10s，只缓存「已确认不存在」，挡住同一 ID 的重复穿透 |
| 缓存命中 | 快照只存标题/内容等公开字段；`view_count` 每次实时读取，不缓存 |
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
├── handlers/{auth,post,comment,tag}.go
├── repository/{errors,user,post,comment}.go
├── service/{auth,post,comment,tag}.go
├── pkg/
│   ├── apperr/errors.go  response/response.go
│   ├── logger/logger.go  requestid/requestid.go
│   ├── logqueue/logqueue.go  counter/counter.go  cache/redis.go
│   └── lru/lru.go
├── migrations/000001..000007_*.sql
├── docs/{requirements,architecture,database,api,testing,roadmap}.md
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
- 压测（2026-11-29）：中间件附加开销约 0.23ms（一次主键查询），串行 P99 0.43ms，低于 1ms 目标；暂不加缓存，详见 [test-report.md](test-report.md) 第八节
- `role` 不加入 claims；迭代 4 起鉴权时从数据库读取当前角色，旧 token 无需变更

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

## 十、迭代 4 关联项（勿遗漏）

> 以下不属于登录迭代 0 的实现范围，但改动用户体系时必须一并处理。

1. 登录/注册响应增加 `role` 与资料字段；`role` 不加入 JWT，鉴权时查库，旧 token 保持可用
2. 修改密码成功后必须执行 `token_version + 1`，让旧 token 立即失效
3. 登录/注册响应、`docs/api.md` 的 JWT 载荷说明、`docs/errors.md` 的权限错误同步更新
