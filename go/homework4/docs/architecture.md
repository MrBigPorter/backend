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
模型层     models/     GORM 模型与关系
数据层     GORM        SQL 生成与执行（不额外包 repository）
通用       pkg/        response、apperr、logqueue、counter、cache
```

**为什么不做 repository**：GORM 本身就是数据访问层，再包一层在单体项目里通常只是转发，增加文件不理解。将来需要多存储或复杂查询封装时再抽象。

**依赖方向**：handler → service → models/GORM；pkg 不依赖上层。service 通过 `NewXxxService(db *gorm.DB)` 构造注入，`main` 负责组装。

### 2.1 迭代 0 目录结构（子集）

```
homework4/
├── go.mod / go.sum          # 模块与依赖
├── main.go                  # 装配依赖、启动
├── router/router.go         # gin.Engine、中间件、路由注册
├── docker-compose.yml       # db 服务（迭代 3 加 redis）
├── .env.example             # 环境变量模板
├── .gitignore               # .env、*.log
├── config/
│   ├── config.go            # Viper 加载、默认值、环境变量覆盖
│   ├── config.dev.yaml      # 开发默认配置
│   └── config.prod.yaml     # 生产骨架（密钥留空，走环境变量）
├── models/models.go         # User、Post
├── service/                 # auth.go、post.go（业务逻辑）
├── handlers/                # auth.go、post.go（HTTP 层）
├── pkg/response/            # 统一返回
└── docs/                    # 六份设计文档 + environment.md
```

职责：根目录只放启动入口和部署文件；每个 Go 包只负责一层；`main` 只做装配，路由集中在 `router/`；`pkg/` 不反向依赖上层；`docs/` 只放文档。

后续迭代增加：
- 迭代 1：`middleware/`、`migrations/`、`Dockerfile`、`Makefile`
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
  → app 启动，/readyz 返回 200
  → 接入流量
```

**关闭（SIGTERM）**

```
停止接收新请求
  → 等待在途请求（上限 10s）
  → 异步日志队列 flush
  → 浏览量计数 flush
  → 关闭数据库连接
  → 进程退出
```

要点：迁移先于 app；未就绪不接流量；关闭必须有超时兜底，不能无限等待。

### 3.7 配置与密钥

| 变量 | 说明 | 生产来源 |
|---|---|---|
| `DATABASE_URL` | PG 连接串 | Secret |
| `REDIS_ADDR` | `redis:6379` | Secret / ConfigMap |
| `JWT_SECRET` | 签名密钥，≥32 字节，定期轮换 | Secret |
| `PORT` | 8080 | ConfigMap |
| `CONFIG_ENV` | dev / prod | 环境变量 |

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
| 日志 | stdout | 采集到 Loki / ELK |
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
RequestID → Logger → Recovery → CORS → RateLimit → [Auth] → Timeout
          → Handler → Service → GORM → PostgreSQL
```

| 中间件 | 迭代 | 作用 |
|---|---|---|
| RequestID | 1 | 生成 `X-Request-ID`，写入 ctx 和日志 |
| Logger | 1/2 | 记录方法、路径、状态、耗时；迭代 2 起异步投递 |
| Recovery | 0 | panic 转 500，避免进程退出 |
| CORS | 6 | 跨域 |
| RateLimit | 3 | 令牌桶，超限 429 |
| Auth | 0 | 解析 Bearer JWT，注入 user_id/role，失败 401 |
| Timeout | 2 | 每请求 3s，超时 504，并把 ctx 传给 GORM |

## 五、目录结构（最终态）

```
homework4/
├── main.go                      # 装配依赖、启动、优雅关闭
├── router/router.go             # gin.Engine、中间件、路由注册
├── config/{config.go,config.dev.yaml,config.prod.yaml}
├── models/models.go             # User / Post / Comment / Tag
├── middleware/
│   ├── requestid.go  logger.go  recovery.go
│   ├── cors.go  ratelimit.go  auth.go  timeout.go
│   └── metrics.go
├── handlers/{auth,post,comment,tag}.go
├── service/{auth,post,comment,tag}.go
├── pkg/
│   ├── apperr/errors.go  response/response.go
│   ├── logqueue/logqueue.go  counter/counter.go  cache/redis.go
│   └── lru/lru.go
├── migrations/000001..000006_*.sql
├── docs/{requirements,architecture,database,api,testing,roadmap}.md
├── docker-compose.yml  Dockerfile  Makefile
├── .golangci.yml  .github/workflows/ci.yml  .env.example
└── README.md
```

## 六、错误处理

统一返回：

```json
{"code":0,"message":"ok","data":{...}}
{"code":40300,"message":"只有作者可以修改","request_id":"..."}
```

| code | HTTP | 含义 |
|---|---|---|
| 40000 | 400 | 参数错误 |
| 40001 | 400 | 业务校验失败 |
| 40100 | 401 | 未认证 / token 无效 |
| 40300 | 403 | 无权限 |
| 40400 | 404 | 资源不存在 |
| 40900 | 409 | 唯一约束冲突 |
| 42900 | 429 | 限流 |
| 50000 | 500 | 内部错误 |
| 50301 | 503 | 依赖不可用 |
| 50400 | 504 | 请求超时 |

迭代 0 用哨兵错误（`ErrInvalidInput`、`ErrUsernameTaken` 等）+ `errors.Is` 映射；迭代 2 起改为 service 返回 `*apperr.Error`，handler 统一转成响应；未知错误记日志并返回 500，不泄露内部细节。

## 七、并发设计

| 场景 | 实现 | 覆盖知识点 |
|---|---|---|
| 异步日志 | 缓冲 channel + 2 个 worker + select + WaitGroup + close | goroutine、channel、worker pool |
| 浏览量 | atomic 计数 + Ticker 批量落库 + 退出 flush | atomic、mutex、ticker |
| 请求超时 | context.WithTimeout + db.WithContext | context |
| 优雅关闭 | signal.NotifyContext + Server.Shutdown + WaitGroup | context、WaitGroup |
| 限流（迭代 3） | x/time/rate 令牌桶 | 并发限速 |
| LRU（可选） | map + container/list + RWMutex | 算法 #18 |

原则：并发代码必须有 `-race` 测试；关闭路径必须能排出所有 worker。
