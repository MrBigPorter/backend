package counter

import (
	"sync"
	"sync/atomic"
)

// Counter 在内存里攒每篇文章「已访问但还没落库」的浏览量增量。
//
// 两级并发保护：
//   - mu 保护 map 本身（map 的增删查都不安全，读和写并发也会崩）；
//   - map 里的值是 *atomic.Int64，计数的加减用它自己的原子操作，不经过锁。
type Counter struct {
	mu sync.RWMutex
	m  map[uint]*atomic.Int64
}

// New 创建计数器。map 必须在这里分配好，否则是 nil map，
// 第一次往 c.m[id] 写入就会 panic: assignment to entry in nil map。
func New() *Counter {
	return &Counter{m: make(map[uint]*atomic.Int64)}
}

// Inc 把某篇文章的待落库浏览量 +1。
//
// 为什么整个方法都要写锁：它先「查」map，查不到还要「写」map（插入新 key）。
// map 的读和写都不能和别的 goroutine 并发；而且读锁不能升级成写锁，
// 所以干脆从头到尾 Lock，简单且正确。
func (c *Counter) Inc(postID uint) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 1. 查这个 id 的计数器。
	//    第二个返回值 ok 区分「查到了」和「没查到」——
	//    没查到时 n 是零值 nil，不能直接 n.Add，会空指针 panic。
	n, ok := c.m[postID]
	if !ok {
		// 2. 第一次访问这篇文章：新建一个值为 0 的计数器放进 map。
		//    new(atomic.Int64) 返回 *atomic.Int64，正好是 map 的 value 类型。
		n = new(atomic.Int64)
		c.m[postID] = n
	}

	// 3. 加一。atomic 的 Add 是原子的，并发调用不会丢。
	n.Add(1)
}

// Pending 返回某篇文章当前的待落库浏览量，只读，不扣减、不建 key。
//
// 用 RLock 而不是 Lock：这个方法不修改 map，多个读可以同时进行；
// 但读和别人的写仍然互斥（concurrent map read and map write 会崩）。
func (c *Counter) Pending(postID uint) int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()

	n, ok := c.m[postID]
	if !ok {
		// 从没被访问过，或者已经被 flush 取走并删掉了，待落库就是 0。
		return 0
	}
	// 原子读取当前值。
	return n.Load()
}

// TakeBatch 取走最多 limit 个文章的待落库增量，返回 id → 增量。
//
// 「取走」的意思是：返回的同时把内存里的值清零并删掉 key，
// 之后 Pending 这些 id 会读到 0。flush 成功就直接落库；
// flush 失败再调用 Add 把整批加回来。
//
// limit <= 0 返回空 map，不动数据。
func (c *Counter) TakeBatch(limit int) map[uint]int64 {
	// 要删 map 里的 key，所以必须是写锁。
	c.mu.Lock()
	defer c.mu.Unlock()

	batch := make(map[uint]int64)
	if limit <= 0 {
		return batch
	}

	for id, n := range c.m {
		// 凑够 limit 个就停，剩下的留给下一轮。
		if len(batch) >= limit {
			break
		}

		// Swap(0)：原子地返回旧值，同时把计数设为 0。
		// 相当于「读出并清空」，比先 Load 再 Store 安全。
		old := n.Swap(0)
		if old > 0 {
			batch[id] = old
			// 取空了就删掉 key，避免 map 随着历史访问过的文章无限增长。
			// 在 range 遍历中删除当前 key 是合法的，不会 panic。
			delete(c.m, id)
		}
	}
	return batch
}

// Add 把 delta 加到某篇文章的待落库计数上。
//
// 用途：flush 失败时把 TakeBatch 取走的整批加回来，保证计数不丢；
// 这时 key 已经被 TakeBatch 删了，所以要重新建。
//
// 只接受正数：0 和负数直接忽略，防止计数被减成负数。
func (c *Counter) Add(postID uint, delta int64) {
	if delta <= 0 {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// 和 Inc 一样：可能插入新 key，所以要用写锁。
	n, ok := c.m[postID]
	if !ok {
		n = new(atomic.Int64)
		c.m[postID] = n
	}

	// 指针类型不能写 n += delta，必须调用 atomic 的 Add 方法
	// （顺便保证并发安全）。
	n.Add(delta)
}
