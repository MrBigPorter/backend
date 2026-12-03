# defer / panic / context 五练

目标：把 homework4 中间件反复用到的三个机制拆成 5 个小实验：
`defer` 的执行时机、`panic` 的栈展开与 `recover`、`context` 的取消传播。
做完这 5 题，再回看 `middleware/recovery.go` 和 `middleware/timeout.go` 应该没有陌生写法。

## 规则

- 代码写在 `middlewarelab/main.go`，每题一个 `exN()` 函数，替换掉里面的 `TODO(你)`。
- 运行：`go run ./middlewarelab N`（N 是 1–5）。
- 一次只做一题，跑出输出、确认现象后，再做下一题。
- 做完把输出贴给助手，助手只 review 不代写。
- 有的题会让进程崩溃（退出码 2），那是题目要你观察的现象，不是做错了。

## 第 1 题：`defer` 是「函数返回前」执行，且后进先出

**要求**

1. 写 `func order()`：依次 `defer` 打印 `A`、`defer` 打印 `B`，然后直接打印 `C`。
2. 写 `func addOne() (n int)`：`n = 1`，再 `defer func() { n++ }()`，最后 `return`。
3. `main` 里调用两者，打印 `addOne()` 的返回值。

**观察**：`order()` 的输出是 `C B A` 还是 `A B C`？`addOne()` 返回 1 还是 2？

**验收**

- 能说出 `defer` 的注册顺序（写代码的顺序）和执行顺序（后进先出）。
- 能解释为什么 `defer` 能改掉命名返回值 `n`。

**和中间件的关系**：`Timeout` 里 `defer cancel()` 就是靠这个保证「无论怎么返回都释放」。

## 第 2 题：`panic` 之后，普通语句被跳过，只有 `defer` 执行

**要求**

1. 写 `func boom()`：`defer` 打印 `boom 的 defer`，然后 `panic("炸了")`，再打印一行「不会执行」。
2. `main`：调用 `boom()`，然后打印 `main 结束`。

**观察**：哪几行打印了？程序是正常结束还是崩溃？`go run` 的退出码是多少（`echo $?`）？

**验收**

- 能说出「不会执行」和「main 结束」为什么都没打印。
- 能描述栈展开：panic 发生后，函数一层层往回弹，普通语句跳过，只跑沿途的 `defer`。

**和中间件的关系**：`recovery.go` 为什么必须把 `defer` 写在 `c.Next()` 之前。

## 第 3 题：`recover` 接住 panic，函数「正常返回」

**要求**

1. 在 `main`（或包一层 `callBoom()`）里加：
   `defer func() { if r := recover(); r != nil { fmt.Println("接住了:", r) } }()`
2. 再调用 `boom()`，观察 `main 结束` 是否打印。
3. 变体：把 `recover()` 写成 `boom()` 之后的一条普通语句（不在 defer 里），看它返回什么。

**观察**：`boom()` 里 panic 后面那行会执行吗？接住之后执行点在哪？

**验收**

- 能解释 `recover()` 为什么只能在 `defer` 里用。
- 能说明接住后是「函数正常 return」，不是「从 panic 处继续跑」。
- 能说出 Gin 里为什么 recover 之后还要 `c.Abort()`。

**和中间件的关系**：`middleware/recovery.go:21-43` 的整个结构。

## 第 4 题：一个 goroutine 的 panic，外层 recover 接不住

**要求**

1. `main` 里加 `defer recover`，然后 `go func() { panic("goroutine 炸了") }()`。
2. `main` 用 `time.Sleep(time.Second)` 等一会儿。
3. 观察进程是否崩溃、`main` 的 recover 有没有接手。

**观察**：`接住了` 打印了吗？退出码是多少？

**验收**

- 能说出「每个 goroutine 有自己的栈，recover 只对当前 goroutine 有效」。
- 能给出修法：在 goroutine 内部自己 `defer recover`。

**和中间件的关系**：handler 里 `go func()` 抛的 panic 不会被 Recovery 中间件兜住，worker 里要自己兜底。

## 第 5 题：`context` 超时是「通知」，不是「强杀」

**要求**

1. `ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)`，`defer cancel()`。
2. 起一个 goroutine 模拟下游：`select { case <-ctx.Done(): 打印 ctx.Err() 和耗时; case <-time.After(5 * time.Second): }`。
3. `main` 里 `<-ctx.Done()`，打印自己的耗时和 `ctx.Err()`。
4. 变体：把下游换成 `time.Sleep(300 * time.Millisecond)`（完全不看 ctx），再跑一次对比。

**观察**：尊重 ctx 的下游多久返回？忽略 ctx 的下游多久返回？两者父 context 都是 100ms 到期。

**验收**

- 能解释 `DeadlineExceeded` 是谁设置的。
- 能说出为什么「超时中间件不能强杀 handler」，以及 handler 要怎么配合（把 ctx 传下去、长循环里检查 `ctx.Done()`）。

**和中间件的关系**：`middleware/timeout.go` 注入 deadline，`db.WithContext(ctx)` 让数据库查询也响应取消。

## 记录

做完每题把运行输出和一句「我观察到了什么」贴到下面（或直接发给助手）。

### 第 1 题

### 第 2 题

### 第 3 题

### 第 4 题

### 第 5 题
