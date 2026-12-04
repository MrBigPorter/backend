# 浏览量全链路：Get → 内存计数 → 批量落库

一张按时间顺序串起来的浏览量全景图，回答四个问题：**谁加计数、加在哪、什么时候写库、失败或停机怎么办**。

覆盖范围：公开详情的 `Inc`、`pkg/counter` 的内存结构、定时批量落库、失败回加、停机 `FlushAllViews`。

> 查看方式：GitHub 与 VSCode（安装 Mermaid 预览扩展）可直接渲染下面的图；纯文本终端看图下方的文字说明。

## 一、角色速览

| 角色 | 干什么 | 代码位置 |
|---|---|---|
| 请求 goroutine | 公开详情查库成功后 `Inc`，响应里加 `Pending` | [service/post.go:105-114](../service/post.go#L105-L114) |
| `pkg/counter.Counter` | 内存里存每篇文章「待落库」的增量，两级并发安全 | [pkg/counter/counter.go](../pkg/counter/counter.go) |
| ticker goroutine | 每 `view_flush_interval` 调一次 `FlushViews` | [internal/app/app.go:101-129](../internal/app/app.go#L101-L129) |
| `PostService.FlushViews` | 取走一批 → 写库 → 失败加回 | [service/post.go:283-306](../service/post.go#L283-L306) |
| `PostRepository.BatchIncrementViewCount` | 一条 `UPDATE ... FROM (VALUES ...)` 批量加 | [repository/post.go:207-229](../repository/post.go#L207-L229) |

关键前提：**只有公开详情 `GET /api/v1/posts/:id` 走 `Get`，才会计数**；列表、我的文章、`GetMine` 都不加（详见 图 2）。

## 二、图 0：全景脑图

```mermaid
mindmap
  root((浏览量))
    请求路径
      公开详情 GET
        查库 FindPublishedByID
        Inc 内存加一
        响应 = DB 值 + Pending
      查不到 404
        不计数
      列表与我的文章
        不计数
    内存 counter
      map 存每篇待落库增量
      RWMutex 保护 map
      TakeBatch 取走并清零
      Add 失败回加
    落库
      ticker 每 5s
        FlushViews
          TakeBatch limit 篇
          一条 UPDATE 批量加
          失败整批 Add 回去
        FlushAllViews
          循环直到取空
          停机专用
    配置
      view_flush_interval 5s
      view_flush_timeout 2s
      view_flush_batch_size 500
```

文字版：请求只改内存，ticker 定时把内存增量批量写进 `posts.view_count`；停机时先把内存清空再关库。下面几张图分别展开每一段。

## 三、图 1：一次公开详情的时序

```mermaid
sequenceDiagram
    autonumber
    participant C as 客户端
    participant H as PostHandler
    participant S as PostService.Get
    participant R as PostRepository
    participant K as counter
    participant DB as PostgreSQL

    C->>H: GET /api/v1/posts/:id
    H->>S: Get(ctx, id)
    S->>R: FindPublishedByID(ctx, id)
    R->>DB: SELECT ... WHERE id=? AND status='published' AND deleted_at IS NULL
    alt 查不到
        DB-->>R: 0 行
        R-->>S: ErrNotFound
        S-->>H: ErrPostNotFound（404，不计数）
    else 查到
        DB-->>R: 文章行（含 view_count）
        R-->>S: post
        S->>K: Inc(id)
        K-->>K: map[id] += 1（只改内存）
        S->>K: Pending(id)
        K-->>S: 还没落库的增量
        S-->>H: post.ViewCount = DB 值 + Pending
        H-->>C: 200，view_count 已含本次访问
    end
```

文字版：请求线程只做两件事——查库、改内存。**响应里的 `view_count` 是「DB 值 + 未落库增量」**，所以第一次访问就能看到 1，不会出现「先显示旧值、下次再跳」；真正的写库发生在另一个 goroutine 里（图 3）。

## 四、图 2：哪些接口会加浏览量

```mermaid
flowchart LR
    A["GET /api/v1/posts/:id"] --> G["PostService.Get"]
    G --> R{"查得到已发布文章？"}
    R -->|否| N404["404，不计数"]
    R -->|是| INC["counter.Inc(id)<br/>响应加 Pending"]

    B["GET /api/v1/posts（列表）"] --> NP["ListPublished，不计数"]
    C["GET /api/v1/posts/mine"] --> NM["ListByAuthor，不计数"]
    D["GET /api/v1/posts/mine/:id"] --> NG["GetMine，不计数"]
```

文字版：计数只挂在「公开详情」这一条路径上。列表一次返回多篇，无法判断用户是否真的读了；作者看自己的文章也不该涨浏览量。

## 五、图 3：定时批量落库

```mermaid
sequenceDiagram
    autonumber
    participant T as time.Ticker
    participant F as runViewFlush
    participant S as PostService.FlushViews
    participant K as counter
    participant R as PostRepository
    participant DB as PostgreSQL

    loop 每 view_flush_interval（默认 5s）
        T->>F: tick
        F->>F: ctx, cancel := WithTimeout(2s)
        F->>S: FlushViews(ctx, batch_size)
        S->>K: TakeBatch(500)
        K-->>S: map[id]delta（已从内存清零并删 key）
        alt 没有数据
            S-->>F: 0, nil（不执行空 UPDATE）
        else 有数据
            S->>R: BatchIncrementViewCount(ctx, batch)
            R->>DB: 一条 UPDATE ... FROM (VALUES ...)
            alt 写库成功
                DB-->>R: ok
                R-->>S: nil
                S-->>F: 篇数, nil
                F->>F: Debug 日志：已落库
            else 写库失败
                DB-->>R: error
                R-->>S: error
                S->>K: Add 整批加回内存
                S-->>F: 0, error
                F->>F: Warn 日志，等下一轮重试
            end
        end
        F->>F: cancel()
    end
```

文字版：`TakeBatch` 用 `Swap(0)` **原子地取走并清零**，写库期间新来的浏览落在新计数上，不会被误清净；写库失败必须把整批 `Add` 回去，否则这批数据永久丢。代价是进程被 `kill -9` 时最多丢一个 flush 周期（≤5s），浏览量本身就是近似值。

## 六、图 4：停机顺序

```mermaid
sequenceDiagram
    autonumber
    participant OS as 信号
    participant RUN as app.Run
    participant SRV as http.Server
    participant VF as runViewFlush
    participant S as PostService
    participant D as deps.close

    OS->>RUN: SIGTERM / SIGINT
    RUN->>SRV: Shutdown，停止收新请求，在途请求继续
    SRV-->>RUN: 在途请求结束（这些请求的 Inc 已进内存）
    Note over RUN: defer 逆序执行
    RUN->>VF: close(viewStop)
    VF-->>RUN: return（viewWG.Wait 返回）
    RUN->>S: FlushAllViews(ctx, 500)，循环到取空
    S-->>RUN: 累计篇数 / error
    RUN->>D: d.close(appLog)
    D->>D: logQueue.Close() 排空日志
    D->>D: sqlDB.Close() 关连接池
```

文字版：顺序不能反——先停 ticker 并等它退出（避免和 `FlushAllViews` 同时 `TakeBatch`），再循环清空内存，最后才关数据库（否则清空时没有连接可用）。`defer` 是 LIFO，所以这段收尾写在 `defer d.close` **之后**，实际先执行。

## 七、数据轨迹

两篇文章、每篇各访问两次，ticker 每 5s 一次：

| 时刻 | 动作 | counter 内存 | DB `view_count` | 响应 |
|---|---|---|---|---|
| t=0s | `Get p1` | `{p1:1}` | 0 | 1 |
| t=1s | `Get p1` | `{p1:2}` | 0 | 2 |
| t=2s | `Get p2` | `{p1:2, p2:1}` | 0 | 1 |
| t=5s | ticker `FlushViews` | `{}` | p1=2, p2=1 | — |
| t=6s | `Get p1` | `{p1:1}` | 2 | 3 |
| t=10s | ticker `FlushViews` | `{}` | p1=3, p2=1 | — |

要点：DB 值只在 tick 时跳变；响应值 = DB 值 + Pending，所以对用户看起来是连续增长的。

## 八、时间轴与代码锚点

| # | 时刻 | 谁执行 | 动作 | 代码 |
|---|---|---|---|---|
| 1 | 请求进入 | 请求 goroutine | 公开详情查库 | [post.go:98](../service/post.go#L98) |
| 2 | 查到之后 | 请求 goroutine | `Inc` + `Pending`，响应加增量 | [post.go:107-113](../service/post.go#L107-L113) |
| 3 | 任意请求 | 请求 goroutine | `Inc` 写 map，`atomic` 加一 | [counter.go:29-46](../pkg/counter/counter.go#L29-L46) |
| 4 | 每 5s | ticker goroutine | `FlushViews(ctx, 500)` | [app.go:112-123](../internal/app/app.go#L112-L123) |
| 5 | flush 内 | ticker goroutine | `TakeBatch` 取走并清零 | [counter.go:72-99](../pkg/counter/counter.go#L72-L99) |
| 6 | flush 内 | ticker goroutine | 一条 SQL 批量 `UPDATE` | [post.go:224-227](../repository/post.go#L224-L227) |
| 7 | 写库失败 | ticker goroutine | 整批 `Add` 回内存 | [post.go:297-304](../service/post.go#L297-L304) |
| 8 | SIGTERM | app.Run | 停 ticker → `FlushAllViews` | [app.go:52-62](../internal/app/app.go#L52-L62) |
| 9 | 停机清空 | app.Run | 循环 flush 到取空 | [post.go:312-324](../service/post.go#L312-L324) |
| 10 | 装配 | 启动时 | `WithCounter(counter.New())` | [build.go:77](../internal/app/build.go#L77) |
| 11 | 配置 | 启动时 | 间隔 / 超时 / 批量默认 5s / 2s / 500 | [config.go:29-31](../config/config.go#L29-L31) |

## 九、速记

1. **请求不写库**：`Get` 只 `Inc` 内存，写库是 ticker 的事。
2. **响应是估算值**：`DB 值 + Pending`，所以刚访问完立刻能看到自己那一次。
3. **`TakeBatch` 先取走再写**：取走即清零，写库期间的新浏览不会丢也不会重复。
4. **失败必须 `Add` 回去**：值已从内存删掉，不回加就永久丢。
5. **停机顺序不能反**：停 ticker → `FlushAllViews` → 关库；最多丢一个 flush 周期。
