package workerobs

import (
	"database/sql"
	"net/http"
	"sync"

	"blog/internal/metrics"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Outcome 枚举：所有 worker 共用同一组低基数结果值。
const (
	OutcomeSuccess   = "success"
	OutcomeRetry     = "retry"
	OutcomeDLQ       = "dlq"
	OutcomeDuplicate = "duplicate"
	OutcomeSkipped   = "skipped"
	OutcomeFailed    = "failed"
)

var allOutcomes = []string{
	OutcomeSuccess, OutcomeRetry, OutcomeDLQ,
	OutcomeDuplicate, OutcomeSkipped, OutcomeFailed,
}

// Stage 枚举：错误标签只允许这组固定值。
const (
	StagePoll    = "poll"
	StageParse   = "parse"
	StageClaim   = "claim"
	StageProcess = "process"
	StageSend    = "send"
	StagePublish = "publish"
	StageDB      = "db"
	StageMark    = "mark"
	StageCommit  = "commit"
	StageRecover = "recover"
	StageCleanup = "cleanup"
)

var allStages = []string{
	StagePoll, StageParse, StageClaim, StageProcess, StageSend,
	StagePublish, StageDB, StageMark, StageCommit, StageRecover, StageCleanup,
}

// StaleKind 枚举：stale 回收对象只允许这两种。
const (
	StaleTranscode = "transcode"
	StaleDelivery  = "delivery"
)

var allStaleKinds = []string{StaleTranscode, StaleDelivery}

// BacklogScope 枚举：积压采样只允许这三种队列范围。
const (
	ScopeOutbox    = "outbox"
	ScopeMail      = "mail"
	ScopeTranscode = "transcode"
)

var allScopes = []string{ScopeOutbox, ScopeMail, ScopeTranscode}

func validOutcome(v string) bool {
	for _, x := range allOutcomes {
		if v == x {
			return true
		}
	}
	return false
}

func validStage(v string) bool {
	for _, x := range allStages {
		if v == x {
			return true
		}
	}
	return false
}

func validStaleKind(v string) bool {
	for _, x := range allStaleKinds {
		if v == x {
			return true
		}
	}
	return false
}

func validScope(v string) bool {
	for _, x := range allScopes {
		if v == x {
			return true
		}
	}
	return false
}

// ProcessingDurationBuckets 覆盖短消息处理到最长转码任务。
var ProcessingDurationBuckets = []float64{
	0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1800,
}

// Metrics 持有单个 worker 进程的独立指标注册表。
type Metrics struct {
	registry *prometheus.Registry

	processed       *prometheus.CounterVec
	duration        prometheus.Histogram
	inflight        prometheus.Gauge
	loopErrors      *prometheus.CounterVec
	staleRecovered  *prometheus.CounterVec
	heartbeat       prometheus.Gauge
	backlogSampleAt *prometheus.GaugeVec
	backlogErrors   *prometheus.CounterVec

	mu        sync.Mutex
	inflightN int64
}

// New 创建独立 registry，注册 Go/process、db_pool_* 与 worker 标准指标。
func New(poolStats func() sql.DBStats) *Metrics {
	reg := prometheus.NewRegistry()
	metrics.RegisterRuntimeCollectors(reg)
	metrics.RegisterDBPool(reg, poolStats)

	processed := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "worker_processed_total",
		Help: "worker 处理结果总数，按 outcome 分组。",
	}, []string{"outcome"})

	duration := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "worker_processing_duration_seconds",
		Help:    "worker 单条记录/任务处理耗时（秒）。",
		Buckets: ProcessingDurationBuckets,
	})

	inflight := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "worker_inflight",
		Help: "worker 当前正在处理的记录/任务数。",
	})

	loopErrors := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "worker_loop_errors_total",
		Help: "worker 循环错误总数，按 stage 分组。",
	}, []string{"stage"})

	staleRecovered := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "worker_stale_recovered_total",
		Help: "stale 回收数量，按 kind 分组。",
	}, []string{"kind"})

	heartbeat := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "worker_heartbeat_timestamp_seconds",
		Help: "worker 最近一次心跳的 unix 秒时间戳。",
	})

	backlogSampleAt := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "worker_backlog_sample_timestamp_seconds",
		Help: "最近一次成功积压采样的 unix 秒时间戳，按 scope 分组。",
	}, []string{"scope"})

	backlogErrors := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "worker_backlog_sample_errors_total",
		Help: "积压采样失败/超时总数，按 scope 分组。",
	}, []string{"scope"})

	reg.MustRegister(
		processed, duration, inflight, loopErrors, staleRecovered,
		heartbeat, backlogSampleAt, backlogErrors,
	)

	// 预置所有枚举为 0，确保抓取时零值序列也完整存在。
	for _, outcome := range allOutcomes {
		processed.WithLabelValues(outcome).Add(0)
	}
	for _, stage := range allStages {
		loopErrors.WithLabelValues(stage).Add(0)
	}
	for _, kind := range allStaleKinds {
		staleRecovered.WithLabelValues(kind).Add(0)
	}

	return &Metrics{
		registry:        reg,
		processed:       processed,
		duration:        duration,
		inflight:        inflight,
		loopErrors:      loopErrors,
		staleRecovered:  staleRecovered,
		heartbeat:       heartbeat,
		backlogSampleAt: backlogSampleAt,
		backlogErrors:   backlogErrors,
	}
}

// Handler 暴露 Prometheus 文本指标。
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// RegisterGauge 注册业务积压 gauge 并返回句柄。
func (m *Metrics) RegisterGauge(name, help string) prometheus.Gauge {
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: name, Help: help})
	m.registry.MustRegister(g)
	return g
}

// RecordOutcome 记录一次处理结果；白名单外的值被忽略。
func (m *Metrics) RecordOutcome(outcome string) {
	if !validOutcome(outcome) {
		return
	}
	m.processed.WithLabelValues(outcome).Inc()
}

// ObserveProcessing 记录一次实际处理尝试的耗时。
func (m *Metrics) ObserveProcessing(seconds float64) {
	if seconds < 0 {
		seconds = 0
	}
	m.duration.Observe(seconds)
}

// InflightInc 标记开始处理一条记录/任务。
func (m *Metrics) InflightInc() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inflightN++
	m.inflight.Set(float64(m.inflightN))
}

// InflightDec 标记处理结束；计数不会降到负数。
func (m *Metrics) InflightDec() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inflightN > 0 {
		m.inflightN--
	}
	m.inflight.Set(float64(m.inflightN))
}

// Inflight 返回当前在途数量（测试/断言用）。
func (m *Metrics) Inflight() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inflightN
}

// RecordLoopError 记录一次循环阶段错误；白名单外的 stage 被忽略。
func (m *Metrics) RecordLoopError(stage string) {
	if !validStage(stage) {
		return
	}
	m.loopErrors.WithLabelValues(stage).Inc()
}

// AddStaleRecovered 记录某类 stale 回收的条数；白名单外的 kind 被忽略。
func (m *Metrics) AddStaleRecovered(kind string, n int) {
	if !validStaleKind(kind) || n <= 0 {
		return
	}
	m.staleRecovered.WithLabelValues(kind).Add(float64(n))
}

// SetHeartbeat 更新心跳时间戳为 unix 秒。
func (m *Metrics) SetHeartbeat(unixSeconds int64) {
	m.heartbeat.Set(float64(unixSeconds))
}

func (m *Metrics) ensureScope(scope string) {
	if !validScope(scope) {
		return
	}
	m.backlogSampleAt.WithLabelValues(scope).Set(0)
	m.backlogErrors.WithLabelValues(scope).Add(0)
}
