# 学习地图：四类骨架

这个项目文件多、名词多，但反复出现的结构只有四类。看新代码时先归类，再读细节；大多数「新东西」只是换了参数。

| 骨架 | 一句话 | 典型位置 |
|---|---|---|
| 请求链路 | 中间件 → handler → service → repository | 所有 HTTP 接口 |
| 后台循环 | goroutine + ticker + stop 通道 | 浏览量落库、日志上报、janitor |
| 条件更新 | `UPDATE ... WHERE 旧状态` 抢占 | complete、删除、janitor |
| 接口 + fake | 业务依赖接口，测试注入假实现 | storage、cache、Kafka |

## 1. 请求链路

```text
gin 路由（router/router.go）
  → 中间件（RequestID → AccessLog → Recovery → BodyLimit → 分组中间件）
  → handler（只做参数校验和响应）
  → service（业务规则、事务边界）
  → repository（唯一写 SQL 的层）
  → GORM → PostgreSQL
```

最小例子：

```go
// router：决定路径挂在哪个组、经过哪些中间件
public.GET("/posts", postHandler.List)

// handler：解析参数，调 service，写统一响应
func (h *PostHandler) List(ctx *gin.Context) {
    page, _ := strconv.Atoi(ctx.Query("page"))
    result, err := h.svc.List(ctx.Request.Context(), page)
    // ...
}

// service：业务判断，调 repository；不出现 SQL
// repository：r.db.WithContext(ctx).Where(...).Find(&posts)
```

记法：**handler 不写 SQL，repository 不做业务判断**。看到一段代码先问它在哪一层，职责就清楚了。

## 2. 后台循环

所有「每隔一段时间做一次」的任务都是同一个模板：

```go
func runLoop(stop <-chan struct{}, every, timeout time.Duration, log *slog.Logger, run func(context.Context) error) {
    ticker := time.NewTicker(every)
    defer ticker.Stop()

    for {
        select {
        case <-stop: // 收到关闭信号，退出 goroutine
            return
        case <-ticker.C:
            // 每次执行单独设超时：数据库/对象存储慢时不拖死整轮
            ctx, cancel := context.WithTimeout(context.Background(), timeout)
            err := run(ctx)
            cancel()
            if err != nil {
                log.Warn("后台任务失败", "err", err)
            }
        }
    }
}
```

本项目里的三个实例：

| 任务 | 间隔 | 每轮做什么 | 代码 |
|---|---|---|---|
| 浏览量落库 | 5s | 取一批内存增量写库 | `internal/app/app.go` `runViewFlush` |
| 日志丢弃数上报 | 30s | 读累计丢弃数打 warn | `internal/app/logdrops.go` `reportDroppedLogs` |
| janitor（第 8 组） | 1m | 领一批过期 pending，删 `incoming/`，标 rejected | `service/` 或 `internal/app` 待实现 |

三件套缺一不可：

1. **ticker**：什么时候跑。
2. **stop 通道**：怎么退出。
3. **WaitGroup**：调用方怎么确认它真的退出了（`app.Run` 的 defer 里 `close(stop)` 后 `Wait`）。

## 3. 条件更新（状态机）

并发安全不靠先查再改，靠一条带旧状态条件的 `UPDATE`：

```go
res := r.db.WithContext(ctx).
    Model(&models.File{}).
    Where("id = ? AND user_id = ? AND status = ?", id, userID, models.FileStatusPending).
    Updates(updates)
return res.RowsAffected, res.Error
```

- `RowsAffected == 1`：抢到了，继续后面的步骤。
- `RowsAffected == 0`：别人已经改过，或状态不匹配，直接返回冲突/跳过。
- 不需要 `SELECT ... FOR UPDATE` 再 `UPDATE`，一条语句就是原子的。

同一个骨架出现在：`CompleteIfPending`、删除文件、janitor 标 rejected、outbox 标 `published_at`。

> 例外：janitor 领取一批行时要跨多条记录，用 `SELECT ... FOR UPDATE SKIP LOCKED` 放在事务里；单行更新仍用上面的条件 `UPDATE`。

## 4. 接口 + fake

业务层依赖接口，不直接依赖 SDK：

```go
// pkg/storage/storage.go
type Store interface {
    PresignPut(...) (string, error)
    Delete(ctx context.Context, bucket, key string) error
    // ...
}
```

生产注入 `storage.R2`，测试注入 fake；janitor 的测试就能断言「删了哪些 key」，不需要真连 R2。Kafka 的 producer/consumer、Redis cache 也是同一做法。

识别方法：看到 `NewXxx(dep SomeInterface)` 而不是 `NewXxx(client *具体SDK)`，基本就是这一层。

## 5. Kafka 常见问题（食堂版）

把 Kafka 想成一个食堂：topic 是食堂，partition 是打饭窗口，offset 是窗口前的排队号，key 决定排哪个窗口（同一个 key 永远同一窗口），consumer 是打饭阿姨，consumer group 是这一班阿姨，lag 是窗口前还剩几个人。

| 问题 | 食堂版 | 原因 / 防法 |
|---|---|---|
| 重复消费 | 阿姨打完 18 号忘了记账，换班的人又从 18 号开始打 | Kafka 只保证至少一次；数据库用条件 UPDATE / 唯一键做幂等 |
| lag 积压 | 队伍排到门外，越积越多 | 加分区 / 加消费者；盯 lag 指标 |
| rebalance | 一个阿姨突然请假，她的窗口要重新分给别人 | 重新分窗口的几秒里队伍不动，还可能重打 |
| max.poll.interval 超时 | 阿姨现炒太慢，组长以为她跑了把窗口分走；她回来两人抢一个窗口 | 长任务调大 `max.poll.interval`，或把慢活移出消费者 |
| 消费者多于分区 | 5 个阿姨只有 3 个窗口 | 并行度上限 = 分区数，多出的消费者只能闲着 |
| 分区倾斜 | 全食堂一半人排同一个窗口 | key 分布不均；换 key 或加随机前缀 |
| 顺序错乱 | 同一个人换了窗口，先点的菜反而后上 | 只有同一分区内有序，跨分区不保证 |
| 消息丢失 | 点菜单只写一张纸，纸丢了或食堂失火 | `acks=all` + 多副本；单节点无副本，broker 挂就丢 |
| 消息过期 | 关门前没打完的号作废，第二天不认 | retention 到期会删；消费者停太久会跳过老消息 |
| 处理失败 | 一份饭反复做坏，重试多次 | 有限重试，耗尽后进死信队列（DLQ）人工处理 |
| broker 挂 | 食堂停电，全部停摆 | 单节点没有备用食堂；多副本 / 多节点才有冗余 |

项目里的对应：`key=file_id` 保证同一文件永远同一窗口；3 分区最多 3 个 worker 并行；重复消息靠 `WHERE status='queued'` 条件更新吞掉；重试耗尽进 `video.transcode.dlq`。

本地复现命令与真实输出见 [kafka-lab.md](kafka-lab.md)。

## 6. outbox relay 回看卡

忘了 `cmd/outbox-relay` 在干什么，看这一节。

**一句话**：complete 写库时顺手写一行 `outbox`；relay 每秒把这些行发到 Kafka；发成功就盖「已发布」章。

**调用链**（只有一次回调，不是套娃）：

```text
run（ticker 每秒）→ tick → repo.ProcessPending(ctx, batch, publish)
                                ├─ SELECT ... FOR UPDATE SKIP LOCKED（锁住这批行）
                                ├─ publish(row)   ← 回调，回到 relay
                                │    └─ producer.Produce（发 Kafka，5s 超时）
                                └─ UPDATE 记账（published_at 或 attempts+1）
```

**三个必记点**：

| 点 | 记法 |
|---|---|
| 发布为什么在事务里 | 行锁只在事务结束前有效；提交后再发，别的 relay 会领到同一批 |
| 为什么用回调 | 仓库只做 SQL；测试传个内存函数就能跑，不连 broker |
| 重复消息怎么办 | relay 可能重复发（提交失败）；worker 用 `WHERE status='queued'` 条件更新吞掉 |

**文件位置**：[cmd/outbox-relay/main.go](../cmd/outbox-relay/main.go)（run/tick/publish）、[repository/outbox.go](../repository/outbox.go)（事务、领取、记账）。

## 7. 怎么用这张图

遇到不熟的代码，按顺序问：

1. 它在哪一层？handler / service / repository / pkg。
2. 它是四类骨架里的哪一类？还是只是被调用的一次性函数。
3. 和已经见过的哪个是同一个模板？只换了哪些参数。

例如 janitor：

- 定时触发 → 第 2 类后台循环；
- 领过期行、标 rejected → 第 3 类条件更新；
- 删 R2 对象 → 第 4 类的接口调用。

三个零件都认识，剩下就只是业务细节。

## 相关文档

- [request-chain.html](request-chain.html)：一个请求经过的完整中间件链。
- [views-flow.md](views-flow.md)：后台循环 + 内存计数 + 批量落库。
- [logging-flow.md](logging-flow.md)：异步队列与关闭顺序。
- [upload-flow.md](upload-flow.md)：上传、complete、状态机与对象存储。
