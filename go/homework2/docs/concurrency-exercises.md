# channel 七练（+ 1 个附加题）

目标：把 `pkg/logqueue` 用到的 channel 行为拆成 7 个最小实验，一次只验证一件事。
做完这 7 题，logqueue 里不会有陌生的写法；第 6、7 题直接对应「关闭排空 + 超时」。
第 8 题是附加题：把 homework4 的 `runFileJanitor` 循环（goroutine + ticker + ctx + select）默写一遍，不参与前 7 题。

## 规则

- 代码写在 `chanlab/main.go`，每题一个 `exN()` 函数，替换掉里面的 `TODO(你)`。
- 运行：`go run ./chanlab N`（N 是 1–8）。
- 一次只做一题，跑出输出、确认现象后，再做下一题。
- 做完把输出贴给助手，助手只 review 不代写。
- 提示只给方向，不给完整代码；卡住了先描述「哪一行停住了」。

## 第 1 题：无缓冲 channel 是一个「会合点」

**要求**

1. 建 `ch := make(chan int)`，主 goroutine 先打印「准备发送」。
2. 起一个 goroutine：从 `ch` 收到值后打印「收到」。
3. 主 goroutine 执行 `ch <- 1`，打印「发送完成」。

**观察**：不加 goroutine、直接在主 goroutine 里「先发后收」会怎样？试一次（进程会崩），然后改回来。

**验收**

- 输出里「收到」和「发送完成」谁先谁后？能解释为什么。
- 能说出「先 `ch <- 1` 再 `<-ch`」时进程报的是什么错误。

**和 logqueue 的关系**：`Close()` 里 `<-done` 卡住，就是同一个机制。

## 第 2 题：缓冲容量决定「能不能放进去就走」

**要求**

1. 建 `ch := make(chan int, 1)`。
2. 起一个 goroutine：睡 1 秒，然后 `<-ch` 取走并打印。
3. 主 goroutine：`ch <- 1` 后打印「1 放进去了」；再打印「准备放 2」并记录时间，然后 `ch <- 2`，再记录时间打印「2 也放进去了」。

**观察**：两次发送分别花了多久？用 `time.Since` 打出来。

**验收**

- 第一次发送约 0 秒，第二次约 1 秒，能解释差别。
- 能说出缓冲满了之后，发送方在等什么。

**和 logqueue 的关系**：`New(size)` 的 `size` 就是这里缓冲的长度。

## 第 3 题：`select` + `default` = 不阻塞

**要求**

1. 建 `ch := make(chan int, 1)`，先放一个值把它占满。
2. 写一个 `trySend(ch, v)`：用 `select` 尝试发送，成功打印「放进去了」，失败（走 `default`）打印「满了，丢弃」。
3. 先调用一次（此时满）；再从 `ch` 取走一个；再调用一次。

**验收**

- 第一次走 `default`，第二次成功。
- 能说出：如果把 `default` 删掉，满的时候会发生什么。

**和 logqueue 的关系**：`Enqueue` 的非阻塞投递就是这个结构。

## 第 4 题：`close` + `range` 是「结束信号」

**要求**

1. 建 `ch := make(chan int, 3)`，放 1、2、3，然后 `close(ch)`。
2. 用 `for v := range ch` 打印每个值，循环后打印「range 结束」。
3. 循环结束后再执行 `v, ok := <-ch`，打印 `v` 和 `ok`。

**验收**

- 输出 1、2、3 后正常退出，而不是卡住。
- 最后 `ok` 是 `false`，能解释它代表什么。

**和 logqueue 的关系**：worker 的 `for f := range q.ch` 靠 `close(q.ch)` 结束。

## 第 5 题：`done` 是「等一个事件」

**要求**

1. 建 `done := make(chan struct{})`。
2. 起一个 goroutine：睡 1 秒，然后 `close(done)`。
3. 主 goroutine 记录时间，打印「开始等」，执行 `<-done`，再打印「等到了」和耗时。

**观察**：删掉 goroutine 里的 `close(done)` 再跑一次，会发生什么？

**验收**

- 等待耗时约 1 秒。
- 能说出 `close(done)` 和 `<-done` 各自属于哪个 goroutine、谁在等谁。

**和 logqueue 的关系**：`Close()` 里 `close(q.ch)` + `<-q.done` 的组合。

## 第 6 题：等 done，但不能无限等

**要求**

1. 实现 `waitDone(done <-chan struct{}, timeout time.Duration) bool`：
   - `done` 在 `timeout` 内关闭 → 返回 `true`
   - 超过 `timeout` 仍未关闭 → 返回 `false`
2. `ex6()` 里做两次演示：100ms 后关闭的 done、永不关闭的 done（timeout 200ms），各打印结果和耗时。

**验收**

- 第一组返回 `true`，耗时约 100ms。
- 第二组返回 `false`，耗时约 200ms，而不是永远卡住。
- 能说出 `select` 里 `<-done` 和 `<-time.After(...)` 两个分支分别在等什么。

**和 logqueue 的关系**：`Close()` 的 `<-q.done` 只会无限等；线上 stdout 卡住时进程永远退不出去。这一题就是 5.3 要加的「保底分支」。

## 第 7 题：给队列写一个带超时的 Close

**要求**

1. `NewQueue(size, write)`：建 `ch chan string` 和 `done chan struct{}`，起一个 worker：
   `for line := range ch { write(line) }`，循环结束后 `close(done)`。
2. `Enqueue(line) bool`：`select` 非阻塞投递，满了返回 `false`。
3. `Close(timeout) bool`：先 `close(q.ch)`，再返回 `waitDone(q.done, timeout)`。

**验收**

- writer 正常时：`Close` 返回 `true`，入队的行全部写完。
- writer 卡住时：`Close` 约 `timeout` 后返回 `false`；解除阻塞后 worker 仍会写完剩余行。
- 缓冲为 1、worker 卡住时：第一个 `Enqueue` 成功，占满后下一次返回 `false`。

**和 logqueue 的关系**：这就是 `pkg/logqueue` 的 `Queue` 去掉日志格式化后的最小版本；第 6 题的超时正好补进 `Close`。

## 第 8 题（附加）：可取消的定时清理循环

对应 homework4 任务 8.4 的 `runFileJanitor`。不抄源码，按下面的要求自己写 `ex8()`；写完再和 homework4 的版本对照。

**要求**

1. 建 `ctx, cancel := context.WithCancel(context.Background())`（记得 import `context`）。
2. 起一个 goroutine 跑循环：
   - `ticker := time.NewTicker(200 * time.Millisecond)`，`defer ticker.Stop()`；
   - `for` 里 `select`：`<-ctx.Done()` 就打印「循环退出」并 `return`；`<-ticker.C` 就调用一次 `work(ctx)`。
3. `work(ctx)` 模拟「一轮很慢的清理」：`select` 等 `time.After(2 * time.Second)` 打印「一轮完成」，或等 `<-ctx.Done()` 打印「本轮被取消」并返回 `ctx.Err()`。
4. 主 goroutine 先 `time.Sleep(300 * time.Millisecond)`，再 `cancel()`，然后计时等循环 goroutine 退出（用 `done chan struct{}` 或 `sync.WaitGroup`），打印退出耗时。

**观察**

- 正常写对时：取消后应在毫秒级打印「本轮被取消」+「循环退出」，**不会**出现「一轮完成」；退出耗时远小于 2s。
- 把 `work` 里等 `ctx.Done()` 的分支删掉（只留 `time.After`）再跑：退出耗时会变成约 2s——这就是 homework4 修复前的问题。
- 把父 ctx 去掉、每轮用 `context.Background()` 再生一个：`cancel()` 将完全不起作用，循环永远不退出（记得手动 Ctrl+C）。

**验收**

- 能说出修复前后退出耗时分别是多少。
- 能回答：`cancel()` 之后，是哪个 channel 让 `work` 提前返回的？

**和 homework4 的关系**：`runFileJanitor` + `FileJanitor.RunOnce` 就是本题的正式版；区别只是正式版的 `work` 会查库和删除对象存储。

## 记录

做完每題把运行输出和一句「我观察到了什么」贴到下面（或直接发给助手）。

### 第 1 题

### 第 2 题

### 第 3 题

### 第 4 题

### 第 5 题

### 第 6 题

### 第 7 题

### 第 8 题（附加）
