package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeJanitorRunner 记录被调次数，第一次执行时通过 first 通知测试。
type fakeJanitorRunner struct {
	mu    sync.Mutex
	calls int
	first chan struct{}
	once  sync.Once
}

func (f *fakeJanitorRunner) RunOnce(context.Context, time.Time) (int, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	f.once.Do(func() { close(f.first) })
	return 0, nil
}

func (f *fakeJanitorRunner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestRunFileJanitorStopsOnSignal(t *testing.T) {
	runner := &fakeJanitorRunner{first: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		runFileJanitor(ctx, runner, 10*time.Millisecond, testLogger())
		close(done)
	}()

	select {
	case <-runner.first:
	case <-time.After(2 * time.Second):
		t.Fatal("janitor 未在超时内执行第一轮")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel 后 janitor 未退出")
	}

	// done 之后循环已经返回，不应再触发 RunOnce。
	afterStop := runner.callCount()
	time.Sleep(30 * time.Millisecond)
	if got := runner.callCount(); got != afterStop {
		t.Fatalf("退出后又执行了 %d 轮", got-afterStop)
	}
}

// blockingJanitorRunner 的 RunOnce 一直阻塞到 ctx 被取消，
// 模拟停机时正卡在数据库/对象存储调用里的那一轮。
type blockingJanitorRunner struct {
	entered chan struct{}
	once    sync.Once
	err     error
}

func (b *blockingJanitorRunner) RunOnce(ctx context.Context, _ time.Time) (int, error) {
	b.once.Do(func() { close(b.entered) })
	<-ctx.Done()
	b.err = ctx.Err()
	return 0, ctx.Err()
}

// TestRunFileJanitorCancelsInFlightRound 8.4：停机时要取消在途轮次，
// 不能一直等到该轮 30s 超时才退出。
func TestRunFileJanitorCancelsInFlightRound(t *testing.T) {
	runner := &blockingJanitorRunner{entered: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))

	done := make(chan struct{})
	go func() {
		runFileJanitor(ctx, runner, 5*time.Millisecond, log)
		close(done)
	}()

	select {
	case <-runner.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("janitor 未在超时内进入 RunOnce")
	}

	// 和 SIGTERM 路径一样：先取消父 ctx，再等待 goroutine 退出。
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("取消后 janitor 仍在等在途轮次，没有随 ctx 退出")
	}

	if runner.err == nil {
		t.Fatal("在途轮次的 ctx 没有被取消，RunOnce 等到了 30s 超时")
	}
	if got := logBuf.String(); strings.Contains(got, "清理过期上传失败") {
		t.Fatalf("停机取消被记成了失败日志: %s", got)
	}
}

func TestRunFileJanitorNilReturnsImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		runFileJanitor(ctx, nil, time.Hour, testLogger())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("nil janitor 应立即返回")
	}
}
