package service

import (
	"database/sql"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	benchmarkMaxOpenConns = 25
	benchmarkMaxIdleConns = 10
)

// latencyRecorder 记录每次调用耗时（纳秒），供基准结束后计算 p50/p99。
// 串行基准按下标写入；并行基准用原子游标写入预分配切片。
type latencyRecorder struct {
	durations []int64
	next      atomic.Int64
}

func newLatencyRecorder(n int) *latencyRecorder {
	if n < 0 {
		n = 0
	}
	return &latencyRecorder{durations: make([]int64, n)}
}

func (r *latencyRecorder) recordSerial(idx int, d time.Duration) {
	r.durations[idx] = int64(d)
}

func (r *latencyRecorder) recordParallel(d time.Duration) {
	idx := int(r.next.Add(1) - 1)
	r.durations[idx] = int64(d)
}

// quantiles 按最近秩法计算 p50/p99：index = ceil(p*n)-1，夹在 [0, n-1]。
func (r *latencyRecorder) quantiles() (time.Duration, time.Duration) {
	if len(r.durations) == 0 {
		return 0, 0
	}
	slices.Sort(r.durations)
	return percentile(r.durations, 0.50), percentile(r.durations, 0.99)
}

func percentile(sorted []int64, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return time.Duration(sorted[rank-1])
}

func reportLatencyMetrics(b *testing.B, r *latencyRecorder) {
	p50, p99 := r.quantiles()
	b.ReportMetric(float64(p50)/float64(time.Millisecond), "p50-ms")
	b.ReportMetric(float64(p99)/float64(time.Millisecond), "p99-ms")
	if elapsed := b.Elapsed().Seconds(); elapsed > 0 {
		b.ReportMetric(float64(b.N)/elapsed, "qps")
	}
}

// reportPoolStats 在计时结束后输出连接池配置与 sql.DBStats。
func reportPoolStats(b *testing.B, sqlDB *sql.DB) {
	if sqlDB == nil {
		b.Fatal("连接池为 nil，无法采集 sql.DBStats")
	}
	stats := sqlDB.Stats()
	if stats.MaxOpenConnections != benchmarkMaxOpenConns {
		b.Errorf("MaxOpenConnections = %d, 期望 %d", stats.MaxOpenConnections, benchmarkMaxOpenConns)
	}
	b.ReportMetric(float64(stats.MaxOpenConnections), "pool-max")
	b.ReportMetric(float64(benchmarkMaxIdleConns), "pool-max-idle")
	b.ReportMetric(float64(stats.OpenConnections), "pool-open")
	b.ReportMetric(float64(stats.InUse), "pool-inuse")
	b.ReportMetric(float64(stats.Idle), "pool-idle")
	b.ReportMetric(float64(stats.WaitCount), "pool-wait-count")
	b.ReportMetric(float64(stats.WaitDuration)/float64(time.Millisecond), "pool-wait-ms")
	b.Logf("pool config: max_open=%d max_idle=%d; stats: open=%d in_use=%d idle=%d wait_count=%d wait_duration=%s",
		benchmarkMaxOpenConns, benchmarkMaxIdleConns,
		stats.OpenConnections, stats.InUse, stats.Idle, stats.WaitCount, stats.WaitDuration)
}

func TestLatencyRecorderQuantiles(t *testing.T) {
	t.Run("空样本", func(t *testing.T) {
		rec := newLatencyRecorder(0)
		p50, p99 := rec.quantiles()
		if p50 != 0 || p99 != 0 {
			t.Fatalf("空样本 quantiles = (%v, %v), 期望 (0, 0)", p50, p99)
		}
	})

	t.Run("单样本", func(t *testing.T) {
		rec := newLatencyRecorder(1)
		rec.recordSerial(0, 7*time.Millisecond)
		p50, p99 := rec.quantiles()
		if p50 != 7*time.Millisecond || p99 != 7*time.Millisecond {
			t.Fatalf("单样本 quantiles = (%v, %v), 期望均为 7ms", p50, p99)
		}
	})

	t.Run("1到100", func(t *testing.T) {
		rec := newLatencyRecorder(100)
		for i := 1; i <= 100; i++ {
			rec.recordSerial(i-1, time.Duration(i)*time.Millisecond)
		}
		p50, p99 := rec.quantiles()
		if p50 != 50*time.Millisecond || p99 != 99*time.Millisecond {
			t.Fatalf("1..100 quantiles = (%v, %v), 期望 (50ms, 99ms)", p50, p99)
		}
	})

	t.Run("10000样本", func(t *testing.T) {
		rec := newLatencyRecorder(10000)
		for i := 1; i <= 10000; i++ {
			rec.recordSerial(i-1, time.Duration(i)*time.Nanosecond)
		}
		p50, p99 := rec.quantiles()
		if p50 != 5000*time.Nanosecond || p99 != 9900*time.Nanosecond {
			t.Fatalf("10000 样本 quantiles = (%v, %v), 期望 (5000ns, 9900ns)", p50, p99)
		}
	})

	t.Run("并行游标写满全部槽位", func(t *testing.T) {
		const n = 100
		rec := newLatencyRecorder(n)
		var wg sync.WaitGroup
		wg.Add(n)
		for i := 0; i < n; i++ {
			go func() {
				defer wg.Done()
				rec.recordParallel(time.Millisecond)
			}()
		}
		wg.Wait()
		for i, got := range rec.durations {
			if got != int64(time.Millisecond) {
				t.Fatalf("槽位 %d = %d，期望 %d", i, got, time.Millisecond)
			}
		}
		p50, p99 := rec.quantiles()
		if p50 != time.Millisecond || p99 != time.Millisecond {
			t.Fatalf("并行记录 quantiles = (%v, %v), 期望均为 1ms", p50, p99)
		}
	})
}
