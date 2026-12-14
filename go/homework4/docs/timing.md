# 跨层时序：约束、失败形态与验证

> 用途：一次请求或后台任务跨越 HTTP、PostgreSQL、Redis、Kafka、对象存储和进程生命周期时，**事件之间的先后关系与时间边界**不能靠「应该没问题」。本文把这类问题列成清单，给出每类的失败形态、本项目现状和验证方式，并提供设计前的自检流程。
>
> 相关：[adversarial-checklist.md](adversarial-checklist.md) §0.6、[testing.md](testing.md) §5.8。

## 0. 什么是跨层时序

「时序」在这里指两件事，不是「几点几分」：

1. **顺序（happens-before）**：谁必须先于谁。例：DB 提交必须先于消息可见；停接收必须先于关连接。
2. **预算（deadline）**：谁必须多快完成。例：下游超时必须早于上游超时到点。

**为什么单测和 `-race` 看不见**：

- `-race` 只检测同一进程内共享内存的**数据竞态**；跨层问题是两个进程/系统之间的事件顺序，没有共享内存可查。
- 普通单测用同步 fake，把竞态窗口关死了；测试里的「先后」是测试自己排的，不是系统的保证。
- 违反时的症状是**偶发脏数据、偶发丢任务、发版时几个 502**，不 panic、不报错，事后极难归因。

结论：单测证明「逻辑对」，跨层时序要证明「**顺序对**」，得靠故障注入、受控交错和启动期断言。

## 1. 清单总表

分五组，共 15 类。前四类（A1、A2、C1、D1）是评审所说的「四类核心」，其余是同一思路的延伸；设计时必须逐条回答「适用 / 不适用」，不必全部实现。

| 组 | # | 问题 | 失败形态 | 本项目现状 | 验证方式 |
|---|---|---|---|---|---|
| A 写路径顺序 | A1 | 双写（DB ↔ MQ / 外部调用） | 库成功消息丢；消息成功库回滚 | 视频 complete 在一个事务里写 `files` + `video_transcodes` + `outbox`（`repository/file.go`、`service/file.go`）；relay 在事务内发布，提交失败会重复发，按 at-least-once 设计 | `TestFileServiceCompleteVideoEnqueues`、`TestFileServiceCompleteVideoDBFailure`、`TestOutboxRepositoryProcessPending*` |
| | A2 | 缓存回填 stale set | 迟到的 `set` 把旧值装回，脏到 TTL 结束 | cache-aside + 写成功后 `Del`（`service/post.go`）；无版本号 / lease / CAS，`Del` 失败只记日志 | `TestCacheStaleAfterUpdate`、`TestCacheDelErrorDoesNotFailUpdate`；**无乱序窗口测试** |
| | A3 | 对象存储与 DB 的先后 | 孤儿对象；DB 有记录但对象不存在 | complete 先 `Copy` 后提交事务，失败路径用 `Delete` 补偿（`service/file.go`）；进程在 Copy 后崩溃无恢复路径，janitor 只清 `incoming/` | `TestFileServiceCompleteCopyFailure`、`...DBFailureRollback`、`TestFileJanitorDeleteFailureStillRejects`；**无进程崩溃测试** |
| | A4 | 迁移与发布顺序 | 新旧代码与表结构不兼容窗口 | 迁移规范有（加可空列 → 回填 → 设约束）；发布窗口、新旧版本共存未成文 | `migrations/` + `go test ./migrations`；发布顺序未验证 |
| B 读路径一致性 | B1 | 读己之写 | 写完立刻读，命中旧缓存或旧快照 | 公开详情命中缓存后仍查一次 `FindPublishedMeta`（`service/post.go`），一次 JOIN 取回 `view_count` 与作者 `username/nickname/avatar_url`；作者资料改完下一次读立即生效，标题/正文靠写后 `Del`；没有全局 read-your-writes 契约 | `TestPostCacheMissThenHit`、`TestProfileUpdateVisibleInPostReads`、`TestCacheStaleAfterUpdate` |
| | B2 | 缓存击穿 / 雪崩 | 热点 key 同时过期打穿 DB | `singleflight` 合并同 key 回源；TTL 基础 60s + 0–15s 抖动；负缓存 10s | `TestCachePenetrationConcurrentSameID`、`TestDetailTTLRange` |
| | B3 | 缓存版本 / 租约 | 无法判断写回值是否已过期 | 无。`pkg/cache` 只暴露 `Get/Set/Del` | 无 |
| C 时间与预算 | C1 | 超时预算递减 | 外层先超时、内层白干或写入已提交 | HTTP Write 45s / 关闭等待 35s；公共与保护组 3s、上传组 30s；compose `stop_grace_period` 40s；上传超时 + 5s 余量必须小于 45s 与 35s（`config/validate.go`）；DB 无应用级 `statement_timeout`，Kafka produce 只受调用方 ctx 约束 | `TestRouterGroupTimeouts`、`TestNewServerPreservesTimeouts`、`config` 预算测试；**下游统一预算表缺失** |
| | C2 | 重试放大 | 各层重试相乘，故障时流量翻倍 | 转码按 1m/5m/15m 退避，最多 3 次；outbox 失败后 `available_at` 不变，**每秒重试且无退避、无上限**；无全局重试预算 | `TestWorkerRetriesFFmpegFailure`、`TestOutboxRepositoryProcessPendingRecordsFailure` |
| | C3 | 时钟偏移 | JWT / presign / TTL 在两端判断不一致 | JWT 与预签名 URL 用应用时钟签发；`files.expires_at` 由应用写、janitor 用应用时间比较；outbox 与 `ClaimJob` 用 DB `now()`；转码里两种时钟混用 | 各包单测；**无时钟偏移测试** |
| D 进程生命周期 | D1 | 优雅关闭顺序 | 先关资源，后台任务写失败、日志丢失 | 顺序为：HTTP Shutdown 等在途 → 排空日志 → 停 ticker 并 FlushAllViews → 取消 janitor 并等待 → 关 limiter/cache/DB（`internal/app/app.go`）；relay/worker 有进程级脚本 | `TestServeWaitsForInFlightRequest`、`TestRunFileJanitorCancelsInFlightRound`、`scripts/check-graceful-shutdown.sh` |
| | D2 | fire-and-forget / 有界队列满 | 异步副作用静默丢 | 日志队列有界并有丢弃计数；访问日志在队列满时丢弃；浏览量、janitor、relay、worker 都是后台 goroutine，各有退出等待 | `TestQueueDropsWhenFull`、`TestQueueCloseTimeoutDrains`、`TestFlushAllViewsDrainsEverything` |
| | D3 | 子进程与信号 | ffmpeg 变孤儿、僵尸进程 | `Setpgid` + 负 PID 杀进程组；超时用 `CommandContext`；worker 关闭时先等再 kill | `TestProcessKillsTimedOutFFmpeg`、`TestProcessPersistOutlivesTranscode` |
| E 规模与多实例 | E1 | 多实例各自为政 | 限流、布隆、计数阈值失真 | 限流器、布隆、浏览量计数、singleflight 都是进程内；outbox / 转码领取用 `SKIP LOCKED` 可多副本；文件配额按用户行锁跨实例串行 | 多处文档已写明单实例边界；`TestFileRepositoryPresignQuotaConcurrent` |
| | E2 | 背压与 lag | 队列积压不可见，恢复不了 | 迭代 6d 已补运行时旁证：`kafka_exporter` 暴露两组消费 lag（`kafka_consumergroup_lag`），worker 后台采样 outbox/mail/transcode 积压与最老 due 年龄，标准 outcome 计数覆盖 success/retry/dlq/duplicate/skipped/failed；**顺序语义未改**（无 `seq`/`pending_events`，重复仍靠条件领取幂等），outbox 失败仍每秒重试无退避/上限 | `internal/workerobs` 单测（积压/采样/指标契约）、`scripts/check-observability-config.sh`、`docs/drills/` worker 可观测性演练；告警 `Outbox/Mail/TranscodeBacklogStuck`、`KafkaConsumerLagHigh`、`WorkerDlqAdded` |
| | E3 | 隔离与公平 | 长任务饿死短任务 | 未做（worker pool 无优先级/分池） | 无 |

## 2. 五组时序与失败轨迹

### A. 写路径顺序

```mermaid
sequenceDiagram
    participant C as Client
    participant API as API
    participant R2 as R2
    participant DB as PostgreSQL
    participant Relay as outbox-relay
    participant K as Kafka
    C->>R2: PUT 直传（预签名）
    C->>API: POST /uploads/{id}/complete
    API->>R2: CopyObject 定稿
    API->>DB: BEGIN; 更新 files + 插 video_transcodes + 插 outbox; COMMIT
    Relay->>DB: SKIP LOCKED 领取 outbox 行
    Relay->>K: publish
    Relay->>DB: 标记 published_at
```

失败轨迹：事务提交成功、relay 发布前进程被 `kill -9` —— 行还在 outbox，重启后重发，**不丢**；反过来 publish 成功但 COMMIT 失败 —— 下一轮**重复发布**，消费端靠 `ClaimJob` 的条件更新吸收。所以 A1 的正确说法不是「不会重复」，而是「不丢，且重复可吸收」。

### B. 读路径一致性

```mermaid
sequenceDiagram
    participant R1 as 读者1
    participant R2 as 读者2
    participant W as 写者
    participant Cache as Redis
    participant DB as PostgreSQL
    R1->>Cache: GET post:1（miss）
    R1->>DB: SELECT（读到旧值 v1，本次变慢）
    W->>DB: UPDATE（v2）
    W->>Cache: DEL post:1
    R2->>Cache: GET（miss）
    R2->>DB: SELECT（v2）
    R2->>Cache: SET v2
    R1->>Cache: SET v1（迟到，覆盖 v2）
```

失败轨迹：缓存里留下 v1，直到 TTL（60s + 抖动）或下一次写。每一步都「正确」，错的是最后一步的时机。`singleflight` 只合并同 key 的并发读，不阻止这个窗口；要根治得加版本号 / lease，或接受「短 TTL 内的旧读」并写进契约。

### C. 超时预算

```mermaid
sequenceDiagram
    participant C as Client
    participant H as HTTP
    participant S as Handler
    participant X as 下游（R2/DB/Kafka）
    C->>H: 请求
    H->>S: 带 deadline 的 ctx
    S->>X: 调用（必须继承 deadline 并更短）
    Note over H: 45s WriteTimeout 到点
    H--xC: 连接被关闭，客户端看到 504/空响应
    S->>X: 下游调用仍可能完成并写库
```

失败轨迹：客户端收到失败去重试，下游其实已成功 —— 产生重复记录或重复扣配额。预算必须有表：`下游超时 ≤ 上层剩余时间`，且所有外部调用都从请求 ctx 派生。

### D. 进程生命周期

```mermaid
sequenceDiagram
    participant K as kubelet/docker
    participant P as 进程
    participant BG as 后台循环
    participant DB as PostgreSQL
    K->>P: SIGTERM
    P->>P: 停止接收新请求
    P->>P: 等在途请求完成
    P->>BG: 通知退出并 Wait
    BG->>DB: 最后一次落库/排空
    P->>DB: 关闭连接池
```

失败轨迹：先关 DB 再让浏览量落库 —— 计数写失败、静默丢失；或先退出进程再排空日志 —— 最后一批日志丢失。顺序必须是「停止接收 → 等在途 → 排空后台 → 关资源」。

### E. 规模与多实例

```mermaid
sequenceDiagram
    participant I1 as 实例1
    participant I2 as 实例2
    participant Red as Redis
    participant DB as PostgreSQL
    I1->>I1: 限流器计数 1/100
    I2->>I2: 限流器计数 1/100
    Note over I1,I2: 实际放行 200，阈值被放大
    I1->>DB: 领取 outbox（SKIP LOCKED）
    I2->>DB: 领取 outbox（SKIP LOCKED，拿不到同一行）
```

失败轨迹：以为配了 100 rps，部署两个实例后实际 200 rps；布隆过滤器互相看不见发布事件。可多副本的只有「用数据库条件更新领取」的部分，其余必须在文档里写明单实例语义。

## 3. 设计时自检

每个新功能在写代码前做一遍，结论写进 `tasks.md` 的验收节。

### 3.1 副作用表

| 入口 | 写什么 | 写到哪 | 顺序要求 | 失败后果 | 中途被 kill 后果 |
|---|---|---|---|---|---|
| `POST /posts` | 文章行、布隆 | DB、内存 | 提交后再加入过滤器 | 过滤器少一条，多查一次库 | 行已提交、过滤器未更新，可接受 |
| `POST /uploads/{id}/complete` | files、job、outbox、R2 对象 | DB、R2 | Copy 成功后再提交事务 | 补偿删除；孤儿对象 | Copy 后崩溃 → 孤儿对象，需人工/生命周期兜底 |
| Kafka consume | transcode 行、outbox | DB | 处理成功后再提交 offset | 未提交则重投，靠条件领取幂等 | 行停在 processing，靠 stale 回收 |

### 3.2 三问

对每条跨层边问：

1. **谁必须先于谁？** 如果反过来，最坏结果是什么？
2. **一个成功、一个失败会怎样？** 两个方向都要答（库成功消息失败 / 消息成功库失败）。
3. **两者之间进程被 kill 会留下什么状态？** 重启后由谁收拾？

### 3.3 写成不变量

一句话、可断言，例：

- `commit(row) happens-before publish(event)`（A1）
- `delete(key) happens-before any later set(stale)`（A2）
- `downstream.deadline ≤ upstream.remaining`（C1）
- `stop_accepting happens-before close(db)`（D1）

### 3.4 结构解法优先

| 症状 | 首选结构解法 | 不要用 |
|---|---|---|
| 双写不原子 | 事务性 outbox / CDC | 在业务代码里「先写库再发消息 + 失败重试」 |
| 重复处理 | 幂等键、条件更新、唯一约束 | 假设消息只来一次 |
| 卡住/雪崩 | deadline 传播、预算表、退避 + 抖动 | 每层各设一个大超时 |
| 停机丢数据 | 可取消循环 + WaitGroup + 排空顺序 | `os.Exit`、fire-and-forget |
| 旧读 | 版本号、lease/CAS、延迟双删 | 只靠「写后删缓存」 |
| 多实例失真 | 外置状态，或明确单实例边界 | 假设进程内状态全局唯一 |

### 3.5 每条不变量配一个探针

- **故障注入**：提交后 `kill -9` relay、断 Kafka、`docker stop`、关闭连接池。
- **受控交错**：fake 的 `Set`/`Send` 阻塞在 channel 上，测试手动放行，复现窗口。
- **启动期断言**：配置解析时校验预算（如 `sum(下游超时) < 上层超时`），越界直接失败。

## 4. 现有验证资产

| 类别 | 资产 |
|---|---|
| 双写 / outbox | `repository/outbox_test.go`、`service/file_test.go` 的 `TestFileServiceComplete*`、`cmd/outbox-relay/relay_test.go` |
| 缓存 | `service/post_cache_*_test.go`（命中、失效、TTL、穿透、降级） |
| 超时预算 | `router/timeout_test.go`、`internal/app/server_test.go`、`config` 预算测试 |
| 关闭顺序 | `internal/app/server_test.go`、`internal/app/janitor_test.go`、`pkg/logqueue/logqueue_test.go`、`cmd/transcode-worker/worker_test.go`、`scripts/check-graceful-shutdown.sh` |
| 幂等 / 领取 | `repository/transcode_worker_test.go`、`repository/file_test.go` 的 `ClaimExpiredPending*` |
| 依赖故障 | `pkg/cache/redis_test.go`、`pkg/kafka/kafka_test.go`、`pkg/storage/r2_test.go`、`scripts/db-drill.sh` |

**尚未验证的缺口**（已知，不假装覆盖）：

- 没有 `kill -9` 崩溃测试，进程级检查都走 SIGTERM；
- API 进程没有进程级 SIGTERM 脚本（脚本只覆盖 relay 与 worker）；
- Copy 后、事务提交前崩溃产生的孤儿最终对象没有恢复测试；
- Redis 只有「不可用」，没有延迟 / 分区；
- outbox「发布成功但 COMMIT 失败」的重复发布没有直接测试；
- `files.expires_at`、presign TTL、转码混合时钟没有偏移测试；
- 应用层没有 DB `statement_timeout`；
- Kafka lag / 队列积压已有运行时指标（6d），但没有跨消息顺序检测（无 `seq`/`pending_events`），也没有对 lag 恢复时间的自动化压测断言；
- A2 的 stale set 窗口没有受控交错测试。

## 5. 边界

- 本文针对单实例部署；多实例只覆盖「数据库条件更新领取」这类已外置的部分，其余按 E1 的单实例语义处理。
- 分布式锁、跨机房复制、服务网格不在本项目范围。
- 探针不等于生产监控；API 与 worker 的 `/metrics`、积压采样与 Kafka lag 指标已由迭代 6b-1/6d 提供（见 [observability.md](observability.md)），但单机观测栈不能替代集中式 tracing 或多副本压测；本文的顺序/重试语义不因新增指标而改变。
