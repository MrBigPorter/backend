package bloom_test

import (
	"sync"
	"testing"

	"blog/pkg/bloom"
)

// 已加入的 ID 永远不能被判成不存在，否则真实文章会被 404。
func TestBloomNoFalseNegative(t *testing.T) {
	const n = 10_000

	f := bloom.New(n, 0.01)
	for id := uint(1); id <= n; id++ {
		f.Add(id)
	}

	for id := uint(1); id <= n; id++ {
		if !f.Test(id) {
			t.Fatalf("已加入的 id=%d 被误判为不存在", id)
		}
	}
}

// 不存在的 ID 绝大多数应被挡住；1% 是目标误判率，断言放宽到 2% 留出波动。
func TestBloomFalsePositiveRate(t *testing.T) {
	const n = 10_000
	const probes = 10_000

	f := bloom.New(n, 0.01)
	for id := uint(1); id <= n; id++ {
		f.Add(id)
	}

	fp := 0
	for id := uint(n + 1); id <= n+probes; id++ {
		if f.Test(id) {
			fp++
		}
	}

	rate := float64(fp) / probes
	t.Logf("误判 %d/%d = %.2f%%（目标 ≤1%%，断言 ≤2%%）", fp, probes, rate*100)
	if rate > 0.02 {
		t.Fatalf("误判率 %.2f%%，期望 ≤2%%", rate*100)
	}
}

// 并发 Add 与 Test 不能踩内存（配合 -race 运行）；已加入的 ID 在并发下也必须始终为 true。
func TestBloomConcurrent(t *testing.T) {
	f := bloom.New(100_000, 0.01)

	// 先放一批固定 ID，读者反复 Test 它们
	for id := uint(1); id <= 1000; id++ {
		f.Add(id)
	}

	var wg sync.WaitGroup

	for w := 0; w < 20; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			base := uint(1_000_000 + w*1000)
			for i := uint(0); i < 1000; i++ {
				f.Add(base + i)
			}
		}(w)
	}

	for r := 0; r < 20; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				id := uint(i%1000 + 1)
				if !f.Test(id) {
					t.Errorf("并发读时已加入的 id=%d 被判为不存在", id)
					return
				}
			}
		}()
	}

	wg.Wait()
}

// 空过滤器的结论必须全是 false。
func TestBloomEmpty(t *testing.T) {
	f := bloom.New(1000, 0.01)

	for _, id := range []uint{0, 1, 999, 1 << 30} {
		if f.Test(id) {
			t.Fatalf("空过滤器不应判定 id=%d 存在", id)
		}
	}
}
