package counter_test

import (
	"sync"
	"testing"

	"blog/pkg/counter"
)

// 基础读写：Inc 累加，Pending 只读不扣减，未知 id 返回 0。
func TestCounterIncAndPending(t *testing.T) {
	c := counter.New()

	if got := c.Pending(1); got != 0 {
		t.Fatalf("未知 id 的 Pending = %d，期望 0", got)
	}
	c.Inc(1)
	c.Inc(1)
	c.Inc(1)
	if got := c.Pending(1); got != 3 {
		t.Fatalf("Pending(1) = %d，期望 3", got)
	}
	if got := c.Pending(2); got != 0 {
		t.Fatalf("不同 id 不应串值，Pending(2) = %d", got)
	}
}

// 并发 Inc 不丢：100 goroutine × 1000 次。
func TestCounterConcurrentInc(t *testing.T) {
	c := counter.New()

	const goroutines, rounds = 100, 1000
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				c.Inc(1)
			}
		}()
	}
	wg.Wait()

	want := int64(goroutines * rounds)
	if got := c.Pending(1); got != want {
		t.Fatalf("并发 Inc 后 Pending = %d，期望 %d", got, want)
	}
}

// 1 万个 goroutine 同时给同一篇文章 +1：分片计数不能丢，
// Pending 必须精确等于 10000，TakeBatch 一次取走 10000 后清零。
func TestCounterConcurrent10000(t *testing.T) {
	c := counter.New()

	const n = 10000
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			c.Inc(1)
		}()
	}
	wg.Wait()

	if got := c.Pending(1); got != n {
		t.Fatalf("1 万并发后 Pending(1) = %d，期望 %d", got, n)
	}
	batch := c.TakeBatch(10)
	if batch[1] != n {
		t.Fatalf("TakeBatch[1] = %d，期望 %d", batch[1], n)
	}
	if got := c.Pending(1); got != 0 {
		t.Fatalf("取走后 Pending(1) = %d，期望 0", got)
	}
}

// TakeBatch 取走全部并清空对应 pending；取完再取得到空 map。
func TestCounterTakeBatch(t *testing.T) {
	c := counter.New()
	for i := 0; i < 5; i++ {
		c.Inc(1)
	}
	for i := 0; i < 3; i++ {
		c.Inc(2)
	}

	batch := c.TakeBatch(10)
	if len(batch) != 2 || batch[1] != 5 || batch[2] != 3 {
		t.Fatalf("TakeBatch = %v，期望 map[1:5 2:3]", batch)
	}
	if got := c.Pending(1); got != 0 {
		t.Fatalf("取走后 Pending(1) = %d，期望 0", got)
	}
	if got := c.Pending(2); got != 0 {
		t.Fatalf("取走后 Pending(2) = %d，期望 0", got)
	}

	if again := c.TakeBatch(10); len(again) != 0 {
		t.Fatalf("取完再取 = %v，期望空 map", again)
	}
}

// limit 限制单次最多取几个 id；剩下的留在 pending 里等下一轮。
func TestCounterTakeBatchLimit(t *testing.T) {
	c := counter.New()
	for id := uint(1); id <= 3; id++ {
		c.Inc(id)
	}

	batch := c.TakeBatch(2)
	if len(batch) != 2 {
		t.Fatalf("TakeBatch(2) 返回 %d 个 id，期望 2：%v", len(batch), batch)
	}
	var remaining int64
	for id := uint(1); id <= 3; id++ {
		remaining += c.Pending(id)
	}
	if remaining != 1 {
		t.Fatalf("取走 2 个后剩余 pending = %d，期望 1", remaining)
	}

	rest := c.TakeBatch(10)
	if len(rest) != 1 {
		t.Fatalf("第二轮应取到 1 个 id，实际 %v", rest)
	}
}

// limit <= 0 视为不取任何内容，pending 原样保留。
func TestCounterTakeBatchNonPositiveLimit(t *testing.T) {
	c := counter.New()
	c.Inc(1)

	if got := c.TakeBatch(0); len(got) != 0 {
		t.Fatalf("TakeBatch(0) = %v，期望空 map", got)
	}
	if got := c.Pending(1); got != 1 {
		t.Fatalf("TakeBatch(0) 不应扣减，Pending(1) = %d", got)
	}
}

// flush 失败时用 Add 把整批加回去，计数不丢不重。
func TestCounterAddRestoresTakenBatch(t *testing.T) {
	c := counter.New()
	c.Inc(7)
	c.Inc(7)

	batch := c.TakeBatch(10)
	for id, delta := range batch {
		c.Add(id, delta)
	}

	if got := c.Pending(7); got != 2 {
		t.Fatalf("回加后 Pending(7) = %d，期望 2", got)
	}
}

// Add 只接受正数：0 和负数忽略，避免计数变负。
func TestCounterAddIgnoresNonPositive(t *testing.T) {
	c := counter.New()

	c.Add(1, -5)
	if got := c.Pending(1); got != 0 {
		t.Fatalf("Add(-5) 后 Pending(1) = %d，期望 0", got)
	}
	c.Add(1, 0)
	if got := c.Pending(1); got != 0 {
		t.Fatalf("Add(0) 后 Pending(1) = %d，期望 0", got)
	}
}

// Inc 与 TakeBatch 并发时不能丢计数：
// 所有被取走的增量 + 最后剩下的 pending 必须等于总 Inc 次数。
func TestCounterConcurrentTakeBatchNoLoss(t *testing.T) {
	c := counter.New()

	const (
		writers = 50
		rounds  = 200
		ids     = 5
	)
	want := int64(writers * rounds)

	done := make(chan struct{})
	drainDone := make(chan struct{})
	var taken int64

	go func() {
		defer close(drainDone)
		for {
			select {
			case <-done:
				for _, delta := range c.TakeBatch(1000) {
					taken += delta
				}
				return
			default:
				for _, delta := range c.TakeBatch(1000) {
					taken += delta
				}
			}
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				c.Inc(uint(j%ids + 1))
			}
		}()
	}
	wg.Wait()
	close(done)
	<-drainDone

	var pending int64
	for id := uint(1); id <= ids; id++ {
		pending += c.Pending(id)
	}
	if got := taken + pending; got != want {
		t.Fatalf("taken(%d) + pending(%d) = %d，期望 %d（有计数丢失）",
			taken, pending, got, want)
	}
}
