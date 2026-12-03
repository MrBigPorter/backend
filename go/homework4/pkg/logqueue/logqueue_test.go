package logqueue_test

import (
	"sync"
	"testing"
	"time"

	"blog/pkg/logqueue"
)

// 正常情况：投递 N 条，Close 返回时全部执行完，且按投递顺序（单 worker）。
func TestQueueDeliversAll(t *testing.T) {
	q := logqueue.New(8)

	var (
		mu  sync.Mutex
		got []int
	)
	for i := 0; i < 5; i++ {
		i := i
		q.Enqueue(func() {
			mu.Lock()
			got = append(got, i)
			mu.Unlock()
		})
	}
	q.Close()

	if len(got) != 5 {
		t.Fatalf("执行了 %d 条，期望 5", len(got))
	}
	for i, v := range got {
		if v != i {
			t.Fatalf("第 %d 条执行的是 %d，期望按投递顺序 %d", i, v, i)
		}
	}
	if d := q.Dropped(); d != 0 {
		t.Fatalf("未满时 Dropped = %d，期望 0", d)
	}
}

// 队列满时：Enqueue 立即返回（不阻塞），并累计丢弃数。
func TestQueueDropsWhenFull(t *testing.T) {
	q := logqueue.New(1)

	// 先让 worker 卡住，保证队列不会在测试期间被消费。
	started := make(chan struct{})
	release := make(chan struct{})
	q.Enqueue(func() {
		close(started)
		<-release
	})
	<-started // worker 已拿到第一个任务，现在阻塞着

	q.Enqueue(func() {}) // 容量 1，这一条占满队列
	q.Enqueue(func() {}) // 这一条必须被丢弃

	if d := q.Dropped(); d != 1 {
		t.Fatalf("队列满后 Dropped = %d，期望 1", d)
	}

	// 再投一条，仍然不阻塞、继续计数。
	done := make(chan struct{})
	go func() {
		q.Enqueue(func() {})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("队列满时 Enqueue 阻塞了")
	}
	if d := q.Dropped(); d != 2 {
		t.Fatalf("再次投递后 Dropped = %d，期望 2", d)
	}

	close(release)
	q.Close() // 关闭后 worker 应把队列里剩下的执行完再退出
}

// 并发投递：容量足够时一条不丢。
func TestQueueConcurrentEnqueue(t *testing.T) {
	const (
		producers = 50
		per       = 40
	)
	total := producers * per
	q := logqueue.New(total) // 容量等于总数，保证不会因为排队而丢弃

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		ran int
	)
	for i := 0; i < producers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < per; j++ {
				q.Enqueue(func() {
					mu.Lock()
					ran++
					mu.Unlock()
				})
			}
		}()
	}
	wg.Wait()
	q.Close()

	if ran != total {
		t.Fatalf("执行了 %d 条，期望 %d", ran, total)
	}
	if d := q.Dropped(); d != 0 {
		t.Fatalf("容量足够时 Dropped = %d，期望 0", d)
	}
}
