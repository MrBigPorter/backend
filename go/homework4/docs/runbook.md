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
make migrate-up     # 迭代 1 起：先把结构升到最新，启动时不再 AutoMigrate
go run .
```

**方式 B：热重载（改代码自动重启）**

```bash
go install github.com/air-verse/air@latest   # 只装一次
export PATH="$PATH:$(go env GOPATH)/bin"     # 写进 ~/.zshrc 可永久生效
make migrate-up
air
```

启动成功的日志：

```
[GIN-debug] POST   /api/v1/register --> ...
[GIN-debug] Listening and serving HTTP on :8080
```

> 若日志提示「数据库未迁移：请先执行 make migrate-up」，说明跳过迁移直接启动了应用。应用只校验 `comments` 表以及 `posts` 的 `status`、`view_count`、`deleted_at` 列是否存在，不会自动建表。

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

> `/healthz` 已实现（迭代 1，tasks 5.1，含 2 秒数据库 ping）：`curl -si localhost:8080/healthz` 返回 200；数据库断开时返回 503/`50301`，响应不包含 SQL 或连接细节。响应头与响应体都带同一个 `X-Request-ID`/`request_id`，可用 `curl -si -H 'X-Request-ID: trace-123' ...` 验证回显。`/readyz` 当前未实现（返回 404），发布冒烟不要依赖它。

### 1.5 看日志

日志全部写 stdout，不落文件、不进数据库；由 `log/slog` 统一输出。用 `air` 时就在它的终端里滚；前台 `go run .` 同样。

| 来源 | 样子 | 看什么 |
|---|---|---|
| AccessLog | `time=... level=INFO msg=http_request method=POST path=/api/v1/register status=201 latency=1.2ms client_ip=::1 size=123 request_id=trace-123` | 状态码、耗时；2xx/3xx info、4xx warn、5xx error；`request_id` 与响应头一致 |
| GORM | `time=... level=INFO msg="[2.1ms] [rows:1] INSERT INTO \"users\" ... VALUES ($1,$2,...)" component=gorm` | 执行了哪些 SQL，参数是 `$1` 占位符 |
| handler | `level=ERROR msg="register failed" err=... request_id=...` | 只有 500 才打，带内部错误 |

- dev 默认 `text` + `info`，每条 SQL 都打；prod 默认 `json` + `warn`，快查询静默，只留慢查询、错误与 4xx/5xx 访问日志。
- 临时看全量请求日志：`LOG_LEVEL=info go run .`；临时切 JSON：`LOG_FORMAT=json go run .`。非法值启动失败。
- 超过 200ms 的查询记为 warn；`IgnoreRecordNotFoundError` 让「查不到」不刷屏。
- 按请求追踪：把响应头 `X-Request-ID` 交给 `grep`，或 `jq` 过滤 JSON 日志里的 `request_id`。
- 想后台跑并存文件（仅本地排障，正式方案是平台采集）：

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

# 迁移状态 / 升级（迭代 1 起）
make migrate-version
make migrate-up

# 迁移前后核对结构，确认 baseline 没有与实际库漂移
docker exec blog-db psql -U blog -d blog -c '\d users' -c '\d posts' -c '\d comments'

# 清空用户、文章与评论，重置自增 id（外键级联会一并清理）
docker exec blog-db psql -U blog -d blog \
  -c 'TRUNCATE TABLE users RESTART IDENTITY CASCADE;'

# 重启数据库（保留数据）
docker compose restart db

# 连不上 / 状态异常时看容器日志
docker compose logs -f db
```

> `docker compose down -v` 会**删除数据卷**，本地数据全没；只在确认可以重来时用。

### 1.8 限流与 ClientIP（反向代理 / NAT）

公开读与登录/注册按 `ClientIP()` 限流，默认令牌桶是 `rps=5`、`burst=10`（[environment.md](environment.md) 有五个配置项，包含最大记录数）。排障时先确认「服务看到的客户端 IP」是不是你以为的那个。

- **本机直连**：`trusted_proxies` 为空时等价于 `SetTrustedProxies(nil)`，`ClientIP()` 取 TCP 对端地址，`curl` 到 `localhost` 通常得到 `127.0.0.1` 或 `::1`，正常。
- **经过 Caddy / Nginx / 负载均衡**：TCP 对端是反代地址。未配置 `trusted_proxies` 时所有请求会共用反代那一个令牌桶，真实用户互相挤占。把反代地址加入可信列表即可，无需改代码：
  - 配置文件或环境变量：`trusted_proxies: "127.0.0.1/32"` / `TRUSTED_PROXIES=127.0.0.1/32`（宿主机 Caddy 反代到 `127.0.0.1:8080` 的默认场景，`compose.prod.yml` 已注入）
  - 容器里看到的来源若是 Docker 网桥网关（如 `172.18.0.1`），改成实际网段（如 `172.18.0.0/16`）
  - 只填真实反代网段，不要写 `0.0.0.0/0`；否则客户端可以伪造 `X-Forwarded-For` 绕过限流。非法 IP/CIDR 会在启动校验阶段直接失败
- **NAT 误伤**：公司/校园/运营商 NAT 后的用户共享同一个公网 IP，会共用一个桶。若确认大量正常用户被 429，优先提高 `rate_limit_burst` / `rate_limit_rps`，或把限流前移到入口（WAF/网关）按更细维度计数；不要为了绕过误伤直接关掉全部限流。
- **429 判定**：响应带 `Retry-After` 秒数；客户端应按该值等待后重试。日志里同一 `client_ip` 短时间大量 429，先查是否反代未配置可信网段或 NAT 集中。
- **内存回收**：`rate_limit_idle_seconds` 内未出现的 IP 会被后台 ticker 删除，默认 300s；每个限流器另有 `rate_limit_max_entries` 硬上限（默认 10000，公开与上传各一份），插入新 key 且已满时淘汰最久未出现的记录，因此 map 不会无限增长。被淘汰的 key 再次请求会按新桶计数；若大量轮换 key 挤掉正常记录，可调大上限或在上游按真实来源限流。

### 1.9 上传暂存清理（R2 `incoming/`）

上传统一先写私有桶的 `incoming/{userID}/{fileID}`：complete 成功后由服务端复制到 `files/` 或公开头像桶，失败、超时或进程中断会留下暂存对象。

- **应用内 janitor**：每 60s 领取一批过期 `pending`（`expires_at <= now()`，固定 `batch=100`），删 `incoming_key` 并把行标 `rejected`。正常路径不需要手工清理。
- **桶生命周期兜底**：在 Cloudflare R2 控制台进入私有桶 → Settings → Object lifecycle rules → 新增规则：prefix `incoming/`，动作 Delete objects，期限 1 day。它负责清理 janitor 删除失败、进程崩溃或迁移回退遗留的对象；两套机制都幂等，重复删除无害。

手工排查过期行：

```sql
SELECT id, user_id, incoming_key, expires_at
FROM files
WHERE status = 'pending' AND expires_at < now()
ORDER BY expires_at, id
LIMIT 100;
```

手工清理超过 1 天的暂存对象（先配置好 rclone 的 S3 兼容 remote；`--min-age 24h` 避免误删正在上传的文件）：

```bash
# 先 dry-run 确认范围
rclone delete r2:<私有桶>/incoming --min-age 24h --dry-run
# 确认后执行
rclone delete r2:<私有桶>/incoming --min-age 24h
```

> 不要用 `rclone purge` 或整前缀删除：会把用户正在上传的对象一起删掉。手工删对象不会改数据库；对应 `pending` 行由 janitor 标 `rejected`，或保留在表里人工核对。

### 1.10 头像生命周期（绑定 / 换头像 / 解绑）

头像对象放在公开桶 `avatars/{userID}/{fileID}`。正常路径：

1. `POST /api/v1/uploads/presign`（`purpose=avatar`）→ 客户端 PUT → `POST /api/v1/uploads/{id}/complete`，文件变 `ready`；
2. `PUT /api/v1/users/me` 带 `avatar_file_id` 绑定：一个事务里新文件写 `attached_at`、旧文件清 `attached_at`、更新 `users.avatar_file_id`/`avatar_url`；
3. 事务提交后自动清理被换下的旧文件：软删 `files` 行并删公开桶对象，失败只 warn；
4. `DELETE /api/v1/users/me/avatar` 解绑：先事务清空用户两列与旧文件 `attached_at`，提交后再 best-effort 软删文件与删对象；没有头像时幂等 200。

**删除保护**：`files.attached_at` 非空表示头像仍绑定，`DELETE /api/v1/files/{id}` 返回 409/`40900`。解绑或换头像会清空它，之后才能删。不要手工把 `attached_at` 改成 NULL 绕过保护，那会留下指向不存在文件的 `avatar_url`。

**清理失败怎么查**：换头像/解绑后对象删除失败时，日志有一条：

```text
level=WARN msg="cleanup old avatar failed" file_id=42 err="..."
```

文件行已经软删、对象可能还在。按 `file_id` 查出 key 后手工删：

```sql
SELECT id, user_id, final_key, status, deleted_at
FROM files
WHERE id = 42;
```

```bash
rclone deletefile r2:<公开桶>/avatars/<userID>/<fileID>
```

对象删除本身是幂等的，重复删不会报错。若手工删掉了仍在使用的对象（`attached_at` 非空），用户头像会显示裂图：让用户重新上传并把 `avatar_file_id` 换成新文件即可，数据库不需要回滚。

### 1.11 outbox relay 与 Kafka（异步投递）

视频 complete 不直接发 Kafka：同一事务先写 `outbox` 表，`cmd/outbox-relay` 把到点未发布的行发出去。API 进程不连 Kafka；relay 挂了只影响消息晚到，不影响上传成功。

**启动**

```bash
# 首次：按 kafka-lab.md 第 0 节的完整 docker run 命令启动 Kafka 并建 topic
# 之后：容器已存在，直接启动
docker start kafka-lab

# topic 应存在（没有就按 kafka-lab.md 建）
docker exec kafka-lab /opt/kafka/bin/kafka-topics.sh --bootstrap-server localhost:9092 --list
```

relay 与 API 分两个终端，读同一份 `config.dev.yaml`：

```bash
go run ./cmd/outbox-relay
```

启动成功：

```
time=... level=INFO msg="outbox relay 启动" batch=100 interval=1s stale_after=35m0s recover_every=1m0s outbox_retention=168h0m0s cleanup_every=1h0m0s
```

Kafka 暂时连不上也能启动；发布失败会记进 `outbox.attempts` / `last_error`，下一轮继续重试。

**积压查看（outbox 表）**

```sql
-- 到点未发布的总数：持续增长说明 relay 没在跑，或 Kafka 不通
SELECT count(*) FROM outbox WHERE published_at IS NULL AND available_at <= now();

-- 看前面几条是谁卡住了
SELECT id, topic, partition_key, attempts, last_error, available_at
FROM outbox
WHERE published_at IS NULL
ORDER BY available_at, id
LIMIT 20;
```

`partition_key` 就是 `file_id`；每发布失败一次 `attempts` +1。

**定位一条卡住的 outbox（四步）**

1. 从上面查询挑一行，记下 `partition_key`（file_id）和 `last_error`。
2. 看 relay 日志：`grep 'outbox relay' /tmp/relay.log`（日志按 1.5 的方式重定向）。`本轮失败` 是事务级错误；逐行发布失败只记在 `last_error`。
3. 对照任务状态：

```sql
SELECT id, file_id, status, attempts, max_attempts,
       next_run_at, locked_at, worker_id, error_code
FROM video_transcodes
WHERE file_id = 42;   -- 换成上面的 partition_key
```

4. 判定：

| 现象 | 含义 | 处理 |
|---|---|---|
| `last_error` 非空且 `attempts` 增长 | Kafka 路径问题（broker 没起、topic 不存在） | `docker ps` 看 `kafka-lab`；`kafka-topics.sh --list` 查 topic |
| `status='processing'` 且 `locked_at` 超过 35 分钟 | worker 崩溃，任务卡死 | 等 relay 下一分钟回收：未耗尽则改回 `queued` 重投，耗尽则 `failed` + `error_code='stale_lock'` + DLQ；不用手工改表 |
| `status='queued'` 但 outbox 无对应行 | relay 已领走或任务还没入队 | 按 `partition_key` 查 outbox；确认 complete 事务是否提交 |
| `status='failed'` | 转码本身失败，消息已进 DLQ | 看 `error_code`，按 DLQ 流程处理 |

**死信查看（DLQ）**

`video.transcode.dlq` 只放耗尽重试的转码任务；payload 只有 `job_id/file_id/attempt`，不含文件名、URL 或签名：

```bash
docker exec kafka-lab /opt/kafka/bin/kafka-console-consumer.sh \
  --bootstrap-server localhost:9092 --topic video.transcode.dlq \
  --from-beginning --timeout-ms 5000 \
  --property print.key=true --property print.partition=true
```

DLQ 只读不改：修好原因后按 `file_id` 重新投递（把 `video_transcodes` 改回 `queued`，再插一条 outbox），或让用户重新上传。

**重复消息处理**

- 重复是正常预期：relay 发布成功但 COMMIT 失败时会重发同一条（at-least-once）。消费端用 `WHERE status='queued'` 条件更新吞掉，`attempts` 不会多算。
- 同一 `file_id` 被处理多次，先看 `video_transcodes.attempts`：只有真正转码失败才 +1，重复消息不会。
- 不要手工重置 consumer offset 来“修”重复；只有确认整批消息丢失时才用 `kafka-consumer-groups.sh --reset-offsets`，且先停 worker。

**7 天清理**

relay 每小时删一批 `published_at < now() - interval '7 days'` 的已发布行（每批 1000，删满继续）。手工核对：

```sql
SELECT count(*) FROM outbox WHERE published_at < now() - interval '7 days';
```

未发布的行永远不动；清理是物理删除，不入回收站。

**停机**

Ctrl+C 或 `docker stop` 发 SIGTERM：当前批事务回滚，行保持未发布，`attempts` 不增加（取消不算发布失败），下次启动重发。

### 1.12 邮件通知链路（Mailpit + mail-worker）

链路：业务事务写 `notification_deliveries` + `outbox` → `outbox-relay` 发到 `notification.email` → `mail-worker` 领取、渲染、SMTP 发送 → Mailpit 收信。

**启动**

```bash
make mailpit            # 只起 Mailpit；Web UI http://localhost:8025，SMTP localhost:1025
go run ./cmd/mail-worker
```

Kafka 按 1.11 先起好，`notification.email` / `notification.email.dlq` 两个 topic 必须存在。启动成功会打印 worker 数、topic 与 consumer group。

配置里 `mail_enabled: false` 时 worker 启动即退出（exit 0），这是预期，不是故障。

**发一封欢迎信**

注册一个新用户，然后查投递表：

```sql
SELECT id, event_type, status, attempts, next_run_at, sent_at, last_error
FROM notification_deliveries
ORDER BY id DESC
LIMIT 5;
```

正常应在 1–2 秒内变成 `sent`，Mailpit 里能看到对应邮件。worker 日志按 `delivery_id` 检索：

```bash
grep 'delivery_id=42' /tmp/mail-worker.log
```

**SMTP 故障**

```bash
docker compose stop mailpit     # 模拟 SMTP 挂掉
# 触发一封新邮件；worker 日志出现发送失败，投递行变为 pending
docker compose start mailpit    # 恢复后等退避时间自动重发
```

判定：

| 现象 | 含义 | 处理 |
|---|---|---|
| `status='pending'`，`attempts` 增加 1，`next_run_at` 为 +1m/+5m/+15m | 可重试失败（连不上、4xx、超时） | 无需手工处理，到点自动重试 |
| `attempts=4`，`status='failed'`，`last_error` 非空 | 次数耗尽或不可重试（5xx、模板/收件人非法） | 修好原因后按下面「手工重放」 |
| 行一直 `processing`，`locked_at` 停在过去 | worker 被 `kill -9` 或容器被杀 | 等 janitor 回收（默认 2 分钟） |

**stale 恢复（不用手工改表）**

`mail-worker` 内的 janitor 每分钟扫一次 `processing` 且 `locked_at` 超 `mail_stale_lock`（默认 2m）的行：

- 还有次数：改回 `pending` 并补一条立即到期的 outbox，下一次 Claim 才 +1；
- 次数耗尽：标 `failed`，`last_error='stale_lock'`，补一条 DLQ 消息。

手工核对卡住的行：

```sql
SELECT id, event_type, attempts, max_attempts, locked_at, worker_id
FROM notification_deliveries
WHERE status = 'processing'
ORDER BY locked_at
LIMIT 20;
```

超过 2 分钟还不动，先看 worker 是否在跑（`docker ps` / `ps`），不要直接改 `locked_at`。

**DLQ 查看**

`notification.email.dlq` 只放耗尽重试的投递，payload 只有 `{"delivery_id":N}`，不含邮箱与正文：

```bash
docker compose exec -T kafka /opt/kafka/bin/kafka-console-consumer.sh \
  --bootstrap-server localhost:9092 --topic notification.email.dlq \
  --from-beginning --timeout-ms 5000 \
  --property print.key=true --property print.partition=true
```

**手工重放一封 failed 投递**

DLQ 消息只读，不要改消息本身；按 `delivery_id` 在投递表里重放：

```sql
-- 1. 确认原因并清掉终态
UPDATE notification_deliveries
SET status = 'pending', attempts = 0, next_run_at = now(),
    last_error = NULL, locked_at = NULL, worker_id = NULL
WHERE id = 42 AND status = 'failed';

-- 2. 补一条 outbox，让 relay 重新投递
INSERT INTO outbox (topic, partition_key, payload)
SELECT 'notification.email', user_id::text, jsonb_build_object('delivery_id', id)
FROM notification_deliveries
WHERE id = 42;
```

注意：重放会重新发送；若担心重复，先把 `recipient_email` 与模板数据核对一遍，确认这封信确实没发出去。

**7 天清理**

janitor 每小时删一批 `sent`/`failed` 且 `updated_at < now() - mail_retention` 的行（默认 720h，每批 1000）。`pending`/`processing` 永远不删。

**停机**

SIGTERM 后 worker 停止拉取，但已领取的邮件会在 `mail_shutdown_timeout`（默认 15s）内发完并写回状态；未 commit 的 Kafka 消息下次重投。容器 `stop_grace_period` 为 40s，比宽限期长，正常不会被强杀。

### 1.13 邮箱验证 token 维护（迭代 4.5b）

验证 token 存在 `email_verification_tokens`，只存 SHA-256 哈希，字段：`user_id`、`token_hash`、`expires_at`、`used_at`、`created_at`。过期或已用 token 不再有业务作用，可定期清理：

```bash
# 先看规模
docker exec blog-db psql -U blog -d blog -c \
  "SELECT count(*) FILTER (WHERE used_at IS NULL AND expires_at > now()) AS active,
          count(*) FILTER (WHERE used_at IS NOT NULL OR expires_at <= now()) AS stale
   FROM email_verification_tokens;"

# 删除过期超过 7 天的；无需停服
docker exec blog-db psql -U blog -d blog -c \
  "DELETE FROM email_verification_tokens WHERE expires_at < now() - interval '7 days';"
```

排查用户收不到验证邮件时，按顺序看：

```bash
# 1. 用户是否真的未验证
docker exec blog-db psql -U blog -d blog -c \
  "SELECT id, email, email_verified_at FROM users WHERE email = 'user@example.com';"

# 2. 是否登记了投递、卡在哪个状态
docker exec blog-db psql -U blog -d blog -c \
  "SELECT id, event_id, status, attempts, next_run_at, last_error
   FROM notification_deliveries
   WHERE event_id LIKE 'register_verify:%' ORDER BY id DESC LIMIT 10;"

# 3. 是否真的签发过 token（created_at 也是重发冷却的依据）
docker exec blog-db psql -U blog -d blog -c \
  "SELECT id, user_id, expires_at, used_at, created_at
   FROM email_verification_tokens WHERE user_id = 1 ORDER BY created_at DESC;"
```

常见原因：`mail_verify_base_url` 还是 `http://localhost:8080`（用户点不开）、SMTP/Mailpit 未启动、投递行 `failed`（看 `last_error`）、60 秒冷却内重复点击。修复外部依赖后可让用户重新点“重发”，或按 1.12 重放投递行。

**紧急放行（所有用户都被门禁挡住）**：迁移 000009 已把存量用户回填为已验证；若新环境顺序错误或迁移回填失败，可手工解锁全部未验证用户：

```bash
docker exec blog-db psql -U blog -d blog -c \
  "UPDATE users SET email_verified_at = now() WHERE email_verified_at IS NULL;"
```

这会让这些账号跳过邮箱验证，只应作为事故止损；恢复后应审计哪些账号被手工放行。

**迁移 000009 回滚是有损的**：`down` 会删除 `email_verification_tokens` 和 `users.email_verified_at`，所有验证状态与未使用 token 一并丢失；回滚后必须同时回退到不含门禁的二进制，否则登录门禁会因缺列报错。生产回滚前先备份：

```bash
docker exec blog-db pg_dump -U blog -d blog -t email_verification_tokens -t users > backup-000009.sql
```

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
  make test
```

`make test` 内部是 `go test -race -count=1 ./...`；缺少 `TEST_DATABASE_URL` 时会直接失败并提示，不会假全绿。不依赖数据库的用例用 `make test-unit`。

预期：

```
ok  blog/service
ok  blog/handlers
?   blog/...      [no test files]
```

- `-race`：并发检测，service 的并发注册用例必须开
- `-count=1`：不用上次的缓存结果
- DSN 必须是 **URL 形式**（handler 测试要解析它并追加 `search_path`），不要用 `host=... port=...` 那种

### 2.3 缺少环境变量会怎样

- 走 `make test`：缺少 `TEST_DATABASE_URL` 时直接失败并提示，不会执行测试：

  ```
  TEST_DATABASE_URL 未设置，数据库用例会全部 skip；请指向独立测试库 blog_test
  ```

- 直接执行 `go test ./...`：数据库用例仍会 **skip**，终端显示 `ok` 但没测数据库：

  ```
  --- SKIP: TestRegister_Success (未设置 TEST_DATABASE_URL，跳过数据库测试)
  ```

  看到一片 SKIP 就是命令里漏了环境变量；不依赖数据库的部分可以单独跑 `make test-unit`。

### 2.4 只跑某类用例

```bash
export TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable'

go test ./service -run TestRegister -v      # service 层注册
go test ./handlers -run TestRegister -v     # HTTP 层注册
go test ./pkg/token -v                      # JWT 签发/解析
go test ./middleware -v                     # 鉴权、bodylimit、request-id
go test ./migrations -v                     # 迁移 up/down/up

# 测试库上手动验证回退与再升级
go run ./cmd/migrate -url "$TEST_DATABASE_URL" down 1
go run ./cmd/migrate -url "$TEST_DATABASE_URL" up
```

### 2.5 并行隔离说明

`go test ./...` 会**并行跑不同包**，靠 schema 隔离：`service` 用 `public`，`handlers` 用 `handlers_test`，`middleware` 用 `middleware_test`，`migrations` 用 `migrations_test`。各包的建表方式、清理策略与排错约定以 [testing.md](testing.md) 2.2–2.5 为准。

> ⚠️ 测试会清表。**绝对不要**把 `TEST_DATABASE_URL` 指向开发库 `blog`。
> 测试残留数据可手动清：`docker exec blog-db psql -U blog -d blog_test -c 'TRUNCATE comments, posts, users RESTART IDENTITY CASCADE;'`

### 2.6 手动查测试数据

```bash
docker exec -it blog-db psql -U blog -d blog_test
\dt public.*          # service 测试的表
\dt handlers_test.*   # handler 测试的表
\dt middleware_test.* # 中间件测试的表
\dt migrations_test.* # 迁移测试的表（测试结束后会被 DROP，通常看不到）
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

**部署前备份（每次迁移前）**

迭代 1 起应用启动不再执行 `AutoMigrate`；结构变更必须先跑迁移。顺序固定为**先备份 → 再迁移 → 再启动**：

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

生产部署优先用 `deploy/scripts/backup.sh <环境目录> [备份目录]`：脚本会自动检查备份非空、`pg_restore -l` 可读，并写出 `.sha256` 文件（`umask 077`）。校验哈希：

```bash
cd /opt/blog/prod
out="$(./scripts/backup.sh /opt/blog/prod /opt/blog/backups/prod)"
(cd /opt/blog/backups/prod && sha256sum -c "$(basename "$out").sha256")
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

**迁移**（独立步骤，不要塞进应用启动）

```bash
go run ./cmd/migrate -url "$DATABASE_URL" up
go run ./cmd/migrate -url "$DATABASE_URL" version   # 期望版本 10，dirty=false
```

迁移失败进入 dirty 状态时，先定位失败语句，修复后用 `force <version>` 恢复；生产优先向前修复，不依赖 down。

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
| `JWT_SECRET` | 是（目标 ≥32 字节；prod 拒绝开发默认值，长度尚未校验） | 为空、或 prod 使用开发默认值时启动退出 |
| `PORT` | 否 | 默认 8080，可用 `PORT=9000 ./blog` 覆盖 |

> 二进制也要在**有 `config/` 目录的位置**运行（项目根目录，或把 `config/` 一起拷到二进制旁边），否则 `load config` 直接失败。

**当前生产能力短板（别当成完整生产方案）**

| 缺口 | 影响 |
|---|---|
| 没有 `/readyz` | 当前只有 `/healthz`（含 2 秒 DB ping），不校验迁移版本或新增表结构；发布冒烟必须额外请求新功能接口（见 3.6） |
| 明文 HTTP | 必须由 Caddy / Nginx 等反向代理终止 TLS |
| `JWT_SECRET` 无轮换机制 | 更换密钥会使全部 token 失效，用户需重新登录 |
| 时区 | 容器默认 UTC，接口 `created_at` 是 `...Z`；本机开发可能是 `+08:00`，对比时注意 |

> 本小节的 `go build` / `go run` 是**本机二进制模拟生产**；正式容器部署已提供多阶段 `Dockerfile`（`api`/`relay`/`worker`/`mail-worker` 非 root 运行阶段）与 `deploy/compose.*.yml`，流程见 [../deploy/README.md](../deploy/README.md) 与本手册 3.6。日志写 stdout 后由观测栈（Alloy → Loki / Prometheus / Alertmanager）采集与告警，见 [observability.md](observability.md) 与 [roadmap.md](roadmap.md)「日志与可观测链路」。

**上线前检查**

- [ ] `JWT_SECRET` 是随机生成、≥32 字节，且与开发值不同
- [ ] `sslmode` 不是 `disable`
- [ ] 5433/5432 没有对公网暴露
- [ ] 前面有反向代理做 TLS
- [ ] 已按 3.1 备份整库（至少 `users`），备份文件可被 `pg_restore -l` 读取

### 3.2 迁移中断恢复（`CREATE INDEX CONCURRENTLY` 失败）

迭代 3 的 000005 在一个迁移里连续建三个索引，且语句逐条执行、不包事务（见 [database.md](database.md)「迭代 3」）。任意一步失败都会让版本停在 5 且 `dirty=true`，失败的索引以 `indisvalid=false` 残留。

**现象**

```bash
go run ./cmd/migrate -url "$DATABASE_URL" version   # 5 dirty=true
psql "$DATABASE_URL" -c "select c.relname, i.indisvalid from pg_index i join pg_class c on c.oid=i.indexrelid where not i.indisvalid;"
# idx_posts_title_trgm | f
```

坏索引不会报错，也不会被查询使用——优化器直接忽略它，但写入仍会维护它，白占空间和写放大，必须清掉。

**恢复步骤**

```bash
# 1. 删掉失效索引；必须用 CONCURRENTLY，且不能包在事务里
psql "$DATABASE_URL" -c "DROP INDEX CONCURRENTLY idx_posts_title_trgm;"

# 2. 把版本强制标记回 4（先确认库里实际结构：扩展在、坏索引已删）
go run ./cmd/migrate -url "$DATABASE_URL" force 4
# 本地测试库：make migrate-force V=4

# 3. 重新执行
go run ./cmd/migrate -url "$DATABASE_URL" up

# 4. 验收：版本 5、dirty=false、三个索引 indisvalid=true
go run ./cmd/migrate -url "$DATABASE_URL" version
psql "$DATABASE_URL" -c "select c.relname, i.indisvalid from pg_index i join pg_class c on c.oid=i.indexrelid where c.relname in ('idx_posts_title_trgm','idx_posts_hot','idx_comments_post_status_created_id');"
```

> **失败点靠后时**：如果中断发生在第二个或第三个索引，前面已建成的索引仍然存在。直接 `up` 会因 `relation already exists` 再次失败，先把三个索引一起删掉（`DROP INDEX CONCURRENTLY IF EXISTS ...`）再 `force 4` → `up`。三个索引重建成本不高，比逐个判断更稳。

**演练（一条命令）**

```bash
make db-drill
```

`scripts/db-drill.sh` 会自动完成：准备到版本 4 → 造 10 万文章 / 20 万评论（已有数据则跳过）→ 正常迁移并计时 → 打回版本 4 → 用 100ms 语句超时让第一条 `CREATE INDEX CONCURRENTLY` 失败 → 打印 `dirty` 与坏索引 → 按上面的恢复步骤修复 → 验收版本、索引与行数。

- 默认连 `blog_mig005`；换库用 `DRILL_DATABASE_URL='... dbname=blog_drill ...' make db-drill`
- 脚本拒绝 `blog`、`postgres`、`template0/1`，只允许独立演练库
- 手工复现时，迁移只有 0.7s 左右，`pg_cancel_backend` 很难卡准时机；用语句超时才能稳定触发失败

2026-12-04 在 `blog_mig005`（10 万文章 + 20 万评论）实测：

- 超时后：版本 `5 | dirty=true`，`idx_posts_title_trgm | indisvalid=f`，另外两个索引未创建
- 按文档恢复后：版本 `5 | dirty=false`，三个索引全部 `indisvalid=t`，`posts`、`comments` 行数不变
- 单独演示坏索引：`indisvalid=f` 的索引会被 `EXPLAIN` 忽略（走 `Parallel Seq Scan`），`DROP INDEX CONCURRENTLY` 后从 `pg_class` 消失

### 3.3 迭代 4（000007 用户资料）迁移

前置：`make migrate-version` 必须是 `version=6 dirty=false`，且 `files` 表已存在。

**迁移前查大小写重复邮箱**（有结果就停下来先去重）：

```sql
SELECT lower(email), count(*) FROM users GROUP BY 1 HAVING count(*) > 1;
```

去重思路：保留 id 最小的一行，其余改邮箱（`email = email || '.dup' || id`）或删除，确认业务影响后再执行；没有重复时的空结果可以直接开始迁移。

**up 的四个风险点**：

1. `nickname` 回填后立刻 `SET NOT NULL`；存量用户少时无需分批，十万级也能在秒级完成。
2. 角色约束用 `DROP CONSTRAINT IF EXISTS` + `ADD CONSTRAINT`，不要用 `DO $$` 块（拆分会按内部分号切断，见 [database.md](database.md)「迭代 4 示例」）。
3. `users_email_lower_uidx` 用 `CREATE INDEX CONCURRENTLY`；先建新索引、再删旧 `idx_users_email`，唯一性没有空窗。
4. `idx_comments_pending_created_at_id` 同样 `CONCURRENTLY`；20 万 pending 评论实测建索引在秒级。

**`CONCURRENTLY` 中断**：版本会停在 7 且 `dirty=true`，坏索引 `indisvalid=false`。恢复步骤与 3.2 相同，只是版本号换成 6：

```bash
psql "$DATABASE_URL" -c "select c.relname from pg_index i join pg_class c on c.oid=i.indexrelid where not i.indisvalid;"
psql "$DATABASE_URL" -c "DROP INDEX CONCURRENTLY IF EXISTS users_email_lower_uidx;"
psql "$DATABASE_URL" -c "DROP INDEX CONCURRENTLY IF EXISTS idx_comments_pending_created_at_id;"
go run ./cmd/migrate force 6
psql "$DATABASE_URL" -c "DROP INDEX IF EXISTS idx_users_email;"   # 若 up 已经删过则忽略
go run ./cmd/migrate up
go run ./cmd/migrate version   # 7 dirty=false
```

**down 是有损的**：五列删除后昵称、头像绑定、角色、改密时间全部丢失，`avatar_url` 指向的对象不会删除。只在测试库或确认可丢时执行；生产优先向前修复。

### 3.4 迭代 4.5a（000008 通知投递）迁移

前置：`version=7 dirty=false`，`users` 已有资料列。000008 只新建 `notification_deliveries`，不改既有表，没有 `CONCURRENTLY`，风险点是外键校验、唯一索引与 down/up 可重复。

**空库演练**

```bash
psql 'postgres://blog:blog@localhost:5433/postgres?sslmode=disable' \
  -c 'CREATE DATABASE blog_mig008'
export DATABASE_URL='postgres://blog:blog@localhost:5433/blog_mig008?sslmode=disable'

go run ./cmd/migrate up        # 8
psql "$DATABASE_URL" -c '\d notification_deliveries'
go run ./cmd/migrate down 1    # 7，表消失
go run ./cmd/migrate up        # 8，结构恢复
```

**有数据演练**：先 `down 1` 回到 7，造 1 万用户，再 `up`；确认 `users` 行数不变、投递表为空。然后插入 10 万投递行，测 `down 1` / `up` 的耗时与 down 后用户数据是否保留。

2026-12-11 在 `blog_mig008` 实测（`/tmp/migrate008` 预编译二进制，不含构建时间）：

| 场景 | 耗时 | 结果 |
|---|---|---|
| 空库 up | 0.12s（首次）、0.02s（再次） | 版本 8，16 列、5 个索引 |
| 空库 down 1 | 0.02s | 版本 7，表与索引消失 |
| 1 万用户上 up | 0.03s | 用户 10000 → 10000，投递 0 |
| 10 万投递 down 1 | 0.03s | 版本 7，用户仍 10000，投递表消失 |
| 10 万投递后再 up | 0.02s | 版本 8，投递 0，结构一致 |
| `up → down → up` 重复 | 均 0.02–0.03s | 无 already exists，最终 8 dirty=false |

约束抽查：

- 重复 `event_id` 返回 `duplicate key value violates unique constraint "notification_deliveries_event_id_key"`。
- 删除 `users.id=1` 后，其投递行数为 0，`ON DELETE CASCADE` 生效。

**down 有损**：删除整张投递表，待发与历史邮件记录全部丢失；`users`/`posts`/`comments`/`outbox` 不受影响。生产回滚前先确认没有未发送的投递。

### 3.5 迭代 4.5b（000009 邮箱验证）迁移

前置：`make migrate-version` 必须是 `version=8 dirty=false`，且 `notification_deliveries` 表已存在。000009 给 `users` 加 `email_verified_at`（存量回填 `now()`）、新建 `email_verification_tokens` 与四个索引（`token_hash` 唯一、未使用 token 部分唯一、`expires_at`、`(user_id, created_at DESC)`）；不改投递表，没有 `CONCURRENTLY`。

**空库演练**

```bash
psql 'postgres://blog:blog@localhost:5433/postgres?sslmode=disable' \
  -c 'CREATE DATABASE blog_mig009'
export DATABASE_URL='postgres://blog:blog@localhost:5433/blog_mig009?sslmode=disable'

/tmp/migrate009 up        # 9
psql "$DATABASE_URL" -c '\d email_verification_tokens'
/tmp/migrate009 down 1    # 8，token 表与 email_verified_at 消失
/tmp/migrate009 up        # 9，结构恢复
```

**有数据演练**：先 `down 1` 回到 8，造 1 万用户，再 `up`，确认 `users` 行数不变且全部回填为已验证；`down 1` / `up` 重复一次，确认行数与回填结果稳定。

2026-12-11 在 `blog_mig009` 实测（`/tmp/migrate009` 预编译二进制，不含构建时间）：

| 场景 | 耗时 | 结果 |
|---|---|---|
| 空库 up | 0.08s | 版本 9，6 列、3 个索引 |
| 空库 down 1 | 0.03s | 版本 8，token 表与验证列消失 |
| 1 万用户上 up | 0.08s | 用户 10000，`email_verified_at` 回填 10000 |
| 再次 down / up | 0.03s / 0.09s | 用户 10000 不变，回填后仍 10000 |

约束抽查：

- 同一用户插入第二条未使用 token → `duplicate key ... "email_verification_tokens_user_unused_uidx"`。
- 不同用户复用同一 `token_hash` → `duplicate key ... "email_verification_tokens_token_hash_key"`。
- 删除用户后其 token 行数为 0，`ON DELETE CASCADE` 生效。

**token 表清理**（清理不在本 change 实现，先手工执行；建议低峰期分批）：

```sql
DELETE FROM email_verification_tokens
WHERE expires_at < now() - interval '7 days';
```

**回滚（有损）**：先停新 API，再 `down 1`。所有未使用 token 与验证状态丢失；重新 `up` 时 000009 会把当时存在的用户再次回填为已验证，不会因回滚锁死全员。若手工改库导致大量用户 `email_verified_at` 为空，可在确认业务影响后执行：

```sql
UPDATE users SET email_verified_at = now() WHERE email_verified_at IS NULL;
```

### 3.6 发布与回滚

本节是 VPS + Docker Compose 的发布与回滚约束；真实升级/回滚演练证据见 [drills/2026-12-14-release-upgrade-rollback.md](drills/2026-12-14-release-upgrade-rollback.md)。`deploy/scripts/deploy.sh prod|staging` 已按以下顺序自动化执行，手工发布按同样顺序操作。

**固定顺序**：备份 → 校验备份可恢复 → 检查迁移版本非 `dirty` → 用新镜像执行 expand 迁移 → 拉取/启动新镜像 → 健康检查与冒烟。备份或迁移失败必须停在启动新镜像之前；迁移失败时 `deploy.sh` 会恢复旧 `IMAGE_TAG`，旧 `api` 未被重启。

```bash
cd /opt/blog/prod

# 1) 备份（脚本自动做非空 + pg_restore -l + sha256）
out="$(./scripts/backup.sh /opt/blog/prod)"
(cd /opt/blog/backups/prod && sha256sum -c "$(basename "$out").sha256")

# 2) 检查迁移状态：必须 dirty=false；dirty=true 立即停止，按 3.2 人工处理
docker compose --profile tools -f compose.base.yml -f compose.prod.yml run --rm migrate version

# 3) 执行迁移（使用 .env 中的新 IMAGE_TAG；prod 脚本同时带 --profile full --profile observability）
docker compose --profile tools --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml run --rm migrate up

# 4) 拉取并启动新版本
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile full --profile observability pull
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile full --profile observability up -d

# 5) 健康检查与冒烟；/healthz 只证明 DB 可连，还要请求本次新增接口
curl -fsS http://127.0.0.1:8080/healthz
```

staging 命令把 `compose.prod.yml` 换成 `compose.staging.yml`，**不加** `--profile full`。

**备份恢复验证**：每次重要发布前或定期，在独立库恢复一次，不要覆盖生产库：

```bash
# 在 db 容器内建独立恢复库，恢复后核对迁移版本与关键表行数，再 DROP
c=(docker compose --env-file .env --env-file runtime.env -f compose.base.yml -f compose.prod.yml)
"${c[@]}" exec -T db sh -c 'createdb -U "$POSTGRES_USER" blog_restore'
"${c[@]}" exec -T db sh -c 'pg_restore -U "$POSTGRES_USER" -d blog_restore --no-owner --no-privileges --exit-on-error' < "$out"
"${c[@]}" exec -T db sh -c 'psql -U "$POSTGRES_USER" -d blog_restore -Atc "select version,dirty from schema_migrations;"'
"${c[@]}" exec -T db sh -c 'dropdb -U "$POSTGRES_USER" blog_restore'
```

**向前兼容（expand）迁移**：同一发布窗口内，新迁移必须让上一版镜像还能运行：优先新增表、可空列、带默认值列或新索引，不在同一发布中删除列/表或改变旧代码依赖的语义。破坏性变更拆成多次发布（expand → 数据迁移 → contract）。以 `000010_tags` 为例：只新增 `tags`、`post_tags` 与 `idx_post_tags_tag_id`，旧镜像在 schema 10 上登录、列表、创建文章仍正常，仅标签新路由返回 404；回滚窗口内不执行 `migrate down`。

**回滚（首选：切回旧镜像，保留新 schema）**：

```bash
cd /opt/blog/prod
# 把 .env 的 IMAGE_TAG 改回上一个版本后，仅重建/重启 api：
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile full --profile observability \
  up -d --no-deps api
curl -fsS http://127.0.0.1:8080/healthz
```

要点：

- 回滚**只切 `IMAGE_TAG` + `up -d --no-deps api`，不执行任何迁移**；schema 保留在新版本，新表数据（如标签与 `post_tags`）保留，再切回新镜像后仍可查到。
- 禁止用旧镜像运行 `migrate up/down`。`deploy.sh` 健康检查失败（45 次 × 2 秒，约 90 秒）时自动恢复旧 `IMAGE_TAG` 并只重启 `api`，同样保留新 schema。
- 回滚后按旧版本能力验收核心接口；新增接口在旧镜像上 404 属预期。当前没有 `/readyz`，且 `/healthz` 不检查表结构，发布冒烟必须覆盖新增业务接口。

**`migrate down` 仅作最后手段**：只有当 schema 本身必须回退、已停止写入并已备份时，才由运维人工执行，且必须明确数据损失：

- `000009` down（有损）：删除 `email_verification_tokens` 与 `users.email_verified_at`，所有验证状态和未使用 token 丢失；
- `000010` down（有损）：删除 `post_tags` 与 `tags`，所有标签与文章标签关联丢失（`posts` 保留）。

若数据不能丢，应停写后用 3.1 的整库备份恢复并重新启动上一版镜像，而不是执行 down。

### 3.7 目标态（迭代 1 起逐步落地）

| 项 | 目标 | 状态 |
|---|---|---|
| 镜像 | 多阶段 Dockerfile，builder 编译 → 运行镜像非 root | 已实现：根 `Dockerfile` 的 `api`/`relay`/`worker`/`mail-worker` 阶段，均以 `USER nobody` 运行 |
| 容器编排 | compose 增加 `app` 服务，`depends_on: db healthy`，`docker compose logs -f app` | 已实现：`deploy/compose.base.yml` + `compose.prod/staging.yml`，`deploy.sh` 发布；根 `docker-compose.yml` 仍只起依赖 |
| 迁移 | golang-migrate 独立步骤：备份 → migrate up → 启 app；不再用 AutoMigrate | 迭代 1 已实现（`make migrate-*` / `cmd/migrate`），当前版本 10 |
| 探针 | `/healthz` 含 2 秒 DB ping（迭代 1，已实现）；`/readyz` 拆分 | `/healthz` 已实现；`/readyz` 尚未实现（当前返回 404），发布冒烟不依赖它 |
| 关闭 | `signal.NotifyContext` + `http.Server.Shutdown`，在途请求上限 35s | 已实现：tasks 8.1 / 7.3（四个 HTTP 超时、`WriteTimeout` 45s、Shutdown 35s，先关 DB 后退出） |
| 可观测 | Request-ID、结构化日志、指标、日志采集与告警 | 已实现：Prometheus `9091/metrics`、Alloy → Loki → Grafana、Alertmanager 告警（见 [observability.md](observability.md)） |
| 密钥 | 来自平台 Secret，不进镜像、不进仓库 | `runtime.env` 0600 注入，仓库只留 example |

这部分设计与理由见 [architecture.md](architecture.md) 第 3 节。

## 四、环境对照与常见问题

### 4.1 三种环境对照

| 项 | 开发 | 测试 | 生产 |
|---|---|---|---|
| 应用运行 | 宿主机 `go run .` / `air` | 宿主机 `go test` | 二进制 / 容器（目标态） |
| 数据库 | 容器 `localhost:5433/blog` | 容器 `localhost:5433/blog_test` | 托管 PG，`DATABASE_URL` 注入 |
| 配置来源 | `config.dev.yaml` | `TEST_DATABASE_URL` | `config.prod.yaml` + 环境变量 |
| 密钥 | yaml 里的开发值 | 测试代码里的 `test-secret` | `JWT_SECRET`（Secret） |
| 日志 | slog text/info，stdout | 测试输出，`-v` 才详细 | slog json/warn，stdout 由平台采集 |
| 迁移 | `make migrate-up`（独立步骤） | 测试 helper 内 `migrations.Up` | 独立迁移步骤：备份 → migrate up → 启 app |
| 探针 | `/healthz` | 测试内直接调用 handler | `/healthz`（`/readyz` 未实现） |
| TLS | 无 | 无 | 反向代理终止 |

> 容器部署形态已实现：根 `Dockerfile` 提供 `api`/`relay`/`worker`/`mail-worker` 运行阶段，`deploy/compose.*.yml` + `deploy/scripts/deploy.sh` 负责 VPS 编排与发布；仓库根 `docker-compose.yml` 仍只用于本地起依赖。

### 4.2 常见问题

| 现象 | 原因 | 解法 |
|---|---|---|
| `Cannot connect to the Docker daemon` | colima 没启动 | `colima start` |
| `port is already allocated` / 5433 冲突 | 端口被占 | `lsof -iTCP:5433 -sTCP:LISTEN` 查占用 |
| `bind: address already in use`（8080） | 旧的 `go run`/`air` 还在 | 杀掉旧进程再启动 |
| `load config: jwt_secret 不能为空` | `CONFIG_ENV=prod` 但没给 `JWT_SECRET` | 注入随机值：`export JWT_SECRET="$(openssl rand -base64 32)"` |
| 生产密钥太短 | 代码只拒绝开发默认值，不校验长度 | 启动前自行确认 ≥32 字节；长度校验留待后续迭代 |
| `连接数据库失败` | `DATABASE_URL` 空或地址/密码错 | 检查连接串；本地确认 db 是 healthy |
| `open config/config.*.yaml: no such file` | 不在项目根目录运行 | `cd` 回项目根目录，或把 `config/` 放二进制旁 |
| 接口返回 404（`/healthz`） | 运行的是迭代 1 之前的旧二进制，或路由未注册 | 重新构建并启动；迭代 1 起应返回 200 |
| 测试全是 SKIP | 没设 `TEST_DATABASE_URL` | 按 2.2 的命令带上前缀 |
| 测试报 409 用户名已存在 | 上次数据没清 / 没设测试库指向 | 确认 DSN 是 `blog_test`，或手动 TRUNCATE |
| 改了代码行为没变 | 没重启，或 `go run` 不会热重载 | 用 `air`，或手动重启 |
| `created_at` 时区看起来不对 | 容器 UTC vs 本机 +08:00 | 对比时统一按 UTC 理解 |
| outbox 积压持续增长 | relay 没起，或 Kafka 不可达 | 看 relay 日志与 `outbox.last_error`；`docker ps` 确认 `kafka-lab`，检查 topic |
| 转码任务一直 `processing` | worker 崩溃，没回写状态 | 等 relay 的分钟级 stale 回收（阈值 35m）；查 `locked_at`、`error_code` |
| relay 启动报 `kafka_brokers 不能为空` | 配置未加载 / 环境变量覆盖 | 在项目根目录运行；`printenv KAFKA_BROKERS` 看是否被清空 |

## 告警处置

本章覆盖观测栈（`--profile observability`）产生的 13 条 Prometheus 告警（API 3 条 + worker/Kafka/邮件链路 10 条）与 2 条 Loki 日志告警。规则文件在 `deploy/observability/alerts.yml`（本地 dev 为 `alerts.dev.yml`，仅缩短 `for` 时长，阈值一致）与 `deploy/observability/loki-rules/rules.yml`，annotation 的 `runbook_url` 指向本小节的具体锚点。告警统一由 Alertmanager 按 `alertname` 分组发邮件，恢复后补发 resolved 邮件。

### worker / Kafka / 邮件链路通用排查

三个后台 worker 使用统一逻辑服务名：`relay`（根 compose 服务 `outbox-relay`，deploy 服务 `relay`）、`transcode-worker`（根服务 `transcode-worker`，deploy 服务 `worker`）、`mail-worker`（根与 deploy 均同名）。Prometheus 抓取任务已为每个目标注入 `service` 标签；Loki 的 `service` 来自容器 `blog_logs=<service>` 标签；指标端口只在容器内 `:9091`，**没有宿主端口**，本地验证看 Prometheus/Grafana 或容器网络。

```bash
# 1) Prometheus 目标是否 up（只看 worker）
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=up{service=~"relay|transcode-worker|mail-worker"}'
# 2) 心跳 / 采样新鲜度 / 积压与 lag 当前值
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=time() - worker_heartbeat_timestamp_seconds'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=time() - worker_backlog_sample_timestamp_seconds'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query={__name__=~"outbox_.*|mail_deliveries_.*|transcode_jobs_.*"}'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (consumergroup, topic) (kafka_consumergroup_lag)'
# 3) Loki 查某个 worker 最近日志（把 <service> 换成 relay / transcode-worker / mail-worker）
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range   --data-urlencode 'query={service="<service>"} | json' --data-urlencode 'limit=50'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range   --data-urlencode 'query={service="<service>"} | json | level=~"WARN|ERROR"' --data-urlencode 'limit=50'
# 4) 容器状态 / 日志（本地根 compose 示例；deploy 用对应服务名与 compose 文件）
docker compose ps outbox-relay transcode-worker mail-worker
docker compose logs --tail=100 outbox-relay transcode-worker mail-worker
```
- 本地根 compose 容器名：`blog-outbox-relay`、`blog-transcode-worker`、`blog-mail-worker`；Loki 可按 `{service="relay"}`、`{service="transcode-worker"}`、`{service="mail-worker"}` 过滤。
- 只读查库（本地示例）：
```bash
# outbox
docker exec blog-db psql -U blog -d blog -c "SELECT count(*) FILTER (WHERE published_at IS NULL) AS pending,
        count(*) FILTER (WHERE published_at IS NULL AND available_at <= now()) AS due,
        COALESCE(max(EXTRACT(EPOCH FROM (now() - available_at))) FILTER (WHERE published_at IS NULL AND available_at <= now()), 0)::bigint AS oldest_due_age_s,
        COALESCE(max(attempts) FILTER (WHERE published_at IS NULL), 0) AS max_attempts
   FROM outbox;"
# mail deliveries
docker exec blog-db psql -U blog -d blog -c "SELECT status, count(*) FROM notification_deliveries GROUP BY status ORDER BY status;"
# transcode jobs
docker exec blog-db psql -U blog -d blog -c "SELECT status, count(*) FROM video_transcodes GROUP BY status ORDER BY status;"
```
- 修复后验收：对应 Prometheus 指标恢复、`up=1`、相关告警从 `/api/v2/alerts` 消失并收到 resolved；不要通过关闭告警或放宽阈值掩盖故障。

### WorkerDown

- **含义**：`up{service=~"relay|transcode-worker|mail-worker"} == 0` 持续 1 分钟（本地 dev 10 秒）；级别 critical。`WorkerDown` 会按相同 `service` 抑制该服务的 `WorkerHeartbeatStale`、`WorkerBacklogSampleStale` 与积压告警通知，但被抑制告警仍可在 Alertmanager API 查到；`KafkaConsumerLagHigh`/`KafkaExporterDown` 不被抑制。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=up{service=~"relay|transcode-worker|mail-worker"}'
docker ps -a --filter label=blog_logs --format 'table {{.Names}}	{{.Status}}	{{.Label "blog_logs"}}'
# 本地示例；deploy 替换为 compose 文件与 relay/worker/mail-worker 服务名
docker compose ps outbox-relay transcode-worker mail-worker
docker compose logs --tail=100 mail-worker 2>&1 | grep -Ei 'error|fatal|panic|listen'
# 检查指标配置与容器内监听（分别进入对应 worker 容器，或看 compose 环境）
docker compose exec -T mail-worker printenv METRICS_BIND LOG_FORMAT LOG_LEVEL
```

- **常见原因与恢复**：进程崩溃/OOM/配置错误启动失败；`METRICS_BIND` 不是 `0.0.0.0:9091` 或 `METRICS_ENABLED=false`；容器未加入 `observability` 网络；Prometheus 目标写错/服务名映射错（根 `outbox-relay`/`transcode-worker`，deploy `relay`/`worker`）；`blog_logs` 标签缺失导致日志也查不到。查看退出码与日志修复配置/依赖后重启对应 worker：本地 `docker compose up -d outbox-relay transcode-worker mail-worker`，deploy 用 `deploy/scripts/deploy.sh` 或 `docker compose ... up -d relay worker mail-worker`。验收：`up{service="<service>"}=1`、`/metrics` 有 `worker_*` 指标、worker 日志重新出现 heartbeat，告警 resolved；若同时出现 `KafkaConsumerLagHigh`，按该告警继续确认消费恢复。

### WorkerHeartbeatStale

- **含义**：`time() - worker_heartbeat_timestamp_seconds > 90` 持续 1 分钟（本地 dev 10 秒）；级别 warning。表示进程可能卡住或指标抓取不到新值；若 `WorkerDown` 同时触发，通知会被抑制但告警本身仍可见。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=time() - worker_heartbeat_timestamp_seconds'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range   --data-urlencode 'query={service="<service>"} |= "heartbeat"' --data-urlencode 'limit=10'
docker compose logs --tail=100 <worker-service> 2>&1 | tail -50
docker stats --no-stream                                    # CPU/内存是否卡死或 OOM 前兆
```

- **常见原因与恢复**：worker 主循环阻塞、进程挂起、时钟/抓取异常、`METRICS_ENABLED=false` 或网络中断。先确认 `up` 与 `LOG_LEVEL=info`；若容器仍在但心跳不更新，检查卡住阶段（DB/Kafka/SMTP/R2/ffmpeg），恢复依赖或重启 worker；若 `WorkerDown` 触发先按上一节恢复进程。验收：心跳时间戳持续更新（`time() - ... < 90`）、Loki 每 5 分钟有 `heartbeat`，告警 resolved。

### WorkerBacklogSampleStale

- **含义**：`time() - worker_backlog_sample_timestamp_seconds > 90` 持续 2 分钟（本地 dev 20 秒）；级别 warning。采样器每 15 秒用 2 秒超时查一次数据库，失败时业务 gauge 置 NaN、错误计数增加且不更新时间戳。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=time() - worker_backlog_sample_timestamp_seconds'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=worker_backlog_sample_errors_total'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range   --data-urlencode 'query={service="<service>"} | json' --data-urlencode 'limit=50'
# 查数据库连通与慢查询/锁（只读）
docker compose ps db
docker exec blog-db psql -U blog -d blog -c 'SELECT 1;'
docker exec blog-db psql -U blog -d blog -c "SELECT pid, state, wait_event_type, wait_event, now()-query_start AS age FROM pg_stat_activity WHERE datname='blog' ORDER BY age DESC NULLS LAST LIMIT 10;"
```

- **常见原因与恢复**：数据库不可达/超时、连接池耗尽、锁等待、采样 SQL 回归或 worker 容器停止（此时通常伴随 `WorkerDown`）。先解决数据库/连接问题并重启 worker（若采样循环卡住）；不要通过放宽 scrape 超时或删采样器绕过。验收：采样时间戳恢复更新、`worker_backlog_sample_errors_total` 不再增长、积压 gauge 非 NaN，告警 resolved。

### OutboxBacklogStuck

- **含义**：`outbox_due_count > 100` 或 `outbox_oldest_due_age_seconds > 60` 持续 5 分钟（本地 dev 20 秒）；级别 warning，`service="relay"`。表示到期待发布 outbox 行堆积或最老到期行等待过久。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query={__name__=~"outbox_.*"}'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (service, stage) (rate(worker_loop_errors_total{service="relay"}[5m]))'
# 只读查库：积压与最近失败（不要打印完整 payload）
docker exec blog-db psql -U blog -d blog -c "SELECT count(*) FILTER (WHERE published_at IS NULL AND available_at <= now()) AS due,
        COALESCE(max(attempts) FILTER (WHERE published_at IS NULL), 0) AS max_attempts
   FROM outbox;"
docker compose logs --tail=100 outbox-relay 2>&1 | grep -Ei 'outbox|publish|error|warn'
# Kafka 连通性（看到 broker 状态即可）
docker compose ps kafka
```

- **常见原因与恢复**：relay 进程停止（先看 `WorkerDown`）、Kafka broker/topic 不可用导致发布失败（`worker_loop_errors_total{stage="publish"}` 增长）、DB 慢或大批量业务突发。确认 Kafka `kafka:9092` 可达与 topic 存在，修复 relay/Kafka 依赖；业务突发则观察处理速率与 `outbox_due_count` 回落，勿直接删 outbox 行。验收：`outbox_due_count`、`outbox_oldest_due_age_seconds` 回落到阈值以下，relay 日志出现 `worker_processed_total{outcome="success"}` 增长，告警 resolved。

### MailDeliveryBacklogStuck

- **含义**：`mail_deliveries_due_count > 100` 或 `mail_deliveries_oldest_due_age_seconds > 120` 持续 5 分钟（本地 dev 20 秒）；级别 warning，`service="mail-worker"`。注意 `pending_count` 含退避未到期，`due_count` 才代表当前可投递却未被领取/发送的积压。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query={__name__=~"mail_deliveries_.*"}'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (service, stage) (rate(worker_loop_errors_total{service="mail-worker"}[5m]))'
docker exec blog-db psql -U blog -d blog -c "SELECT status, count(*) AS n,
        count(*) FILTER (WHERE status='pending' AND next_run_at <= now()) AS due,
        count(*) FILTER (WHERE status='processing' AND locked_at < now() - interval '10 minutes') AS stale
   FROM notification_deliveries GROUP BY status ORDER BY status;"
docker compose logs --tail=100 mail-worker 2>&1 | grep -Ei 'mail|send|smtp|error|retry|dlq'
```

- **常见原因与恢复**：mail-worker 停止（见 `WorkerDown`）、SMTP/Mailpit 不可用（`stage="send"` 错误、重试退避使 pending 增长但非 due）、数据库或 claim 慢、批量通知突发。检查 `mail-worker` 是否在消费 `notification.email` 与 SMTP 连通；SMTP 故障先恢复 SMTP，退避到期后 worker 会继续发送；如存在 stale processing，等待 janitor 回收或按 1.12 排查。验收：`mail_deliveries_due_count`、`oldest_due_age_seconds` 回落，成功计数增加且日志无敏感邮箱/token，告警 resolved。

### TranscodeBacklogStuck

- **含义**：`transcode_jobs_due_count > 20` 或 `transcode_jobs_oldest_due_age_seconds > 600` 持续 10 分钟（本地 dev 20 秒）；级别 warning，`service="transcode-worker"`。转码单任务耗时长，阈值与持续时间比 mail/outbox 更宽。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query={__name__=~"transcode_jobs_.*"}'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (service, stage) (rate(worker_loop_errors_total{service="transcode-worker"}[5m]))'
docker exec blog-db psql -U blog -d blog -c "SELECT status, count(*) AS n,
        count(*) FILTER (WHERE status='queued' AND next_run_at <= now()) AS due,
        count(*) FILTER (WHERE status='processing' AND locked_at < now() - interval '35 minutes') AS stale
   FROM video_transcodes GROUP BY status ORDER BY status;"
docker compose logs --tail=100 transcode-worker 2>&1 | grep -Ei 'transcode|ffmpeg|r2|error|retry|dlq'
docker compose ps outbox-relay transcode-worker kafka
```

- **常见原因与恢复**：transcode-worker 停止/卡在 ffmpeg、R2 不可用、relay 未运行导致 outbox 未投递、并发任务多或大文件集中。检查 `transcode-worker` `up`、Kafka 消费与 relay 状态，确认 R2 凭据/网络；崩溃后 stale 由 relay 回收（阈值 35 分钟），必要时按 1.11 对卡住任务做只读定位。验收：due/queued/processing 回落、`transcode_jobs_oldest_due_age_seconds` 下降、成功处理日志出现，告警 resolved。

### KafkaConsumerLagHigh

- **含义**：`transcode-workers` 或 `mail-workers` 在对应 topic（业务 topic/DLQ）按 topic 聚合的 `kafka_consumergroup_lag` 超过 1000 持续 5 分钟（本地 dev 20 秒）；级别 warning。该告警不受 `WorkerDown` 抑制，worker 宕机时仍应可见。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (consumergroup, topic, partition) (kafka_consumergroup_lag)'
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (service) (rate(worker_processed_total[5m]))'
# 看 topic/分区与消费组（容器内 kafka 工具只读查询）
docker compose exec -T kafka /opt/kafka/bin/kafka-consumer-groups.sh   --bootstrap-server kafka:9092 --describe --group mail-workers
# 对应 worker 是否存活/心跳与日志
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=up{service=~"transcode-worker|mail-worker"}'
docker compose logs --tail=100 mail-worker 2>&1 | tail -50
```

- **常见原因与恢复**：consumer 停止/反复重启、处理速度低于生产（SMTP 慢、ffmpeg 慢）、分区倾斜/单分区热点、上游突发消息。先看对应 worker `up`/心跳/成功速率与错误日志；worker 宕机先恢复进程，处理慢则定位外部依赖或扩容 worker（并观察 lag 增长趋势）。验收：按 group/topic/partition 的 lag 回落到阈值以下且持续下降，消息处理成功计数增长，告警 resolved；不要删除消费组 offset 来“清零”lag。
- **已知限制**：`kafka_exporter` 对消费组尚未提交 offset 的分区返回 `-1`（不参与 `> 1000` 的聚合判断）。全新消费组或新增分区首次上线时，如果 worker 还没消费/提交过该分区，lag 告警可能漏报；此时用 `kafka-consumer-groups.sh --describe` 对比各分区 `LOG-END-OFFSET` 与 `CURRENT-OFFSET`，先让对应 worker 实际消费并提交一次 offset，再依赖 lag 聚合告警。

### KafkaExporterDown

- **含义**：Prometheus 抓取 `kafka-exporter:9308` 失败（`up{job="kafka-exporter"} == 0`）持续 1 分钟（本地 dev 10 秒）；级别 critical。exporter 是独立观测容器，无宿主端口，只加入 `observability` 与包含方补的 broker 网络（根 `default`/deploy `internal`）。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query=up{job="kafka-exporter"}'
docker compose ps kafka-exporter kafka
docker compose logs --tail=100 kafka-exporter 2>&1 | tail -50
docker compose logs --tail=100 kafka 2>&1 | tail -50
# 本地容器内可验证 exporter 指标（无需宿主端口）
docker compose exec -T prometheus wget -q -O - http://kafka-exporter:9308/metrics | head
```

- **常见原因与恢复**：exporter 容器退出/健康检查失败、Kafka broker 不健康或网络不通（根 compose 忘了 `default`，deploy 忘了 `internal`，或 Kafka 被错误加入/移出网络）、镜像参数/过滤配置错误。检查 compose 解析后的网络成员，确认 Kafka healthy 后重启 exporter：`docker compose up -d kafka-exporter`；deploy 使用相同 compose 文件与 profile。验收：`up{job="kafka-exporter"}=1`、`/metrics` 有 `kafka_consumergroup_lag*` 指标、告警 resolved，且日志不含凭据/消息体。

### WorkerDlqAdded

- **含义**：最近 10 分钟 `increase(worker_processed_total{outcome="dlq"}[10m]) > 0` 立即触发（不配置 `for`）；级别 warning。表示有任务/投递进入 DLQ 或不可重试终态失败（transcode/mail 的 `dlq` 与 `failed` 区分见指标映射）。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (service) (increase(worker_processed_total{outcome="dlq"}[10m]))'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range   --data-urlencode 'query={service=~"relay|transcode-worker|mail-worker"} | json | outcome=~"dlq|failed"'   --data-urlencode 'limit=50'
# 只读查终态记录（表与状态字段以现有 schema 为准）
docker exec blog-db psql -U blog -d blog -c "SELECT status, count(*) FROM notification_deliveries GROUP BY status;"
docker exec blog-db psql -U blog -d blog -c "SELECT status, count(*) FROM video_transcodes GROUP BY status;"
```

- **常见原因与恢复**：SMTP 持续失败达到最大尝试、消息格式非法、转码不可重试失败或达到上限、R2/ffmpeg 故障。结合日志 `event`/`outcome`/`attempt`/`stage` 与对象 ID（如 `delivery_id`、`job_id`）定位；日志中的原因已脱敏，不要粘贴原始 payload/邮箱/token。修复根因后按现有手册 1.11/1.12 的只读核查与重新投递方式人工补发/重试（不要批量清空 DLQ 或伪造成功）。验收：10 分钟窗口内无新增 dlq 增长，告警在窗口滑过后 resolved。

### WorkerLoopErrors

- **含义**：按 `service` 与 `stage` 聚合的 `increase(worker_loop_errors_total[5m]) > 10` 持续 5 分钟（本地 dev 20 秒）；级别 warning。stage 仅允许固定白名单：`poll`、`parse`、`claim`、`process`、`send`、`publish`、`db`、`mark`、`commit`、`recover`、`cleanup`。
- **排查**：

```bash
curl -sG http://127.0.0.1:9090/api/v1/query   --data-urlencode 'query=sum by (service, stage) (increase(worker_loop_errors_total[5m]))'
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range   --data-urlencode 'query={service="<service>"} | json | level="ERROR"' --data-urlencode 'limit=50'
# 按 stage 对照：db/recover/cleanup -> 数据库或恢复循环；send -> SMTP；
# publish -> Kafka；process -> 渲染/转码；mark/commit -> 持久化
docker compose logs --tail=200 <worker-service> 2>&1 | grep -Ei 'error|stage|fail'
docker compose ps db kafka mailpit
```

- **常见原因与恢复**：数据库抖动/连接池耗尽（db/mark/commit）、Kafka 不可达（poll/publish）、SMTP 故障（send）、渲染/ffmpeg/R2 失败（process）、janitor 恢复/清理异常（recover/cleanup）、坏消息格式（parse）。按 `service` 与 `stage` 定位到依赖后恢复依赖或修复配置/坏消息来源；进程卡死时重启 worker。验收：5 分钟内增量回落且不再持续增长、worker 正常处理成功计数恢复，告警 resolved；不要在消息中记录完整错误文本或敏感数据。


### 通用前提与入口

- **`LOG_LEVEL=info` 是日志告警前提**：应用每 5 分钟输出一条 INFO 级 `msg="heartbeat"`。启用观测栈的环境必须设 `LOG_LEVEL=info`；若设成 `warn`，心跳被过滤，`ApiLogSilence` 会误报。
- **日志只写 stdout**：api 不落日志文件；Loki 日志标签为 `service="api"`，Alloy 通过 `blog_logs=api` 标签采集容器 stdout/stderr。
- **常用排查地址**（全部只绑 `127.0.0.1`）：Alertmanager `http://127.0.0.1:9093/api/v2/alerts`；Prometheus `http://127.0.0.1:9090`；Loki `http://127.0.0.1:3100`（规则接口 `http://127.0.0.1:3100/prometheus/api/v1/rules`）；Grafana `http://127.0.0.1:3000`；本地 Mailpit 收件 `http://127.0.0.1:8025/api/v1/messages`。
- **本地/生产命令**：本地用根 compose（Linux 与 macOS Colima 均默认挂载 `/var/run/docker.sock`）；生产在 `/opt/blog/prod` 用 `docker compose --env-file .env --env-file runtime.env -f compose.base.yml -f compose.prod.yml --profile observability ...`。启动顺序、端口和配置校验见 [observability.md](observability.md) 与 [deploy/README.md](../deploy/README.md)。
- **恢复确认**：处理后等待规则恢复（Prometheus `for` 到期 / Loki 下一轮评估），确认 `/api/v2/alerts` 中对应告警消失或进入 resolved，并收到 resolved 邮件；若 `ApiDown` 正在触发，它会抑制同服务的 `ApiHigh5xxRatio` 与 `ApiPanic`，待 `ApiDown` 恢复后其余告警才会重新通知。

### ApiHigh5xxRatio

- **含义**：5 分钟窗口内 5xx 响应比例 > 5%，且总请求速率 > 0.1 req/s，持续 5 分钟（本地 dev 10 秒）；级别 critical，`service="api"`。最小请求速率用于避免低流量误报。
- **排查**：

```bash
# 指标按状态码/路由拆解（Prometheus）
curl -sG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query=sum by (status,route) (rate(http_requests_total{status=~"5.."}[5m]))'
curl -sG http://127.0.0.1:9090/api/v1/query --data-urlencode 'query=sum by (route) (rate(http_requests_total[5m]))'
# 查最近 5xx 日志（Loki）
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service="api"} | json | status >= 500' --data-urlencode 'limit=50'
# 本地或生产看 api 日志/健康
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/healthz
```

- **常见原因与恢复**：最近发布引入回归时按 `deploy/README.md` 回滚 `IMAGE_TAG`（schema 向前兼容，优先切回旧镜像）；依赖（数据库/Redis/R2）故障时先恢复依赖；确认 5xx 来自业务异常或 panic 时保留日志与 request id（访问日志只记 path，不记 query）。处理后在 Prometheus 看 5xx 比例回落并收到 resolved。

### ApiDown

- **含义**：Prometheus 抓取任务 `blog-api`（`api:9091/metrics`）失败，`up{job="blog-api"} == 0` 持续 1 分钟（本地 dev 10 秒）；级别 critical。它触发时会抑制同服务的 `ApiHigh5xxRatio` 与 `ApiPanic`。
- **排查**：

```bash
curl -s http://127.0.0.1:9090/api/v1/targets
curl -s -o /dev/null -w 'healthz=%{http_code}\n' http://127.0.0.1:8081/healthz   # 生产为 8080
curl -s http://127.0.0.1:9091/metrics | head
# 容器/进程是否在运行、日志是否崩溃退出
docker ps -a --filter label=blog_logs=api
docker logs --tail=100 <api-container> 2>&1 | grep -Ei 'error|panic|fatal'
```

- **常见原因与恢复**：api 进程崩溃/被 OOM kill/配置错误启动失败、端口未监听、观测网络或 Prometheus 抓取地址错误。查看容器退出码与最近日志；确认 `METRICS_ENABLED=true`、`METRICS_BIND=0.0.0.0:9091` 且 api 在 `observability` 网络；修复配置或回滚镜像后确认 `/healthz` 200、Prometheus target 变 `up`，等待 resolved。若仅 `api:9091` 不可达而主端口正常，检查指标开关与端口绑定（不要把 9091 误发布给宿主）。

### AccessLogDropped

- **含义**：`increase(access_log_dropped_total[5m]) > 0` 持续 1 分钟（本地 dev 10 秒）；级别 warning。访问日志异步队列满，丢弃了日志条目；指标计数器在抓取时反映累计丢弃数。
- **排查**：

```bash
curl -s http://127.0.0.1:9091/metrics | grep -E 'access_log_dropped_total|http_inflight_requests'
# 看队列丢弃上报日志（应用每 5 秒上报一次）
docker logs --tail=200 <api-container> 2>&1 | grep -i 'dropped\|log queue'
# 宿主磁盘/CPU/IO 是否饱和（Loki 或本地磁盘慢会反压日志消费）
df -h; docker stats --no-stream
```

- **常见原因与恢复**：瞬时高并发或磁盘/CPU 饱和导致 stdout 消费慢；`LOG_QUEUE_SIZE` 配置过小。确认丢弃量是否继续增长：短期可通过降低流量/释放磁盘/CPU 或重启 api 恢复队列；不要为了不丢日志盲目把队列设得无限大，需结合内存评估。观察 `access_log_dropped_total` 不再增长，等待 resolved。日志丢失量可从指标差值估算，重要错误仍看 Loki 现有日志。

### ApiPanic

- **含义**：Loki 最近 1 分钟在 `{service="api"}` 日志中匹配到 `"panic recovered"`（只匹配 Recovery 中间件输出的短语，避免用户内容里的普通 panic 词误报）；级别 critical。
- **排查**：

```bash
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service="api"} |= "panic recovered"' --data-urlencode 'limit=20'
# 同 request_id 的上下文日志（从 panic 行取 request id）
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query={service="api"} |= "<request_id>"' --data-urlencode 'limit=50'
curl -s http://127.0.0.1:9090/api/v1/targets
```

- **常见原因与恢复**：Recovery 已把 panic 转成 500 响应，进程通常仍存活；按堆栈定位触发路由/请求输入，必要时先回滚最近发布。排查期间不要重启清掉日志上下文；确认无新增 panic 日志、`http_requests_total{status="500"}` 回落，等待 resolved。若与 `ApiDown` 同时出现，先按 `ApiDown` 恢复进程。

### ApiLogSilence

- **含义**：Loki 最近 10 分钟内没有收到 `{service="api"} |= "heartbeat"` 日志（`absent_over_time(...[10m])`）；级别 critical，表示进程或日志采集链路断流。心跳每 5 分钟一条，10 分钟无心跳容错一次漏采。
- **排查**：

```bash
# 1) 确认应用配置是 LOG_LEVEL=info（warn 会过滤 heartbeat）
docker exec <api-container> printenv LOG_LEVEL 2>/dev/null || true
# 本地直接看容器日志是否有 heartbeat
docker logs --since=15m <api-container> 2>&1 | grep 'heartbeat'
# 2) 确认 api 存活与 Prometheus 抓取是否正常
curl -s http://127.0.0.1:9090/api/v1/targets
docker ps --filter label=blog_logs=api
# 3) 确认 Alloy/Loki 链路
docker logs --tail=100 <alloy-container> 2>&1
curl -s http://127.0.0.1:3100/ready
curl -sG http://127.0.0.1:3100/loki/api/v1/query_range \
  --data-urlencode 'query=count_over_time({service="api"} |= "heartbeat" [15m])'
```

- **常见原因与恢复**：① `LOG_LEVEL` 被设成 `warn`/`error`（最常见误报）——改为 `info` 并重启 api；② api 已挂（通常同时有 `ApiDown`）——先恢复进程；③ Alloy 未运行/连不上 Docker socket（确认 `/var/run/docker.sock` 在 Alloy 容器内是 socket；Colima 不要设宿主 colima 路径）/容器缺少 `blog_logs=api` 标签——修复采集链路；④ Loki 不可用或 10 分钟保留期配置异常——查看 Loki 日志/磁盘。修复后等到下一条 heartbeat 进入 Loki（必要时等规则窗口），确认 Loki 查到心跳并收到 resolved。不要靠调大 `for` 掩盖 `LOG_LEVEL=warn` 配置错误。
