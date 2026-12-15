package eventqueue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Submit 的三种拒绝原因，调用方可用 errors.Is 判断。
var (
	ErrFull      = errors.New("event queue full")
	ErrClosed    = errors.New("event queue closed")
	ErrDuplicate = errors.New("duplicate event")
)

const (
	dedupTTL    = 10 * time.Minute // 同一幂等键在 TTL 内只接受一次
	dedupMax    = 10000            // 去重表最大条目数，防止无限增长
	maxAttempts = 3                // 单个事件最多尝试次数（首次 + 2 次重试）
	retryBase   = 100 * time.Millisecond
	retryMax    = 1 * time.Second
)

// Event 是异步事件：Kind 表示事件类型，Payload 由 handler 解释。
type Event struct {
	Kind    string
	Payload any
}

// Handler 处理一条事件；返回错误或 panic 都会按失败重试。
type Handler func(ctx context.Context, ev Event) error

// queuedEvent 是 channel 里实际传输的元素，额外携带幂等键用于日志。
type queuedEvent struct {
	key string
	ev  Event
}

// Queue 是进程内有界异步事件队列。
type Queue struct {
	// ch 是有界缓冲区；满了 Submit 直接返回 ErrFull。
	ch      chan queuedEvent
	handler Handler
	log     *slog.Logger

	// wg 跟踪所有 worker；runner 在 wg 归零后关闭 done。
	wg        sync.WaitGroup
	done      chan struct{}
	closeOnce sync.Once

	// mu 同时保护 closed、dedup 和向 ch 发送，保证关闭与提交不竞态。
	mu     sync.Mutex
	closed bool
	// dedup 记录幂等键 -> 过期时间。
	dedup map[string]time.Time

	// ctx 传给 handler 与重试等待；Close 超时时 cancel。
	ctx    context.Context
	cancel context.CancelFunc

	// 统计计数均用原子操作，供 Stats / Prometheus 读取。
	enqueued       atomic.Int64
	processed      atomic.Int64
	retries        atomic.Int64
	failed         atomic.Int64
	duplicates     atomic.Int64
	rejectedFull   atomic.Int64
	rejectedClosed atomic.Int64
	abandoned      atomic.Int64
	// inflight 是当前正在执行 handler 的事件数。
	inflight    atomic.Int64
	abandonOnce sync.Once
}

// Stats 是队列计数与当前深度的快照，供指标和测试读取。
type Stats struct {
	Enqueued       int64
	Processed      int64
	Retries        int64
	Failed         int64
	Duplicates     int64
	RejectedFull   int64
	RejectedClosed int64
	Abandoned      int64
	Pending        int
	Inflight       int
}

// New 创建有界队列并启动 worker goroutine。
func New(queueSize, workers int, handler Handler, log *slog.Logger) *Queue {
	q := &Queue{
		handler: handler,
		log:     log,
	}

	q.ctx, q.cancel = context.WithCancel(context.Background())
	q.dedup = make(map[string]time.Time)

	q.done = make(chan struct{})
	q.ch = make(chan queuedEvent, queueSize)
	for i := 0; i < workers; i++ {
		q.wg.Add(1)
		go func() {
			defer q.wg.Done()
			q.worker()
		}()
	}

	// 所有 worker 退出后关闭 done，Close 通过它知道排空已完成。
	go func() {
		q.wg.Wait()
		close(q.done)
	}()
	return q
}

// Submit 非阻塞提交事件；队列满、已关闭或重复键时立即返回错误。
func (q *Queue) Submit(key string, ev Event) error {
	// 锁内检查 closed 并发送，防止 Close 关 channel 时并发发送导致 panic。
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.closed {
		q.rejectedClosed.Add(1)
		q.logRejected("closed", key, ev)
		return ErrClosed
	}

	// 幂等检查：TTL 内重复返回 ErrDuplicate；过期则删除后允许重新提交。
	now := time.Now()
	if exp, ok := q.dedup[key]; ok {
		if exp.After(now) {
			q.duplicates.Add(1)
			q.logRejected("duplicate", key, ev)
			return ErrDuplicate
		}
		delete(q.dedup, key)
	}

	// select + default：能立刻放入 channel 才入队，否则直接返回 ErrFull。
	select {
	case q.ch <- queuedEvent{key: key, ev: ev}:
		if len(q.dedup) >= dedupMax {
			q.evictDedup(now)
		}
		q.dedup[key] = now.Add(dedupTTL)
		q.enqueued.Add(1)
		return nil
	default:
		q.rejectedFull.Add(1)
		q.logRejected("full", key, ev)
		return ErrFull
	}
}

// logRejected 只记录原因、事件类型和幂等键，不打印载荷内容。
func (q *Queue) logRejected(reason, key string, ev Event) {
	if q.log == nil {
		return
	}
	q.log.Warn("event rejected",
		"reason", reason, "kind", ev.Kind, "key", key)
}

// worker 循环取事件；ctx 被取消或 channel 关闭后退出。
func (q *Queue) worker() {
	for {
		select {
		case <-q.ctx.Done():
			return
		case item, ok := <-q.ch:
			if !ok {
				return
			}
			q.process(item)
		}
	}
}

// Close 停止接收新事件并等待已接受事件处理完。
// ctx 到期时会取消 handler 的 ctx、等 worker 退出并返回 ctx.Err()。
func (q *Queue) Close(ctx context.Context) error {
	// closeOnce 保证 channel 只关一次，重复/并发 Close 安全。
	q.closeOnce.Do(func() {
		q.mu.Lock()
		q.closed = true
		close(q.ch)
		q.mu.Unlock()
	})

	select {
	case <-q.done:
		// 所有 worker 已正常排空退出。
		q.cancel()
		return nil
	case <-ctx.Done():
		// 超时：先取消让阻塞中的 handler/重试等待退出，再等 worker 结束。
		q.cancel()
		q.wg.Wait()
		q.abandonOnce.Do(func() {
			// worker 已全部退出，把缓冲区里没被取走的事件也计入放弃。
			for range q.ch {
				q.abandoned.Add(1)
			}
		})
		return ctx.Err()
	}
}

// evictDedup 在去重表满时淘汰记录：先清所有过期项，仍满则删最早过期的。
// 调用方必须持有 q.mu。
func (q *Queue) evictDedup(now time.Time) {
	for k, exp := range q.dedup {
		if !exp.After(now) {
			delete(q.dedup, k)
		}
	}

	if len(q.dedup) < dedupMax {
		return
	}

	var oldestKey string
	var oldest time.Time
	for k, exp := range q.dedup {
		if oldestKey == "" || exp.Before(oldest) {
			oldestKey = k
			oldest = exp
		}
	}
	delete(q.dedup, oldestKey)
}

// process 执行单个事件：失败或 panic 时指数退避重试，最多 maxAttempts 次。
func (q *Queue) process(item queuedEvent) {
	q.inflight.Add(1)
	defer q.inflight.Add(-1)

	backoff := retryBase
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		// 关闭超时已取消：不再尝试，当前事件计入放弃。
		if q.ctx.Err() != nil {
			q.abandoned.Add(1)
			return
		}

		err := q.callHandler(q.ctx, item.ev)
		if err == nil {
			q.processed.Add(1)
			return
		}
		if q.ctx.Err() != nil {
			q.abandoned.Add(1)
			return
		}
		if attempt == maxAttempts {
			q.failed.Add(1)
			if q.log != nil {
				q.log.Error("event handler failed",
					"kind", item.ev.Kind, "key", item.key, "error", err)
			}
			return
		}

		// 退避等待可被关闭取消；只有真正进入下一次尝试才计一次 retry。
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
			q.retries.Add(1)
		case <-q.ctx.Done():
			timer.Stop()
			q.abandoned.Add(1)
			return
		}

		backoff *= 2
		if backoff > retryMax {
			backoff = retryMax
		}
	}
}

// Stats 返回累计计数和当前队列深度的快照。
func (q *Queue) Stats() Stats {
	return Stats{
		Enqueued:       q.enqueued.Load(),
		Processed:      q.processed.Load(),
		Retries:        q.retries.Load(),
		Failed:         q.failed.Load(),
		Duplicates:     q.duplicates.Load(),
		RejectedFull:   q.rejectedFull.Load(),
		RejectedClosed: q.rejectedClosed.Load(),
		Abandoned:      q.abandoned.Load(),
		Pending:        len(q.ch),
		Inflight:       int(q.inflight.Load()),
	}
}

// callHandler 捕获 handler 的 panic 并转成 error，避免 worker 直接退出。
func (q *Queue) callHandler(ctx context.Context, ev Event) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("event handler panic: %v", r)
		}
	}()
	return q.handler(ctx, ev)
}
