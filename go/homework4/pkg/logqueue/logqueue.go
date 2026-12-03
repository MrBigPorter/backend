package logqueue

import "sync/atomic"

// 全流程图（和代码一起看）：
//
//	                        ┌──────────── 进程启动 ────────────┐
//	                        │ New(size)                        │
//	                        │   ch   = make(chan func(), size) │
//	                        │   done = make(chan struct{})     │
//	                        │   go worker() ───────────┐       │
//	                        └──────────────────────────│───────┘
//	                                                   ▼
//	每个请求 goroutine                        ┌─────────────────────┐
//	┌──────────────────┐    Enqueue(f)        │  worker goroutine   │
//	│ AccessLog 中间件  │ ───────────────────► │  for f := range ch {│
//	└──────────────────┘   select 非阻塞       │      f()            │ ← 真正写日志
//	        │                                 │  }                  │
//	        │ 队列满（default）                 │  close(done)        │
//	        ▼                                 └──────────┬──────────┘
//	  dropped.Add(1)                                   │ 退出
//	  立即返回，不等待                                  │
//	                                                   │
//	┌──────────────────┐    close(ch)                  │
//	│ 关闭流程 Close()  │ ──────────────────────────────┘
//	│  <-done 等退出    │ ◄──────── done 关闭 ──────────┘
//	└──────────────────┘
//
// 按时间顺序：
//  1. 启动：New 建好 ch、done，起一个 worker；worker 阻塞在 range 上等任务
//  2. 请求来：Enqueue 的 select 命中 case q.ch <- f，函数进队列，请求立刻继续
//  3. 队列满：select 走 default，dropped + 1，函数丢弃，请求照样立刻返回
//  4. 消费：worker 从 ch 取到 f，执行 f() 写日志
//  5. 关闭：Close 先 close(ch)，worker 把剩余任务执行完、range 结束、close(done)，
//     Close 的 <-done 返回
//
// 两个 channel 的分工：ch 搬运任务，done 通知「worker 已经下班」。
//
// 三个设计问答：
//   - 存什么：待执行的日志函数 func()。用 channel 而不是切片——多个请求 goroutine
//     同时投递，channel 自带并发安全；而且有界容量支持“满了立刻丢弃”。
//   - 谁写谁读：每个请求 goroutine 调 Enqueue（多写）；唯一的 worker goroutine 调 f()
//     （单读，保证顺序）。
//   - 谁关：进程收到 SIGTERM、HTTP 停止接收新请求之后，由关闭流程调 Close；
//     close 之后不允许再 Enqueue，否则 send on closed channel panic。
type Queue struct {
	ch      chan func()
	dropped atomic.Int64
	done    chan struct{}
}

// New 创建队列并启动唯一的 worker；size 来自配置 log_queue_size（默认 1024）。
func New(size int) *Queue {
	q := &Queue{
		ch:   make(chan func(), size),
		done: make(chan struct{}),
	}
	go q.worker()
	return q
}

// Enqueue 非阻塞投递：队列满时丢弃并计数，绝不阻塞调用方。
func (q *Queue) Enqueue(f func()) bool {
	// TODO(你): 用 select 做非阻塞投递
	//   case q.ch <- f:   // 投递成功
	//   default:          // 队列满：dropped 加一，然后返回
	select {
	//放进队列
	case q.ch <- f:
		return true
	default:
		q.dropped.Add(1) // 满了，丢掉
		return false
	}

}

// Dropped 返回累计丢弃条数。
func (q *Queue) Dropped() int64 {
	// TODO(你): 原子读 dropped
	return q.dropped.Load()
}

// Close 关闭队列，并等待 worker 把剩余任务全部执行完。
// 只能在停止接收新请求之后调用，且全局只调一次。
func (q *Queue) Close() {
	// TODO(你): close(q.ch) 之后等 <-q.done，保证返回时日志已经写完
	close(q.ch)
	<-q.done
}

// worker 唯一的消费者：按投递顺序执行函数，直到 channel 关闭且取空。
func (q *Queue) worker() {
	// TODO(你): for f := range q.ch { f() }
	//   循环结束后 close(q.done)，告诉 Close “我已经退出了”
	for f := range q.ch {
		f()
	}
	close(q.done)
}
