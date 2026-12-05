package bloom

import (
	"encoding/binary"
	"sync"

	bloomlib "github.com/bits-and-blooms/bloom/v3"
)

// Filter 是进程内布隆过滤器：Test 为 false 表示一定不存在。
type Filter struct {
	mu sync.RWMutex
	bf *bloomlib.BloomFilter
}

// New 按预计元素数 n 和目标误判率 p 初始化。
func New(n uint, p float64) *Filter {
	if n == 0 {
		n = 1
	}
	if p <= 0 || p >= 1 {
		p = 0.01
	}
	return &Filter{bf: bloomlib.NewWithEstimates(n, p)}
}

func idBytes(id uint) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(id))
	return b[:]
}

func (f *Filter) Add(id uint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bf.Add(idBytes(id))
}

func (f *Filter) Test(id uint) bool {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.bf.Test(idBytes(id))
}
