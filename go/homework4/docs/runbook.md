# 运行手册（Runbook）

按场景给出可直接复制的命令：**开发 → 测试 → 生产**。
配置项含义见 [environment.md](environment.md)，测试用例清单见 [testing.md](testing.md)，本文只讲“怎么跑”。

所有命令都在**项目根目录** `go/homework4` 执行——`config/` 是相对路径读取的，换目录会报找不到配置。

## 一、开发环境（本机日常写代码）

### 1.1 前置检查

```bash
go version             # go1.27.4
colima status          # 没起：colima start
docker compose version # v5.x
```

### 1.2 启动数据库

```bash
docker compose up -d --wait db
docker compose ps                      # STATUS 应为 healthy
```

验证能连上：

```bash
psql "host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable" -c 'select 1'
```

### 1.3 启动应用（二选一，不能同时开）

**方式 A：普通运行**

```bash
go run .
```

**方式 B：热重载（改代码自动重启）**

```bash
go install github.com/air-verse/air@latest   # 只装一次
export PATH="$PATH:$(go env GOPATH)/bin"     # 写进 ~/.zshrc 可永久生效
air
```

启动成功的日志：

```
[GIN-debug] POST   /api/v1/register --> ...
[GIN-debug] Listening and serving HTTP on :8080
```

> 两种方式都会占用 8080。同时开会报 `bind: address already in use`，先停掉旧的：
> `lsof -iTCP:8080 -sTCP:LISTEN` 找到 PID 后 `kill <pid>`。

### 1.4 快速验证

```bash
curl -s -X POST http://localhost:8080/api/v1/register \
  -H 'Content-Type: application/json' \
  -d '{"username":"porter","password":"123456","email":"porter@example.com"}'
```

- 首次：201，返回 `data.id`
- 再发一次：409，`code=40900`（唯一约束生效）
- 换用户名再测，或按 1.7 清库

登录（注册成功后）：

```bash
# username 登录
curl -s -X POST http://localhost:8080/api/v1/login \
  -H 'Content-Type: application/json' \
  -d '{"account":"porter","password":"123456"}'

# 邮箱登录（大小写、空格会被归一化）
curl -s -X POST http://localhost:8080/api/v1/login \
  -H 'Content-Type: application/json' \
  -d '{"account":"PORTER@example.com ","password":"123456"}'

# 错误密码：401 + 用户名或密码错误
curl -s -X POST http://localhost:8080/api/v1/login \
  -H 'Content-Type: application/json' \
  -d '{"account":"porter","password":"wrong"}'
```

成功响应带 `Cache-Control: no-store`，用 `curl -si` 可看到；token 用 `jq -r .data.token` 取出。错误码见 [errors.md](errors.md)。

> `/healthz` 目前**没有实现**（迭代 1 补），访问会 404，属正常现象。

### 1.5 看日志

日志全部写 stdout，没有日志文件。用 `air` 时就在它的终端里滚；前台 `go run .` 同样。

| 来源 | 样子 | 看什么 |
|---|---|---|
| Gin | `[GIN] 2026/11/29 - 10:00:00 \| 201 \| 1.2ms \| ::1 \| POST "/api/v1/register"` | 状态码、耗时 |
| GORM | `[2.1ms] [rows:1] INSERT INTO "users" ... VALUES ($1,$2,...)` | 执行了哪些 SQL，参数是 `$1` 占位符 |
| handler | `register failed: ...` | 只有 500 才打，带内部错误 |

- GORM 当前 `LogLevel=Info`，**每条 SQL 都打**，本地开发够用；生产要调回 `Warn`（见 [db/db.go](../db/db.go)）。
- 超过 200ms 的查询会被标成慢查询。
- 想后台跑并存文件：

```bash
go run . > /tmp/blog.log 2>&1 &
tail -f /tmp/blog.log
```

### 1.6 改配置

优先级：**环境变量 > yaml**。

```bash
# 方式 1：改 config/config.dev.yaml 后重启（air 会自动重启）
# 方式 2：临时覆盖
DATABASE_URL='host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable' go run .
```

`.env` **不会自动加载**，需要时手动导入：

```bash
set -a; source .env; set +a
```

改了 yaml 不生效，先 `printenv DATABASE_URL` 看是不是环境变量盖住了。

### 1.7 常用操作

```bash
# 进 psql（容器内）
docker exec -it blog-db psql -U blog -d blog

# 清空用户和文章，重置自增 id
docker exec blog-db psql -U blog -d blog \
  -c 'TRUNCATE TABLE users RESTART IDENTITY CASCADE;'

# 重启数据库（保留数据）
docker compose restart db

# 连不上 / 状态异常时看容器日志
docker compose logs -f db
```

> `docker compose down -v` 会**删除数据卷**，本地数据全没；只在确认可以重来时用。

## 二、测试环境

测试用独立库 `blog_test`，不碰开发库。

### 2.1 准备测试库（只需一次）

```bash
docker exec blog-db psql -U blog -d postgres -c "CREATE DATABASE blog_test;"
```

已存在会报 `already exists`，忽略即可。

### 2.2 跑全部测试

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -count=1 ./...
```

预期：

```
ok  blog/service
ok  blog/handlers
?   blog/...      [no test files]
```

- `-race`：并发检测，service 的并发注册用例必须开
- `-count=1`：不用上次的缓存结果
- DSN 必须是 **URL 形式**（handler 测试要解析它并追加 `search_path`），不要用 `host=... port=...` 那种

### 2.3 没设置环境变量会怎样

不设 `TEST_DATABASE_URL` 时，测试不会失败，而是 **skip**：

```
--- SKIP: TestRegister_Success (未设置 TEST_DATABASE_URL，跳过数据库测试)
```

看到一片 SKIP 就是命令里漏了环境变量。

### 2.4 只跑某类用例

```bash
export TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable'

go test ./service -run TestRegister -v      # service 层注册
go test ./handlers -run TestRegister -v     # HTTP 层注册
go test ./pkg/token -v                      # JWT 签发/解析
go test ./middleware -v                     # 鉴权、bodylimit
```

### 2.5 并行隔离说明

`go test ./...` 会**并行跑不同包**。两个包都连 `blog_test`，靠 schema 分开：

| 包 | schema | 表 |
|---|---|---|
| `service` | `public`（默认） | `users` |
| `handlers` | `handlers_test` | `users` |

每个用例开始前 `TRUNCATE`，结束再清一次，所以同包内、跨包都不会互相污染。

> ⚠️ 测试会清表。**绝对不要**把 `TEST_DATABASE_URL` 指向开发库 `blog`。
> 测试残留数据可手动清：`docker exec blog-db psql -U blog -d blog_test -c 'TRUNCATE users RESTART IDENTITY CASCADE;'`

### 2.6 手动查测试数据

```bash
docker exec -it blog-db psql -U blog -d blog_test
\dt public.*          # service 测试的表
\dt handlers_test.*   # handler 测试的表
```

### 2.7 覆盖率

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test -race -coverprofile=coverage.out ./service

go tool cover -func=coverage.out    # 每个函数的覆盖率
go tool cover -html=coverage.out    # 浏览器查看红绿标记
```

- 不带 `TEST_DATABASE_URL` 时数据库用例会 skip，覆盖率会虚低
- service 目标 ≥ 70%（见 [testing.md](testing.md)）
- `coverage.out` 是临时产物，不提交

## 三、生产环境

### 3.1 现状：本机模拟生产（可运行）

**部署前备份（每次改 `users` 表之前）**

新版本启动时会跑 `AutoMigrate` 补列（本次是 `users.token_version`），顺序必须是**先备份、再启动**：

```bash
# 放仓库外，避免误提交；有单独备份盘时改成挂载路径
BACKUP_DIR="$HOME/backups/blog"
mkdir -p "$BACKUP_DIR"
TS=$(date +%Y%m%d-%H%M%S)

# 推荐：整库备份（结构 + 数据；custom 格式自带压缩）
pg_dump -d "$DATABASE_URL" -Fc -f "$BACKUP_DIR/blog-$TS.dump"

# 只想备份 users 时（结构 + 数据）
pg_dump -d "$DATABASE_URL" -Fc -t public.users -f "$BACKUP_DIR/users-$TS.dump"

# 校验：文件非空，且能列出备份内容
ls -lh "$BACKUP_DIR"/*.dump
pg_restore -l "$BACKUP_DIR/blog-$TS.dump" | head
shasum -a 256 "$BACKUP_DIR"/*.dump > "$BACKUP_DIR/SHA256SUMS-$TS.txt"   # Linux 用 sha256sum
```

恢复演练（在临时库做，不碰生产）：

```bash
psql "$DATABASE_URL" -c 'CREATE DATABASE blog_restore;'
pg_restore -d 'host=<db-host> port=5432 user=<user> password=<pwd> dbname=blog_restore sslmode=require' \
  --no-owner --no-privileges "$BACKUP_DIR/blog-$TS.dump"
psql 'host=<db-host> port=5432 user=<user> password=<pwd> dbname=blog_restore sslmode=require' \
  -c 'SELECT count(*) FROM users;'
psql "$DATABASE_URL" -c 'DROP DATABASE blog_restore;'
```

真要回滚时：**先停应用**，再用整库备份恢复：

```bash
pg_restore -d "$DATABASE_URL" --clean --if-exists --no-owner --no-privileges "$BACKUP_DIR/blog-$TS.dump"
```

> `users` 单表备份适合核对与临时库演练；生产回滚优先整库恢复，因为 `posts.user_id` 有外键，单表覆盖容易造成不一致。备份不要只留在数据库所在机器上。

**编译**

```bash
go build -o blog .
```

**启动**（两个值必须注入，`config.prod.yaml` 里是空的）

```bash
CONFIG_ENV=prod \
DATABASE_URL='host=<db-host> port=5432 user=<user> password=<pwd> dbname=<db> sslmode=require' \
JWT_SECRET="$(openssl rand -base64 32)" \
./blog
```

| 变量 | 必填 | 不填的后果 |
|---|---|---|
| `CONFIG_ENV=prod` | 是（否则读 dev 配置） | 用开发默认值连本地 5433 |
| `DATABASE_URL` | 是 | 连库失败，启动退出：`连接数据库失败: ...` |
| `JWT_SECRET` | 是，且 ≥32 字节 | 启动退出：`jwt_secret 不能为空` / `jwt_secret 至少 32 字节`；prod 下使用开发默认值也会退出 |
| `PORT` | 否 | 默认 8080，可用 `PORT=9000 ./blog` 覆盖 |

> 二进制也要在**有 `config/` 目录的位置**运行（项目根目录，或把 `config/` 一起拷到二进制旁边），否则 `load config` 直接失败。

**当前生产能力短板（别当成完整生产方案）**

| 缺口 | 影响 |
|---|---|
| 启动时跑 `AutoMigrate` | 需要 DDL 权限；多副本同时启动有竞争；无法回滚 |
| 没有 `/healthz`、`/readyz` | 负载均衡/编排无法判断实例是否可用 |
| 没有优雅关闭 | 发版时在途请求被直接切断 |
| 明文 HTTP | 必须由 Nginx 等反向代理终止 TLS |
| 日志只有 stdout | 需要平台采集，没有文件轮转与结构化字段 |
| `JWT_SECRET` 无轮换机制 | 更换密钥会使全部 token 失效，用户需重新登录 |
| 时区 | 容器默认 UTC，接口 `created_at` 是 `...Z`；本机开发可能是 `+08:00`，对比时注意 |

**上线前检查**

- [ ] `JWT_SECRET` 是随机生成、≥32 字节，且与开发值不同
- [ ] `sslmode` 不是 `disable`
- [ ] 5433/5432 没有对公网暴露
- [ ] 前面有反向代理做 TLS
- [ ] 已按 3.1 备份整库（至少 `users`），备份文件可被 `pg_restore -l` 读取

### 3.2 目标态（迭代 1 落地，**尚未实现**）

| 项 | 目标 | 状态 |
|---|---|---|
| 镜像 | 多阶段 Dockerfile，builder 编译 → 运行镜像非 root | 未落地 |
| 容器编排 | compose 增加 `app` 服务，`depends_on: db healthy`，`docker compose logs -f app` | 未落地 |
| 迁移 | golang-migrate 独立 job：备份 → migrate up → 启 app；不再用 AutoMigrate | 未落地 |
| 探针 | `/healthz`（迭代 1）；`/readyz` 含 DB ping（迭代 6，与指标一起） | 未落地 |
| 关闭 | `signal.NotifyContext` + `http.Server.Shutdown`，在途请求上限 10s | 未落地 |
| 可观测 | Request-ID、结构化日志（迭代 1），指标（迭代 6） | 未落地 |
| 密钥 | 来自平台 Secret，不进镜像、不进仓库 | 未落地 |

这部分设计与理由见 [architecture.md](architecture.md) 第 3 节，落地后本文再补操作命令。

## 四、环境对照与常见问题

### 4.1 三种环境对照

| 项 | 开发 | 测试 | 生产 |
|---|---|---|---|
| 应用运行 | 宿主机 `go run .` / `air` | 宿主机 `go test` | 二进制 / 容器（目标态） |
| 数据库 | 容器 `localhost:5433/blog` | 容器 `localhost:5433/blog_test` | 托管 PG，`DATABASE_URL` 注入 |
| 配置来源 | `config.dev.yaml` | `TEST_DATABASE_URL` | `config.prod.yaml` + 环境变量 |
| 密钥 | yaml 里的开发值 | 测试代码里的 `test-secret` | `JWT_SECRET`（Secret） |
| 日志 | Gin + GORM Info，stdout | 测试输出，`-v` 才详细 | stdout 采集（目标态结构化） |
| 迁移 | `AutoMigrate` 随启动 | 测试内 `AutoMigrate` | 目标态：迁移 job |
| 探针 | 无 | 无 | 目标态：healthz/readyz |
| TLS | 无 | 无 | 反向代理终止 |

> [architecture.md](architecture.md) 里的“容器联调”形态（compose 起 app）目前也未实现，等迭代 1 的 Dockerfile。

### 4.2 常见问题

| 现象 | 原因 | 解法 |
|---|---|---|
| `Cannot connect to the Docker daemon` | colima 没启动 | `colima start` |
| `port is already allocated` / 5433 冲突 | 端口被占 | `lsof -iTCP:5433 -sTCP:LISTEN` 查占用 |
| `bind: address already in use`（8080） | 旧的 `go run`/`air` 还在 | 杀掉旧进程再启动 |
| `load config: jwt_secret 不能为空` / `至少 32 字节` | `CONFIG_ENV=prod` 但没给 `JWT_SECRET`，或密钥太短 | 注入 ≥32 字节随机值：`export JWT_SECRET="$(openssl rand -base64 32)"` |
| `jwt_secret 不能使用开发默认值` | prod 下仍用 `config.dev.yaml` 的默认密钥 | 注入独立的生产密钥 |
| `连接数据库失败` | `DATABASE_URL` 空或地址/密码错 | 检查连接串；本地确认 db 是 healthy |
| `open config/config.*.yaml: no such file` | 不在项目根目录运行 | `cd` 回项目根目录，或把 `config/` 放二进制旁 |
| 接口返回 404（`/healthz`） | 尚未实现 | 迭代 1 提供，不是故障 |
| 测试全是 SKIP | 没设 `TEST_DATABASE_URL` | 按 2.2 的命令带上前缀 |
| 测试报 409 用户名已存在 | 上次数据没清 / 没设测试库指向 | 确认 DSN 是 `blog_test`，或手动 TRUNCATE |
| 改了代码行为没变 | 没重启，或 `go run` 不会热重载 | 用 `air`，或手动重启 |
| `created_at` 时区看起来不对 | 容器 UTC vs 本机 +08:00 | 对比时统一按 UTC 理解 |
