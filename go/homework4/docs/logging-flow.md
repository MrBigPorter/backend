# 日志全链路：请求 → 队列 → stdout

一张按时间顺序串起来的日志全景图，回答三个问题：**日志什么时候写、谁写、写不出去会怎样**。

覆盖范围：请求上下文 logger、访问日志异步队列、5xx 同步路径、GORM SQL 日志、丢弃计数上报、关闭排空。

> 查看方式：GitHub 与 VSCode（安装 Mermaid 预览扩展）可直接渲染下面的图；纯文本终端看图下方的文字说明。

## 一、角色速览

| 角色 | 干什么 | 代码位置 |
|---|---|---|
| 请求 goroutine | 建 `reqLog`、写业务日志、投递访问日志闭包 | [middleware/accesslog.go](../middleware/accesslog.go) |
| worker goroutine | 唯一的消费者，执行闭包把日志写到 stdout | [pkg/logqueue/logqueue.go](../pkg/logqueue/logqueue.go) |
| GORM `ctxLogger` | 从 ctx 取请求 logger，让 SQL 日志带 `request_id` | [db/db.go](../db/db.go) |
| 上报 goroutine | 每 5s 检查累计丢弃数，大于 0 时打 WARN | [internal/app/logdrops.go](../internal/app/logdrops.go) |

关键前提：worker 在 `logqueue.New` 里由 `go q.worker()` 启动，`New` 一返回它就已经在 channel 上等着了（[logqueue.go:52-59](../pkg/logqueue/logqueue.go#L52-L59)）。

## 二、图 1：一个请求的日志时序

```mermaid
sequenceDiagram
    autonumber
    participant C as 客户端
    participant RID as RequestID
    participant AL as AccessLog
    participant H as Handler / Service / Repo
    participant GL as GORM ctxLogger
    participant Q as logqueue
    participant W as worker
    participant O as stdout

    C->>RID: 请求进入
    RID->>RID: 生成或读取 X-Request-ID
    RID->>AL: 进入 AccessLog
    AL->>AL: reqLog = base.With(request_id, component=http)
    AL->>AL: logger.WithContext 放进请求 ctx

    AL->>H: 继续执行后续中间件与 handler
    H->>O: 业务日志 Info/Warn（同步写）
    H->>GL: 仓储 db.WithContext(ctx).First(...)
    GL->>O: SQL 日志 Trace（带 request_id，同步写）

    H-->>AL: c.Next() 返回
    AL->>AL: 计算 status / latency / attrs
    alt status 为 5xx（含 panic 转 500）
        AL->>O: 访问日志同步写，请求返回前完成
    else 2xx / 4xx
        AL->>Q: Enqueue(闭包)，非阻塞
        Note over AL,C: 请求可以先返回，闭包还没执行
    end
    C-->>C: 收到响应

    opt 2xx / 4xx 且队列有空位
        Q->>W: ch <- f
        W->>O: f() 执行 reqLog.Log(...)（异步写）
    end
    opt 队列已满
        Q-->>Q: dropped + 1，这条访问日志永远不写
    end
```

文字版：`RequestID` 最先跑；`AccessLog` 建 `reqLog` 放进 ctx；handler 和 GORM 的日志都在请求线程里**同步**写；`c.Next()` 返回后，5xx 同步写访问日志，其余把闭包丢给队列、请求先返回；worker 随后执行闭包才真正写出访问日志。队列满时闭包被丢弃，只有计数器加一。

## 三、图 2：日志去向决策

```mermaid
flowchart LR
    HLOG["handler 业务日志（同步）"] --> OUT0[("stdout")]
    GLOG["GORM SQL 日志（同步，带 request_id）"] --> OUT0

    REQ["请求处理结束"] --> AV{"status ≥ 500？"}
    AV -->|是| SYNC["同步写访问日志"]
    SYNC --> OUT1[("stdout")]
    AV -->|否| ENQ["q.Enqueue(闭包)，非阻塞"]
    ENQ --> FULL{"队列已满？"}
    FULL -->|是| DROP["dropped + 1<br/>这条日志不写"]
    FULL -->|否| CH["ch <- f"]
    CH --> WORKER["worker 执行 f()"]
    WORKER --> OUT2[("stdout")]
```

文字版：业务日志和 SQL 日志永远同步写；访问日志只有 5xx 同步写，其余走队列；队列满时丢弃并计数，请求不受影响。

## 四、图 3：丢弃计数上报

```mermaid
sequenceDiagram
    participant T as time.Ticker 5s
    participant R as reportDroppedLogs
    participant Q as logqueue
    participant O as stdout

    loop 每 5 秒一次
        T->>R: tick
        R->>Q: Dropped()
        Q-->>R: 累计丢弃数 n
        alt n > 0
            R->>O: WARN access_log_dropped_total total=n
        else n == 0
            R->>R: 不打日志
        end
    end
    Note over R: stop 关闭时只 return，退出本身不补打
```

文字版：上报是**周期性**的，不是退出时触发。`Dropped()` 返回累计值，所以只要累计值大于 0，之后每个周期都会重复打同一个数字；收到 `stop` 后 goroutine 直接返回，不会在关闭时补一条汇总。

## 五、图 4：关闭顺序

```mermaid
sequenceDiagram
    participant OS as 信号
    participant RUN as app.Run
    participant SRV as http.Server
    participant RP as 上报 goroutine
    participant Q as logqueue
    participant DB as sql.DB

    OS->>RUN: SIGTERM / SIGINT
    RUN->>SRV: Shutdown，停止收新请求，在途请求继续
    SRV-->>RUN: 在途请求结束
    Note over RUN: defer 逆序执行，先停上报
    RUN->>RP: close(dropStop)
    RP-->>RUN: return
    RUN->>Q: Close()
    Q->>Q: close(ch)
    Note over Q: worker 把剩余闭包执行完后退出
    Q-->>RUN: done 关闭，Close 返回
    RUN->>DB: Close()
```

文字版：先停止接收请求，再停上报，再排空日志队列，最后关数据库。顺序反了会出两类问题：队列先关会 `send on closed channel`；数据库先关则排空队列时可能还有任务在用连接。

## 六、时间轴与代码锚点

| # | 时刻 | 谁执行 | 动作 | 代码 |
|---|---|---|---|---|
| 1 | 请求进入 | 请求 goroutine | 生成或读取 `X-Request-ID` | [router.go:113](../router/router.go#L113) |
| 2 | 中间件入口 | 请求 goroutine | 建 `reqLog`，写入请求 ctx | [accesslog.go:32-34](../middleware/accesslog.go#L32-L34) |
| 3 | handler 内 | 请求 goroutine | 业务日志同步写 | [logger.go:96](../pkg/logger/logger.go#L96) `FromContext` |
| 4 | 仓储查询 | 请求 goroutine | `db.WithContext(ctx)` → GORM 调 `Trace` | [db.go:102-109](../db/db.go#L102-L109) |
| 5 | 业务结束 | 请求 goroutine | `c.Next()` 返回 | [accesslog.go:36](../middleware/accesslog.go#L36) |
| 6 | 中间件收尾 | 请求 goroutine | 算 status / level / attrs | [accesslog.go:38-61](../middleware/accesslog.go#L38-L61) |
| 7a | 5xx | 请求 goroutine | 同步写，请求返回前完成 | [accesslog.go:64-66](../middleware/accesslog.go#L64-L66) |
| 7b | 2xx/4xx | 请求 goroutine | `Enqueue` 非阻塞投递 | [accesslog.go:71-74](../middleware/accesslog.go#L71-L74) |
| 8 | 队列满 | 请求 goroutine | `dropped + 1`，丢弃闭包 | [logqueue.go:67-69](../pkg/logqueue/logqueue.go#L67-L69) |
| 9 | 之后任意时刻 | worker goroutine | 取闭包执行 `f()` → stdout | [logqueue.go:88-95](../pkg/logqueue/logqueue.go#L88-L95) |
| 10 | 每 5s | 上报 goroutine | 读累计丢弃数，`n > 0` 打 WARN | [logdrops.go:22-33](../internal/app/logdrops.go#L22-L33) |
| 11 | SIGTERM | app.Run | 停上报 → 排空队列 → 关库 | [app.go:31-36](../internal/app/app.go#L31-L36)、[build.go:98-110](../internal/app/build.go#L98-L110) |

## 七、速记

1. **访问日志不是请求线程写的**：请求线程只把闭包放进队列。
2. **5xx 例外**：故障日志等不及 worker，同步写完才返回。
3. **worker 只有一个**：日志按入队顺序逐条执行，不会并发乱序。
4. **丢弃是设计的一部分**：队列满时保请求延迟，`dropped` 计数让丢失可见。
5. **关闭顺序不能反**：Shutdown → 停上报 → `queue.Close()` 排空 → 关数据库。
