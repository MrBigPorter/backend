# 迭代 2 基础设施学习笔记

每个任务三行：**解决什么 / 怎么做 / 被问到怎么讲**。照着复习，不用重看代码。

## 5.1 浏览量计数器 `pkg/counter`

- **解决什么**：热点文章每次访问都 `UPDATE posts SET view_count = view_count + 1` 会抢同一行锁，并发一高就排队。先在内存里攒，再定时批量落库。
- **怎么做**：`map[uint]*atomic.Int64` 存每篇文章的待落库增量，`sync.RWMutex` 保护 map；`Inc` 查不到就新建；`Pending` 只读不扣；`TakeBatch` 用 `Swap(0)` 读出并清零、再删 key；`Add` 只接受正数，用于 flush 失败回加。
- **被问到怎么讲**：两级并发安全——map 结构用读写锁（读读并发、读写互斥），计数值用原子操作；flush 失败整批 `Add` 回去，所以不丢不重；进程被 `kill -9` 最多丢一个 flush 周期（≤5s），计数是近似值。

## 5.8 请求超时与后台批处理配置

- **解决什么**：超时、flush 周期、批量大小、日志队列容量这些「运维参数」不能写死在代码里，要能按环境调整。
- **怎么做**：`Config` 加 5 个字段 + `SetDefault`（3s/5s/2s/500/1024）+ 启动校验（`RequestTimeout` 必须在 `(0, 10s)`，其余 `> 0`）；Viper 的 `AutomaticEnv` + 下划线替换让 `REQUEST_TIMEOUT` 覆盖 yaml。
- **被问到怎么讲**：为什么 `RequestTimeout` 必须小于 10s——进程优雅关闭最多等 10s，请求超时比它还长就等不到 504 写回；为什么小于 15s 是次要条件——10s 更严格，校验它即可。非法值在启动时失败，而不是运行中才出问题。

## 5.4 异步日志队列 `pkg/logqueue`

- **解决什么**：访问日志同步写会拖慢请求；改成「请求只入队、worker 后台写」，队列有界，满了丢弃并计数，保证请求延迟稳定。
- **怎么做**：`chan func()` 容量来自 `log_queue_size`；`Enqueue` 用 `select` 非阻塞投递，`default` 分支 `dropped+1`；单 worker `for f := range ch { f() }`；`Close` 先 `close(ch)` 再 `<-done`，等剩余任务全部执行完。
- **被问到怎么讲**：两个 channel 各管一件事——`ch` 传任务（请求 → worker），`done` 传退出信号（worker → Close）；为什么丢弃而不是阻塞/无限扩容——访问日志可放弃，宁可少日志也不能让请求变慢或内存爆掉，丢弃计数暴露给监控。

### 5.4 全流程图解

```
                        ┌──────────── 进程启动 ────────────┐
                        │ New(1024)                        │
                        │   ch   = make(chan func(), 1024) │
                        │   done = make(chan struct{})     │
                        │   go worker() ───────────┐       │
                        └──────────────────────────│───────┘
                                                   ▼
每个请求 goroutine                        ┌─────────────────────┐
┌──────────────────┐    Enqueue(f)        │  worker goroutine   │
│ AccessLog 中间件  │ ───────────────────► │  for f := range ch {│
└──────────────────┘   select 非阻塞       │      f()            │ ← 真正写日志
        │                                 │  }                  │
        │ 队列满（default）                 │  close(done)        │
        ▼                                 └──────────┬──────────┘
  dropped.Add(1)                                   │ 退出
  立即返回，不等待                                  │
                                                   │
┌──────────────────┐    close(ch)                  │
│ 关闭流程 Close()  │ ──────────────────────────────┘
│  <-done 等退出    │ ◄──────── done 关闭 ──────────┘
└──────────────────┘
```

按时间顺序：

1. **启动**：`New` 建好 `ch`、`done`，起一个 worker；worker 阻塞在 `range` 上等任务
2. **请求来**：`Enqueue` 的 `select` 命中 `case q.ch <- f`，函数进队列，请求立刻继续
3. **队列满**：`select` 走 `default`，`dropped + 1`，函数丢弃，请求照样立刻返回
4. **消费**：worker 从 `ch` 取到 `f`，执行 `f()` 写日志
5. **关闭**：`Close` 先 `close(ch)`，worker 把剩余任务执行完、`range` 结束、`close(done)`，`Close` 的 `<-done` 返回

两个 channel 的分工：`ch` 搬运任务，`done` 通知「worker 已经下班」。
