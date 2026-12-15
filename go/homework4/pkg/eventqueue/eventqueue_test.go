package eventqueue_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/pkg/eventqueue"

	"go.uber.org/goleak"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// 第 1 课正例：Submit 的事件会被 worker 交给 handler。
func TestQueueProcessesAcceptedEvents(t *testing.T) {
	got := make(chan string, 5)
	q := eventqueue.New(8, 1, func(ctx context.Context, ev eventqueue.Event) error {
		got <- ev.Kind
		return nil
	}, discardLogger())

	for i := 0; i < 5; i++ {
		if err := q.Submit(fmt.Sprintf("k-%d", i), eventqueue.Event{Kind: "audit"}); err != nil {
			t.Fatalf("Submit 失败: %v", err)
		}
	}
	_ = q.Close(context.Background())

	for i := 0; i < 5; i++ {
		select {
		case kind := <-got:
			if kind != "audit" {
				t.Fatalf("Kind = %q，期望 audit", kind)
			}
		case <-time.After(time.Second):
			t.Fatalf("只处理了 %d 条，期望 5 条", i)
		}
	}
}

// 第 1 课反例：队列满时 Submit 立即返回 ErrFull，不阻塞。
func TestQueueRejectsWhenFull(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	q := eventqueue.New(1, 1, func(ctx context.Context, ev eventqueue.Event) error {
		if ev.Kind == "block" {
			close(started)
			<-release
		}
		return nil
	}, discardLogger())

	if err := q.Submit("block", eventqueue.Event{Kind: "block"}); err != nil {
		t.Fatalf("Submit block 失败: %v", err)
	}
	<-started // worker 已拿走第一个事件并阻塞

	if err := q.Submit("fill", eventqueue.Event{Kind: "fill"}); err != nil {
		t.Fatalf("填满队列失败: %v", err)
	}
	if err := q.Submit("extra", eventqueue.Event{Kind: "extra"}); !errors.Is(err, eventqueue.ErrFull) {
		t.Fatalf("队列满时 err = %v，期望 ErrFull", err)
	}
	if st := q.Stats(); st.RejectedFull != 1 {
		t.Fatalf("RejectedFull = %d，期望 1", st.RejectedFull)
	}

	close(release)
	_ = q.Close(context.Background())
}

// 第 2a 课：Close 返回时已经入队的事件全部处理完，worker 全部退出。
func TestQueueCloseDrains(t *testing.T) {
	var done atomic.Int64
	q := eventqueue.New(8, 2, func(ctx context.Context, ev eventqueue.Event) error {
		time.Sleep(10 * time.Millisecond)
		done.Add(1)
		return nil
	}, discardLogger())

	for i := 0; i < 6; i++ {
		if err := q.Submit(fmt.Sprintf("k-%d", i), eventqueue.Event{Kind: "audit"}); err != nil {
			t.Fatalf("Submit 失败: %v", err)
		}
	}
	// 第 1 课 Close 不等待；第 2a 课 Close 返回时 6 条必须都完成。
	_ = q.Close(context.Background())

	if got := done.Load(); got != 6 {
		t.Fatalf("Close 返回后完成 %d 条，期望 6 条", got)
	}
	if st := q.Stats(); st.Enqueued != 6 || st.Processed != 6 || st.Pending != 0 || st.Inflight != 0 {
		t.Fatalf("Close 后 Stats = %+v，期望 6 入队 6 处理且无积压", st)
	}
}

// 第 2b 课：重复和并发 Close 不 panic、不死锁。
func TestQueueCloseIdempotent(t *testing.T) {
	q := eventqueue.New(4, 1, func(ctx context.Context, ev eventqueue.Event) error {
		return nil
	}, discardLogger())

	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("第一次 Close = %v，期望 nil", err)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("第二次 Close = %v，期望 nil", err)
	}

	q2 := eventqueue.New(4, 2, func(ctx context.Context, ev eventqueue.Event) error {
		return nil
	}, discardLogger())
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = q2.Close(context.Background())
			}()
		}
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("并发 Close 卡住了")
	}
}

// 第 2b/5a 课：handler 遵守 ctx 时，Close 超时会取消 handler 并等待 worker 退出。
func TestQueueCloseTimeoutCancels(t *testing.T) {
	started := make(chan struct{})
	q := eventqueue.New(4, 1, func(ctx context.Context, ev eventqueue.Event) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}, discardLogger())

	if err := q.Submit("block", eventqueue.Event{Kind: "block"}); err != nil {
		t.Fatalf("Submit 失败: %v", err)
	}
	<-started
	// 第二个事件还在缓冲区，关闭超时时应与在途事件一起计入放弃。
	if err := q.Submit("queued", eventqueue.Event{Kind: "audit"}); err != nil {
		t.Fatalf("Submit 第二个事件失败: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := q.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close 超时返回 %v，期望 DeadlineExceeded", err)
	}
	if st := q.Stats(); st.Abandoned != 2 || st.Pending != 0 || st.Inflight != 0 {
		t.Fatalf("超时关闭后 Stats = %+v，期望放弃 2 条且无在途/积压", st)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("超时取消后再次 Close = %v，期望 nil", err)
	}
}

// 第 3a 课：Close 之后 Submit 返回 ErrClosed，不 panic。
func TestQueueRejectsAfterClose(t *testing.T) {
	q := eventqueue.New(4, 1, func(ctx context.Context, ev eventqueue.Event) error {
		return nil
	}, discardLogger())

	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	if err := q.Submit("k", eventqueue.Event{Kind: "audit"}); !errors.Is(err, eventqueue.ErrClosed) {
		t.Fatalf("关闭后 Submit err = %v，期望 ErrClosed", err)
	}
	if st := q.Stats(); st.RejectedClosed != 1 {
		t.Fatalf("RejectedClosed = %d，期望 1", st.RejectedClosed)
	}
}

// 第 3b 课：同一幂等键在 TTL 内只接受一次，第二次返回 ErrDuplicate 且不执行 handler。
func TestQueueDuplicateKeySkipped(t *testing.T) {
	var count atomic.Int64
	q := eventqueue.New(8, 1, func(ctx context.Context, ev eventqueue.Event) error {
		count.Add(1)
		return nil
	}, discardLogger())

	if err := q.Submit("comment_moderation:1:approved", eventqueue.Event{Kind: "audit"}); err != nil {
		t.Fatalf("第一次 Submit 失败: %v", err)
	}
	if err := q.Submit("comment_moderation:1:approved", eventqueue.Event{Kind: "audit"}); !errors.Is(err, eventqueue.ErrDuplicate) {
		t.Fatalf("重复 Submit err = %v，期望 ErrDuplicate", err)
	}
	if err := q.Submit("comment_moderation:2:approved", eventqueue.Event{Kind: "audit"}); err != nil {
		t.Fatalf("不同 key Submit 失败: %v", err)
	}
	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	if got := count.Load(); got != 2 {
		t.Fatalf("handler 执行 %d 次，期望 2 次", got)
	}
	if st := q.Stats(); st.Duplicates != 1 || st.Processed != 2 {
		t.Fatalf("Stats = %+v，期望 duplicates=1 processed=2", st)
	}
}

// 第 3c 课：去重表满 10000 条后淘汰最早过期项，不会无限增长。
func TestQueueDedupMapBounded(t *testing.T) {
	q := eventqueue.New(10100, 4, func(ctx context.Context, ev eventqueue.Event) error {
		return nil
	}, discardLogger())

	for i := 0; i < 10001; i++ {
		if err := q.Submit(fmt.Sprintf("bounded-%d", i), eventqueue.Event{Kind: "audit"}); err != nil {
			t.Fatalf("第 %d 次 Submit 失败: %v", i, err)
		}
	}

	// 最老的 bounded-0 已被淘汰，可以重新入队。
	if err := q.Submit("bounded-0", eventqueue.Event{Kind: "audit"}); err != nil {
		t.Fatalf("被淘汰的旧 key 重新提交应成功，得到 %v", err)
	}
	// 最新的 bounded-10000 仍在去重表中，视为重复。
	if err := q.Submit("bounded-10000", eventqueue.Event{Kind: "audit"}); !errors.Is(err, eventqueue.ErrDuplicate) {
		t.Fatalf("最新 key 应判重，得到 %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}

// 第 4a 课：前两次失败、第三次成功，总耗时包含 100ms+200ms 退避。
func TestQueueRetriesWithBackoff(t *testing.T) {
	var attempts atomic.Int32
	done := make(chan struct{})
	q := eventqueue.New(4, 1, func(ctx context.Context, ev eventqueue.Event) error {
		if attempts.Add(1) < 3 {
			return errors.New("temporary failure")
		}
		close(done)
		return nil
	}, discardLogger())

	start := time.Now()
	if err := q.Submit("retry-success", eventqueue.Event{Kind: "audit"}); err != nil {
		t.Fatalf("Submit 失败: %v", err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("等待重试成功超时")
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("handler 调用次数 = %d，期望 3", got)
	}
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Fatalf("退避总耗时 = %v，期望至少 300ms 量级", elapsed)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	if st := q.Stats(); st.Retries != 2 || st.Processed != 1 || st.Failed != 0 {
		t.Fatalf("Stats = %+v，期望 retries=2 processed=1 failed=0", st)
	}
}

// 第 4a 课：始终失败时最多尝试 3 次，之后不再重试。
func TestQueueFailsAfterMaxAttempts(t *testing.T) {
	var attempts atomic.Int32
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	q := eventqueue.New(4, 1, func(ctx context.Context, ev eventqueue.Event) error {
		attempts.Add(1)
		return errors.New("always fail")
	}, log)

	start := time.Now()
	payload := "secret@example.com 密码 token 评论正文"
	if err := q.Submit("retry-exhaust", eventqueue.Event{Kind: "comment_moderation_audit", Payload: payload}); err != nil {
		t.Fatalf("Submit 失败: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("handler 调用次数 = %d，期望 3", got)
	}
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Fatalf("退避总耗时 = %v，期望至少 300ms 量级", elapsed)
	}
	if st := q.Stats(); st.Failed != 1 || st.Retries != 2 || st.Processed != 0 {
		t.Fatalf("Stats = %+v，期望 failed=1 retries=2 processed=0", st)
	}
	out := logBuf.String()
	for _, want := range []string{"kind=comment_moderation_audit", "key=retry-exhaust"} {
		if !strings.Contains(out, want) {
			t.Fatalf("失败日志缺少 %q: %s", want, out)
		}
	}
	for _, forbidden := range []string{"secret@example.com", "密码", "token", "评论正文"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("失败日志泄露载荷内容 %q: %s", forbidden, out)
		}
	}
}

// 第 4b 课：handler panic 被恢复并计入失败尝试，重试成功且 worker 继续处理后续事件。
func TestQueueRecoversHandlerPanic(t *testing.T) {
	var calls atomic.Int32
	firstOK := make(chan struct{})
	secondOK := make(chan struct{})
	q := eventqueue.New(4, 1, func(ctx context.Context, ev eventqueue.Event) error {
		if _, ok := ev.Payload.(string); ok && ev.Payload == "second" {
			close(secondOK)
			return nil
		}
		if calls.Add(1) == 1 {
			panic("boom")
		}
		close(firstOK)
		return nil
	}, discardLogger())

	if err := q.Submit("panic-first", eventqueue.Event{Kind: "audit"}); err != nil {
		t.Fatalf("Submit 第一个事件失败: %v", err)
	}
	select {
	case <-firstOK:
	case <-time.After(2 * time.Second):
		t.Fatal("panic 后重试未成功")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("第一个事件 handler 调用次数 = %d，期望 2", got)
	}

	if err := q.Submit("panic-second", eventqueue.Event{Kind: "audit", Payload: "second"}); err != nil {
		t.Fatalf("Submit 第二个事件失败: %v", err)
	}
	select {
	case <-secondOK:
	case <-time.After(2 * time.Second):
		t.Fatal("worker 在 panic 后未继续处理后续事件")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}

// 任务 3.2：1000 个 goroutine 并发提交唯一键，队列容量小于事件数，
// 满时重试；最终 1000 条全部被接受并处理，无丢失无 race。
func TestQueueConcurrentSubmit(t *testing.T) {
	const total = 1000
	var processed atomic.Int64
	q := eventqueue.New(32, 4, func(ctx context.Context, ev eventqueue.Event) error {
		processed.Add(1)
		return nil
	}, discardLogger())

	var wg sync.WaitGroup
	var full atomic.Int64
	start := make(chan struct{})
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			key := fmt.Sprintf("concurrent-%d", i)
			ev := eventqueue.Event{Kind: "audit"}
			for {
				err := q.Submit(key, ev)
				if err == nil {
					return
				}
				if errors.Is(err, eventqueue.ErrFull) {
					full.Add(1)
					runtime.Gosched()
					continue
				}
				t.Errorf("第 %d 个 Submit 意外错误: %v", i, err)
				return
			}
		}(i)
	}
	close(start)
	wg.Wait()

	closeDone := make(chan struct{})
	go func() {
		_ = q.Close(context.Background())
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Close 等待事件处理超时")
	}

	if got := processed.Load(); got != total {
		t.Fatalf("处理数 = %d，期望 %d", got, total)
	}
	st := q.Stats()
	if st.Enqueued != total || st.Processed != total || st.Pending != 0 || st.Inflight != 0 {
		t.Fatalf("Stats = %+v，期望入队/处理各 %d 且无积压", st, total)
	}
	if st.RejectedFull != full.Load() {
		t.Fatalf("Stats.RejectedFull = %d，实际 ErrFull 次数 = %d", st.RejectedFull, full.Load())
	}
}

// 任务 3.2：同键并发提交只接受一次，其余都是重复，handler 只执行一次。
func TestQueueConcurrentDuplicateKey(t *testing.T) {
	const total = 100
	var calls atomic.Int64
	q := eventqueue.New(8, 4, func(ctx context.Context, ev eventqueue.Event) error {
		calls.Add(1)
		return nil
	}, discardLogger())

	var wg sync.WaitGroup
	var accepted, duplicate atomic.Int64
	start := make(chan struct{})
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := q.Submit("same-key", eventqueue.Event{Kind: "audit"})
			switch {
			case err == nil:
				accepted.Add(1)
			case errors.Is(err, eventqueue.ErrDuplicate):
				duplicate.Add(1)
			default:
				t.Errorf("意外错误: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if err := q.Close(context.Background()); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}

	if got := accepted.Load(); got != 1 {
		t.Fatalf("accepted = %d，期望 1", got)
	}
	if got := duplicate.Load(); got != total-1 {
		t.Fatalf("duplicate = %d，期望 %d", got, total-1)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("handler 调用次数 = %d，期望 1", got)
	}
	st := q.Stats()
	if st.Duplicates != total-1 || st.Enqueued != 1 || st.Processed != 1 {
		t.Fatalf("Stats = %+v，期望 duplicates=%d enqueued=1 processed=1", st, total-1)
	}
}

// 任务 3.2 / 生命周期：Close 返回后不残留 worker 或 runner goroutine。
func TestQueueNoGoroutineLeak(t *testing.T) {
	defer goleak.VerifyNone(t)

	q := eventqueue.New(32, 3, func(ctx context.Context, ev eventqueue.Event) error {
		return nil
	}, discardLogger())
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = q.Close(ctx)
	}()
	for i := 0; i < 10; i++ {
		if err := q.Submit(fmt.Sprintf("leak-%d", i), eventqueue.Event{Kind: "audit"}); err != nil {
			t.Fatalf("Submit 失败: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := q.Close(ctx); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}
