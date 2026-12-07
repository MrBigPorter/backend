package app

import (
	"context"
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
	stop := make(chan struct{})
	done := make(chan struct{})

	go func() {
		runFileJanitor(stop, runner, 10*time.Millisecond, testLogger())
		close(done)
	}()

	select {
	case <-runner.first:
	case <-time.After(2 * time.Second):
		t.Fatal("janitor 未在超时内执行第一轮")
	}

	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stop 后 janitor 未退出")
	}

	// done 之后循环已经返回，不应再触发 RunOnce。
	afterStop := runner.callCount()
	time.Sleep(30 * time.Millisecond)
	if got := runner.callCount(); got != afterStop {
		t.Fatalf("退出后又执行了 %d 轮", got-afterStop)
	}
}

func TestRunFileJanitorNilReturnsImmediately(t *testing.T) {
	done := make(chan struct{})
	go func() {
		runFileJanitor(make(chan struct{}), nil, time.Hour, testLogger())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("nil janitor 应立即返回")
	}
}
