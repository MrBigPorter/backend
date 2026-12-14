package workerobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	// DefaultBacklogInterval 积压采样周期。
	DefaultBacklogInterval = 15 * time.Second
	// DefaultBacklogTimeout 单次积压查询超时。
	DefaultBacklogTimeout = 2 * time.Second
)

// NamedGauge 把查询结果 map 里的一个键绑定到一个业务 gauge。
type NamedGauge struct {
	Name  string
	Gauge prometheus.Gauge
}

// SamplerOption 调整积压采样器的周期、超时与日志/时钟（测试用）。
type SamplerOption func(*BacklogSampler)

func WithSampleInterval(d time.Duration) SamplerOption {
	return func(s *BacklogSampler) {
		if d > 0 {
			s.interval = d
		}
	}
}

func WithSampleTimeout(d time.Duration) SamplerOption {
	return func(s *BacklogSampler) {
		if d > 0 {
			s.timeout = d
		}
	}
}

func WithSamplerLogger(l *slog.Logger) SamplerOption {
	return func(s *BacklogSampler) {
		if l != nil {
			s.log = l
		}
	}
}

func WithSamplerClock(now func() time.Time) SamplerOption {
	return func(s *BacklogSampler) {
		if now != nil {
			s.now = now
		}
	}
}

// BacklogSampler 周期性查询自属队列并更新业务 gauge；
// scrape 只读取缓存值，不在抓取路径访问数据库。
type BacklogSampler struct {
	metrics *Metrics
	scope   string
	gauges  []NamedGauge
	sample  func(context.Context) (map[string]float64, error)
	log     *slog.Logger
	now     func() time.Time

	interval time.Duration
	timeout  time.Duration

	mu           sync.Mutex
	lastErrorLog time.Time
}

// NewBacklogSampler 创建通用采样器；scope 只允许 outbox/mail/transcode。
func NewBacklogSampler(
	m *Metrics,
	scope string,
	gauges []NamedGauge,
	sample func(context.Context) (map[string]float64, error),
	opts ...SamplerOption,
) (*BacklogSampler, error) {
	if m == nil {
		return nil, errors.New("workerobs: Metrics 不能为空")
	}
	if !validScope(scope) {
		return nil, fmt.Errorf("workerobs: 非法采样 scope %q", scope)
	}
	if sample == nil {
		return nil, errors.New("workerobs: sample 函数不能为空")
	}
	if len(gauges) == 0 {
		return nil, errors.New("workerobs: 至少需要一个业务 gauge")
	}
	seen := make(map[string]bool, len(gauges))
	for _, g := range gauges {
		if g.Name == "" || g.Gauge == nil {
			return nil, errors.New("workerobs: gauge 名称与句柄不能为空")
		}
		if seen[g.Name] {
			return nil, fmt.Errorf("workerobs: 重复 gauge %q", g.Name)
		}
		seen[g.Name] = true
	}

	s := &BacklogSampler{
		metrics:  m,
		scope:    scope,
		gauges:   append([]NamedGauge(nil), gauges...),
		sample:   sample,
		log:      slog.Default(),
		now:      time.Now,
		interval: DefaultBacklogInterval,
		timeout:  DefaultBacklogTimeout,
	}
	for _, opt := range opts {
		opt(s)
	}

	// 初始化 scope 序列；首次采样成功前业务 gauge 为 NaN，避免把未知当 0。
	m.ensureScope(scope)
	s.setAllNaN()

	return s, nil
}

// Run 启动立即采样一次，之后每 interval 采样一次，同步执行不重叠；ctx 取消后退出。
func (s *BacklogSampler) Run(ctx context.Context) {
	if s == nil {
		return
	}
	s.SampleOnce(ctx)

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.SampleOnce(ctx)
		}
	}
}

// SampleOnce 执行一次带独立超时的采样并更新指标；供 Run 与测试调用。
func (s *BacklogSampler) SampleOnce(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	values, err := s.sample(qctx)
	if err != nil {
		// 进程关闭导致的取消不算采样故障，也不应再写错误指标/日志。
		if ctx.Err() != nil {
			return
		}
		s.fail(err)
		return
	}
	for _, g := range s.gauges {
		if _, ok := values[g.Name]; !ok {
			s.fail(fmt.Errorf("采样结果缺少指标 %q", g.Name))
			return
		}
	}

	for _, g := range s.gauges {
		g.Gauge.Set(values[g.Name])
	}
	s.metrics.backlogSampleAt.WithLabelValues(s.scope).Set(float64(s.now().Unix()))
}

func (s *BacklogSampler) fail(err error) {
	s.setAllNaN()
	s.metrics.backlogErrors.WithLabelValues(s.scope).Inc()

	now := s.now()
	s.mu.Lock()
	shouldLog := s.lastErrorLog.IsZero() || now.Sub(s.lastErrorLog) >= time.Minute
	if shouldLog {
		s.lastErrorLog = now
	}
	s.mu.Unlock()
	if shouldLog {
		s.log.Error("积压采样失败", "scope", s.scope, "err", err)
	}
}

func (s *BacklogSampler) setAllNaN() {
	nan := math.NaN()
	for _, g := range s.gauges {
		g.Gauge.Set(nan)
	}
}
