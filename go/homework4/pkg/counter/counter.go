package counter

import (
	"math/rand/v2"
	"sync"
	"sync/atomic"
)

// Counter 在内存里攒每篇文章「已访问但还没落库」的浏览量增量。
// 后台 ticker 定时用 TakeBatch 取走增量，批量写进数据库。
//
// 并发的关键：
//   - mu 保护 map 本身（map 不能同时读和写，会直接崩）；
//   - map 里的每篇文章有 16 个 atomic 计数器，把热帖的 +1 分散开；
//   - 已有文章走读锁，多个请求可以同时加；只有第一次插入才用写锁。

// 每篇文章拆成多少个计数器。
// 16 是拍脑袋的经验值：够分散热帖竞争，内存也不大。
const shardCount = 16

// postCounter 是一篇文章的 16 个分片计数器。
// 每次 +1 随机挑一个分片，落库时把 16 个加起来就是总数。
type postCounter struct {
	shards [shardCount]atomic.Int64
}

// Counter 是「文章 ID → 分片计数器」的内存表。
type Counter struct {
	mu sync.RWMutex
	m  map[uint]*postCounter
}

// add 随机挑一个分片，给它加 delta。
// 用 atomic 的 Add，所以多个 goroutine 同时加也不会丢。
func (p *postCounter) add(delta int64) {
	idx := rand.Uint64N(shardCount) // 0..15，不会越界
	p.shards[idx].Add(delta)
}

// sumLoad 把 16 个分片当前的值加起来，不清零。
// 用于 Pending：回答「现在还有多少没落库」。
func (p *postCounter) sumLoad() int64 {
	var total int64
	for i := range p.shards {
		total += p.shards[i].Load()
	}
	return total
}

// sumSwap 把 16 个分片的值加起来，同时每一格都清零。
// 用于 TakeBatch：读出这一批增量，并保证下一批不会重复算。
func (p *postCounter) sumSwap() int64 {
	var total int64
	for i := range p.shards {
		total += p.shards[i].Swap(0)
	}
	return total
}

// New 创建计数器。
// map 必须先用 make 分配好，否则第一次写 c.m[id] 会 panic。
func New() *Counter {
	return &Counter{m: make(map[uint]*postCounter)}
}

// add 是 Inc 和 Add 共用的入口：找到文章就加，找不到就创建再加。
//
// 为什么先读锁再写锁：
//   - 99% 的请求文章已经存在，拿读锁就能查 map、并发执行；
//   - 读锁不能直接升级成写锁，所以查不到时先放掉读锁，再拿写锁；
//   - 拿写锁后再查一次，因为两步之间可能有别的 goroutine 已经创建了它。
func (c *Counter) add(postID uint, delta int64) {
	// 快路径：文章已经有计数器，多个请求可以同时进来加。
	c.mu.RLock()
	p, ok := c.m[postID]
	if ok {
		p.add(delta)
		c.mu.RUnlock()
		return
	}
	c.mu.RUnlock()

	// 慢路径：第一次见这篇文章，需要往 map 里插入新 key。
	c.mu.Lock()
	p, ok = c.m[postID]
	if !ok {
		p = new(postCounter)
		c.m[postID] = p
	}
	p.add(delta)
	c.mu.Unlock()
}

// Inc 把某篇文章的待落库浏览量 +1。
// 公开详情每成功返回一次就调用一次。
func (c *Counter) Inc(postID uint) {
	c.add(postID, 1)
}

// Pending 返回某篇文章当前还没落库的浏览量。
// 只读，不清零、不创建 key；文章不存在就返回 0。
func (c *Counter) Pending(postID uint) int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()

	p, ok := c.m[postID]
	if !ok {
		// 从没被访问过，或者刚被 TakeBatch 取走并删掉了。
		return 0
	}
	return p.sumLoad()
}

// TakeBatch 取走最多 limit 篇文章的待落库增量，返回 文章ID → 增量。
//
// 「取走」= 读出总和 + 清零 + 删掉 key。
// 之后 Pending 这些文章会读到 0；flush 失败时由调用方用 Add 加回来。
//
// limit <= 0 返回空 map，不动数据。
func (c *Counter) TakeBatch(limit int) map[uint]int64 {
	// 要清零和删 key，所以必须拿写锁。
	// 写锁会等所有正在 Inc（持有读锁）的请求结束，避免刚取走又漏加。
	c.mu.Lock()
	defer c.mu.Unlock()

	batch := make(map[uint]int64)
	if limit <= 0 {
		return batch
	}

	for id, p := range c.m {
		// 凑够 limit 篇就停，剩下的留给下一轮 ticker。
		if len(batch) >= limit {
			break
		}

		total := p.sumSwap()
		if total > 0 {
			batch[id] = total
			// 取空了就删 key，避免 map 随历史文章无限变大。
			// range 遍历时删当前 key 是合法的。
			delete(c.m, id)
		}
	}
	return batch
}

// Add 给某篇文章的待落库计数加上 delta。
// 用途：flush 写库失败时，把 TakeBatch 取走的整批加回来，保证不丢。
// 只接受正数，防止计数被减成负数。
func (c *Counter) Add(postID uint, delta int64) {
	if delta <= 0 {
		return
	}
	c.add(postID, delta)
}
