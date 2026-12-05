# Design

## Context

当前 HTTP 层只在根路由挂一个 3 秒 `Timeout` 和 1 MiB `BodyLimit`，所有请求共享同一 deadline；`production-baseline` 的迁移版本止于 `000005`；仓储层、服务层与路由契约都已按「handler → service → repository」分层。头像规划尚未落地，`users` 表没有文件字段。

本次要在此之上加入两类新能力：文件元数据与预签名直传、视频转码与 HLS。核心约束：

- 文件字节不能进入 Go 进程，API 的 `ReadTimeout`、内存与请求时限都不为 100 MiB 文件服务。
- Kafka 是学习目标，但只能放在真正异步、可重放、需要削峰的位置，不能为了用而用。
- Redis 详情缓存由多实例共享，写后同步 `DEL` 已能跨实例失效，不需要 Kafka。
- 本轮只写规划，不写产品代码；所有实现细节要能让用户照着写。

## Goals / Non-Goals

**Goals:**

- 一次 change 内交付 `files` 状态机、预签名直传、完整校验、访问授权与删除保护。
- 用事务性 outbox 把 complete 与 Kafka 解耦，API 不直连 Kafka。
- 独立 `transcode-worker` 用 ffmpeg 生成单码率 HLS，失败可退避重试、耗尽进死信、崩溃可回收。
- 把全局超时改为分组超时，上传组 30 秒，公开/受保护组仍是 3 秒；上传按用户限流。
- 迁移一次到位：`000006_files` 同时建 `files`、`video_transcodes`、`outbox`，迭代 4 顺延为 `000007_user_profile`。

**Non-Goals:**

- 不做分片上传（>5 GiB）、断点续传、多码率自适应、DRM、HLS 加密。
- 不做缩略图、病毒扫描、EXIF 清理、服务端同步压缩。
- 不做 Kafka 多副本、SASL/TLS、Kafka 事务/exactly-once。
- 不把异步邮件、日志缓冲塞进本 change；它们各自独立 change，复用同一张 outbox。
- 不做文章/评论附件绑定，不做多实例配额强一致。

## Decisions

### 1. 统一暂存 + CopyObject 定稿

所有用途先写私有桶 `incoming/{userID}/{fileID}`，complete 校验通过后由服务端 `CopyObject` 到最终 key：头像到公开桶 `avatars/{userID}/{fileID}`，附件到私有桶 `files/{userID}/{fileID}`。

- **为什么**：预签名 URL 在 TTL 内可重复 PUT。若直接签最终 key，用户在 complete 成功后重放 URL 就能覆盖已校验对象，绕过类型、大小与配额校验。最终对象只能由服务端写入，才能保证「ready 的内容就是校验过的内容」。
- **备选**：直接签最终 key（简单但有覆盖漏洞）；后端代理上传（100 MiB × 并发直接打爆内存与超时）；客户端压缩所有文件（大视频慢且耗电，用户已否决）。
- **代价**：多一次服务端复制与一次临时存储。R2 同账号支持跨桶 CopyObject，实施前先做一次 spike 确认凭据同时覆盖两个桶。

### 2. `files` 状态机不加 `processing`

状态固定为 `pending → ready | rejected`，删除为 `deleted`。complete 用条件更新 `WHERE status='pending'` 抢占，CopyObject 对相同源/目标幂等。

- **为什么**：转码状态已经由 `video_transcodes` 表达，文件本身只需回答「字节是否已校验可用」。加 `processing` 会让并发 complete 与删除的判定多一层中间态，收益为零。
- **备选**：`pending → validating → ready`（需要额外回收卡在 validating 的行，复杂）。
- **并发结果**：失败方重读状态后返回与先到者一致的 ready，或返回 409；数据库最多一次状态变更，`video_transcodes` 与 `outbox` 各最多一行。

### 3. `attached_at` 承担「使用中」保护

`files.attached_at` 由迭代 4 的头像绑定事务写入，解绑时清空。删除条件同时检查 `attached_at IS NULL`。

- **为什么**：本 change 落地时 `users.avatar_file_id` 还不存在，无法用外键判断头像是否在用。`attached_at` 是过渡期的唯一可靠标记，等迭代 4 建好 `avatar_file_id` 后仍保留它，避免删除判定依赖跨表查询。
- **绑定事务**：迭代 4 的 `PUT /api/v1/users/me` 校验归属、`purpose=avatar`、`status=ready` 后，在同一事务写 `users.avatar_file_id`、`users.avatar_url`、`files.attached_at`。

### 4. 事务性 outbox 而不是 complete 直发 Kafka

complete 在同一数据库事务里写 `files`、`video_transcodes`、`outbox`；`cmd/outbox-relay` 轮询未发布行，用 `FOR UPDATE SKIP LOCKED` 领取并 `ProduceSync`，成功后标记 `published_at`。

- **为什么**：数据库和 Kafka 是两套系统，双写无法同事务。Kafka 故障时若同步 produce，要么丢任务，要么让上传失败。outbox 让数据库成为唯一事实源：Kafka 挂了上传照常成功，relay 恢复后补发；relay 崩溃最多重复发布，不会丢消息。
- **备选**：complete 直接 produce（双写不一致）；Postgres `FOR UPDATE SKIP LOCKED` 当队列（可行但学不到 Kafka）；Kafka 事务（复杂度高，且跨数据库仍无法原子）。
- **通用性**：`outbox` 列 `topic`、`partition_key`、`payload`，转码、后续异步邮件与领域事件共用，不为每个场景建表。

### 5. Kafka 拓扑与投递语义

单节点 KRaft，topic `video.transcode.jobs` 3 分区、key=`file_id`，consumer group `transcode-workers`，手动提交 offset；失败重试通过 outbox 重新发布，耗尽进 `video.transcode.dlq`。

- **为什么 key 用 `file_id`**：同一文件的消息落同一分区，顺序稳定；consumer group 让多个 worker 分摊分区。
- **为什么 at-least-once + DB 幂等**：exactly-once 需要 Kafka 事务与消费者侧协调，学习和运维成本高。转码任务用条件更新 `status='queued' AND attempts < max_attempts AND next_run_at <= now()` 领取，重复消息直接跳过。
- **为什么重试走 outbox 而不是原地 sleep**：worker 不能阻塞分区；退避时间持久化在数据库，worker 崩溃也不丢。
- **`next_run_at` 条件必不可少**：否则重复消息会绕过退避，瞬间打满 `attempts`。
- **慢任务**：`max.poll.interval` 必须大于 `transcode_job_timeout`，否则 broker 认为 consumer 失联触发 rebalance，重复消费。

### 6. HLS 单码率、remux 优先

H.264 + AAC 用 `-c copy` 直接切片；其他编码转 H.264/AAC、720p；切片 6 秒，VOD 播放列表；输出到私有桶 `hls/{userID}/{fileID}/`。

- **为什么 remux 优先**：大多数手机视频已是 H.264/AAC，remux 只重封装、不重编码，耗时和 CPU 低一个量级。
- **为什么单码率**：多码率要多次转码、多套 manifest 与码率自适应逻辑，超出学习作业边界；原文件 `stream` 作为兜底。
- **manifest 动态改写**：播放接口读取私有 manifest，只把相对 segment 行换成短时预签名 GET，`#EXT-X-*` 原样保留；服务端不代理 segment 字节。
- **安全**：只接受 `index.m3u8` 与 `seg_*.ts`，拒绝绝对 URL、`..` 与未知文件名，防 manifest 注入。

### 7. 超时改为分组挂载

移除根路由的 `Timeout`；`public`/`protected` 组挂 3 秒，`upload` 组挂 30 秒并叠加按用户限流。`WriteTimeout` 15s → 45s，关闭等待 10s → 35s。

- **为什么不能靠子组延长**：`context.WithTimeout` 只能收紧不能放宽，父级 3 秒 deadline 一旦存在，子组无法变成 30 秒。必须在分组层各自设置。
- **为什么上传组仍要限流**：presign 会写数据库、签 URL、统计配额，仍可能被刷；按 `user:<id>` 与公开 IP 限流互不影响。
- **BodyLimit 保留**：上传控制请求是 JSON 或空体，不冲突；文件字节不经过本服务，不需要给上传路由豁免。

### 8. 校验只读前缀，不解码整图

complete 做 HEAD 大小核对、Range 读前 256 KiB 做魔法字节探测、图片 `DecodeConfig` 读尺寸。

- **为什么**：`image.Decode` 会把整张图解到内存，像素炸弹可直接 OOM；`DecodeConfig` 只读头部。视频与文档不解析内部结构，只验容器头。
- **类型一致性**：探测族必须与 purpose/content_type 一致，SVG、HTML、可执行文件全部拒绝。
- **WebP**：需要空导入 `golang.org/x/image/webp` 才能被 `image.DecodeConfig` 识别。

### 9. 清理分层

后台 janitor 每分钟固定批量处理过期 `pending`；R2 对 `incoming/` 配 1 天生命周期兜底；outbox 已发布行保留 7 天后分批删除；stale `processing` 由 relay 回收。

- **为什么固定批量**：整表加载会在数据量大时把内存打满；每轮 LIMIT + 主键推进，内存有界。
- **为什么三层**：janitor 处理业务过期，生命周期处理 janitor 停机或删除失败，stale 回收处理 worker 崩溃，各管一种失败。

### 10. 配置分环境降级

`upload_enabled=true` 且 R2 字段全空时，`dev`/`test` 注入 Disabled 并告警，`prod` 启动失败；部分缺失在所有环境启动失败。`transcode_enabled=true` 时 relay/worker 检查 Kafka 与 ffmpeg，API 不检查。

- **为什么**：本地不该强制装 R2/Kafka 才能启动 API；生产不能静默跑在半可用状态。API 不依赖 Kafka，才能保证 Kafka 故障时上传仍成功。

## 数据模型

`000006_files` 建三张表：

- `files`：身份、用途、状态、暂存/最终 key、展示名、类型、实际大小、图片宽高、ETag、错误码、过期/绑定/完成时间、软删时间。约束覆盖 purpose/status 取值、大小为正、暂存与最终 key 不同、两个 key 唯一。
- `video_transcodes`：`file_id` 唯一外键（`ON DELETE CASCADE`）、状态、`attempts/max_attempts`、`next_run_at`、`locked_at/worker_id`、`hls_prefix/playlist_key`、时长/分辨率/输出字节、错误码。
- `outbox`：`topic`、`partition_key`、`payload jsonb`、`available_at`、`published_at`、`attempts`、`last_error`。

索引按查询形状建：用户状态时间线、用户用途状态、过期 pending 部分索引、已绑定部分索引、待发布 outbox 部分索引、转码状态更新时间、stale 锁部分索引。

配额按 `files.size_bytes` 统计原始文件；HLS 是派生数据，只记 `output_bytes`，不重复计入配额。

## API 与错误映射

接口与请求/响应字段见 `proposal.md` 与 `specs/file-upload/spec.md`；设计层只固定三点：

- 所有上传接口要求登录；非本人一律 404，不暴露存在性。
- presign 响应 `no-store`，签名 URL 不写日志；下载/流/manifest 用 302 或文本响应，不套 JSON 信封。
- 错误码：400/40000 参数、400/40001 业务取值、401/40100 未登录、404/40400 不存在或非本人、409/40900 状态冲突、413/41300 目标文件超限、415/41500 类型拒绝、429/42900 限流、503/50301 存储不可用、504/50400 超时。`413` 与请求体超限的 400/40000 区分。

## Worker 与 Relay 生命周期

- relay：轮询 outbox → 批量发布 → 标记；同时回收 stale processing、清理过期已发布行；SIGTERM 停止领取，等待当前批。
- worker：加载配置 → 建 DB/R2/Kafka → 消费 → 条件领取 → 下载 → ffprobe → ffmpeg → 上传 → 更新 DB → 提交 offset；SIGTERM 停止 poll，等待当前任务到 `transcode_shutdown_timeout`，超时终止进程组。
- 失败原子性：DB 状态与重试/死信 outbox 在同一事务；输出前缀清理在重试前完成。
- 资源：容器 `cpus: 2`、`mem_limit: 1g`；worker 内 `-threads 2`；下载前检查临时盘 > 3× 文件大小；进程组 kill 防孤儿。

## Risks / Trade-offs

- [R2 跨桶 CopyObject 权限或行为不符预期] → 实施第一步做一次最小 spike（PUT → HEAD → CopyObject → 删除），确认凭据覆盖两个桶，再写业务。
- [对象写入后 HEAD 短暂 404] → complete 内 3 次、200ms 退避重试；仍失败按未上传处理，保持 pending 可重试。
- [CopyObject 成功但 DB 更新失败] → 删除最终对象并保持 pending，避免孤儿对象与「无记录 ready」。
- [Kafka 重复消息绕过退避] → 领取条件必须包含 `next_run_at <= now()`，重复消息命中 0 行直接提交。
- [worker 崩溃留下 processing 行] → stale 回收按 `locked_at` 判定；attempts 耗尽直接 failed，避免 CHECK 约束冲突。
- [长任务被踢出 consumer group] → `max_poll_interval > job_timeout`，心跳由客户端后台维持；关闭时等待当前任务。
- [manifest 注入或路径穿越] → 只改写允许的文件名与相对行，拒绝绝对 URL 与 `..`。
- [多实例配额不一致] → 配额统计存在并发窗口，本作业接受最终一致；不做分布式锁或 Kafka 计数。
- [janitor/relay 删除失败留下对象] → 桶生命周期与 runbook 兜底，业务状态不依赖对象删除成功。
- [超时分组改变既有行为] → 未挂载分组的路径不再自动继承 3 秒；实施时检查所有路由都挂在 public/protected/upload 三组之一。
- [迁移编号顺延影响迭代 4] → 本 change 先落地 `000006`，`add-user-system` 同步改为 `000007`，硬前置版本 6。

## Migration Plan

1. `make migrate-version` 确认当前为 5；不满足则先完成迭代 2/3 的 `000004`、`000005`。
2. 执行 `up` 到 `000006`，`make check` 断言三张新表存在。
3. 先部署 API（写路径只写 outbox，不依赖 Kafka），再启动 relay 与 worker。
4. 回滚：先停 worker 与 relay，再 `down 1`；对象不随迁移删除，按 runbook 用前缀清理。
5. 迭代 4 在本 change 归档后把迁移改为 `000007_user_profile`，版本断言 6→7。

## Open Questions

- 跨桶 CopyObject 的具体权限配置与 R2 控制台操作步骤，实施时用 spike 确认后写入 runbook。
- 公开头像桶的自定义域名与 `X-Content-Type-Options: nosniff` 是否通过 Cloudflare Transform Rule 配置，按实际账号能力决定。
