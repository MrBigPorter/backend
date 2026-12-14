package workerobs

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestSamplerSuccessAndScrapeDoesNotQueryDB(t *testing.T) {
	m := New(nil)
	g := m.RegisterGauge("outbox_due_count", "test")
	clock := newFakeClock(time.Unix(2000, 0))

	var calls atomic.Int64
	s, err := NewBacklogSampler(m, ScopeOutbox,
		[]NamedGauge{{Name: "outbox_due_count", Gauge: g}},
		func(context.Context) (map[string]float64, error) {
			calls.Add(1)
			return map[string]float64{"outbox_due_count": 7}, nil
		},
		WithSampleInterval(time.Hour),
		WithSampleTimeout(time.Second),
		WithSamplerClock(clock.Now),
	)
	if err != nil {
		t.Fatalf("NewBacklogSampler: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()

	waitFor(t, "首次采样完成", func() bool {
		return strings.Contains(scrape(t, m), `worker_backlog_sample_timestamp_seconds{scope="outbox"} 2000`)
	})
	text := scrape(t, m)
	for _, want := range []string{
		"outbox_due_count 7",
		`worker_backlog_sample_errors_total{scope="outbox"} 0`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q\n%s", want, text)
		}
	}

	// 多次抓取不应触发新的采样查询。
	time.Sleep(30 * time.Millisecond)
	before := calls.Load()
	for i := 0; i < 10; i++ {
		_ = scrape(t, m)
	}
	if after := calls.Load(); after != before {
		t.Fatalf("scrape 触发了数据库采样: before=%d after=%d", before, after)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("取消后采样循环未退出")
	}
}

func TestSamplerFailureSetsNaNCountsAndRateLimitsLog(t *testing.T) {
	m := New(nil)
	g := m.RegisterGauge("outbox_due_count", "test")
	clock := newFakeClock(time.Unix(3000, 0))
	buf := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(buf, nil))

	s, err := NewBacklogSampler(m, ScopeOutbox,
		[]NamedGauge{{Name: "outbox_due_count", Gauge: g}},
		func(context.Context) (map[string]float64, error) {
			return nil, errors.New("database unavailable")
		},
		WithSamplerClock(clock.Now),
		WithSamplerLogger(log),
	)
	if err != nil {
		t.Fatal(err)
	}

	// 初始未采样时为 NaN，不应把未知当 0。
	if text := scrape(t, m); !strings.Contains(text, "outbox_due_count NaN") {
		t.Fatalf("首次采样前应为 NaN:\n%s", text)
	}

	s.SampleOnce(context.Background())
	s.SampleOnce(context.Background())
	s.SampleOnce(context.Background())

	text := scrape(t, m)
	for _, want := range []string{
		"outbox_due_count NaN",
		`worker_backlog_sample_errors_total{scope="outbox"} 3`,
		`worker_backlog_sample_timestamp_seconds{scope="outbox"} 0`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q\n%s", want, text)
		}
	}
	if n := strings.Count(buf.String(), "积压采样失败"); n != 1 {
		t.Fatalf("一分钟内错误日志应限频为 1 条，实际 %d: %s", n, buf.String())
	}

	clock.Advance(61 * time.Second)
	s.SampleOnce(context.Background())
	if n := strings.Count(buf.String(), "积压采样失败"); n != 2 {
		t.Fatalf("超过一分钟后应再记录一条错误日志，实际 %d", n)
	}
	if strings.Count(buf.String(), "SELECT") != 0 {
		t.Fatalf("错误日志不应包含 SQL: %s", buf.String())
	}
}

func TestSamplerMissingGaugeIsFailure(t *testing.T) {
	m := New(nil)
	g := m.RegisterGauge("x_gauge", "test")
	s, err := NewBacklogSampler(m, ScopeMail,
		[]NamedGauge{{Name: "x_gauge", Gauge: g}},
		func(context.Context) (map[string]float64, error) {
			return map[string]float64{}, nil
		},
		WithSamplerLogger(slog.New(slog.NewTextHandler(&syncBuffer{}, nil))),
	)
	if err != nil {
		t.Fatal(err)
	}
	s.SampleOnce(context.Background())
	text := scrape(t, m)
	if !strings.Contains(text, "x_gauge NaN") ||
		!strings.Contains(text, `worker_backlog_sample_errors_total{scope="mail"} 1`) {
		t.Fatalf("缺少指标应视为采样失败:\n%s", text)
	}
}

func TestSamplerTimeoutAndParentCancel(t *testing.T) {
	m := New(nil)
	g := m.RegisterGauge("mail_deliveries_due_count", "test")
	buf := &syncBuffer{}
	s, err := NewBacklogSampler(m, ScopeMail,
		[]NamedGauge{{Name: "mail_deliveries_due_count", Gauge: g}},
		func(ctx context.Context) (map[string]float64, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		WithSampleTimeout(30*time.Millisecond),
		WithSamplerLogger(slog.New(slog.NewTextHandler(buf, nil))),
	)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	s.SampleOnce(context.Background())
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("采样超时耗时过长: %v", elapsed)
	}
	text := scrape(t, m)
	if !strings.Contains(text, "mail_deliveries_due_count NaN") ||
		!strings.Contains(text, `worker_backlog_sample_errors_total{scope="mail"} 1`) {
		t.Fatalf("超时应置 NaN 并计数:\n%s", text)
	}

	// 父 context 取消（进程关闭）不算采样故障。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.SampleOnce(ctx)
	text = scrape(t, m)
	if !strings.Contains(text, `worker_backlog_sample_errors_total{scope="mail"} 1`) {
		t.Fatalf("关闭取消不应递增错误计数:\n%s", text)
	}
}

func TestSamplerSlowQueryDoesNotOverlapAndStops(t *testing.T) {
	m := New(nil)
	g := m.RegisterGauge("transcode_jobs_due_count", "test")
	var current, maxConcurrent, calls atomic.Int64

	s, err := NewBacklogSampler(m, ScopeTranscode,
		[]NamedGauge{{Name: "transcode_jobs_due_count", Gauge: g}},
		func(ctx context.Context) (map[string]float64, error) {
			n := current.Add(1)
			for {
				old := maxConcurrent.Load()
				if n <= old || maxConcurrent.CompareAndSwap(old, n) {
					break
				}
			}
			calls.Add(1)
			defer current.Add(-1)
			select {
			case <-time.After(25 * time.Millisecond):
				return map[string]float64{"transcode_jobs_due_count": 1}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		WithSampleInterval(5*time.Millisecond),
		WithSampleTimeout(time.Second),
		WithSamplerLogger(slog.New(slog.NewTextHandler(&syncBuffer{}, nil))),
	)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	time.Sleep(80 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("慢查询时取消未退出")
	}
	if maxConcurrent.Load() != 1 {
		t.Fatalf("慢查询发生重叠: maxConcurrent=%d", maxConcurrent.Load())
	}
	if calls.Load() < 2 {
		t.Fatalf("应完成多次采样，实际 %d", calls.Load())
	}
}

func TestSamplerRejectsInvalidInputs(t *testing.T) {
	m := New(nil)
	g := m.RegisterGauge("x_gauge", "test")
	if _, err := NewBacklogSampler(nil, ScopeOutbox, []NamedGauge{{Name: "x", Gauge: g}},
		func(context.Context) (map[string]float64, error) { return nil, nil }); err == nil {
		t.Fatal("nil Metrics 应报错")
	}
	if _, err := NewBacklogSampler(m, "bogus", []NamedGauge{{Name: "x", Gauge: g}},
		func(context.Context) (map[string]float64, error) { return nil, nil }); err == nil {
		t.Fatal("非法 scope 应报错")
	}
	if _, err := NewBacklogSampler(m, ScopeOutbox, nil,
		func(context.Context) (map[string]float64, error) { return nil, nil }); err == nil {
		t.Fatal("空 gauges 应报错")
	}
	if _, err := NewBacklogSampler(m, ScopeOutbox,
		[]NamedGauge{{Name: "x", Gauge: g}, {Name: "x", Gauge: g}},
		func(context.Context) (map[string]float64, error) { return nil, nil }); err == nil {
		t.Fatal("重复 gauge 名应报错")
	}
	if _, err := NewBacklogSampler(m, ScopeOutbox,
		[]NamedGauge{{Name: "x", Gauge: g}}, nil); err == nil {
		t.Fatal("nil sample 应报错")
	}
}
