package metrics

import (
	"database/sql"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics 持有本进程的指标注册表。
// 用独立 registry 而不是 prometheus.DefaultRegisterer：避免全局单例在测试里重复注册 panic。
type Metrics struct {
	registry *prometheus.Registry

	// HTTP 请求计数：method + 路由模板 + 状态码
	requests *prometheus.CounterVec
	// HTTP 请求耗时：method + 路由模板
	duration *prometheus.HistogramVec
	// 当前正在处理的请求数，可增可减
	inflight prometheus.Gauge
}

// New 创建独立的 registry，并注册库自带的 Go 运行时与进程指标。
// poolStats 与 dropped 是回调：Prometheus 每次抓取时调用它们读取当前值。
func New(poolStats func() sql.DBStats, dropped func() int64) *Metrics {
	// 测试里可以传 nil，统一兜底成空数据，避免指标端点因缺省回调 panic。
	if dropped == nil {
		dropped = func() int64 { return 0 }
	}

	// 独立 registry：只包含本进程主动注册的指标，测试之间互不影响。
	reg := prometheus.NewRegistry()
	// MustRegister 失败会 panic；内置 collector 名称固定，不会冲突。
	RegisterRuntimeCollectors(reg)

	// Counter 只增不减；label 由中间件传入，route 必须是路由模板而不是原始路径。
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "http_requests_total",
		Help: "HTTP 请求总数，按方法、路由模板和状态码分组。",
	}, []string{"method", "route", "status"})

	// Histogram 按固定桶累计耗时，Prometheus 用它算 p95/p99。
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "http_request_duration_seconds",
		Help:    "HTTP 请求耗时（秒）。",
		Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
	}, []string{"method", "route"})

	// Gauge 可增可减，记录此刻在途的请求数。
	inflight := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "http_inflight_requests",
		Help: "当前正在处理中的 HTTP 请求数。",
	})
	reg.MustRegister(requests, duration, inflight)

	// 日志丢弃总数：每次被抓取时调用 dropped()，读的是 logqueue 的累计丢弃数。
	reg.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "access_log_dropped_total",
		Help: "因访问日志队列满而丢弃的日志条数。",
	}, func() float64 {
		return float64(dropped())
	}))

	// 数据库连接池：每次被抓取时调用 sql.DB.Stats() 取当前快照。
	RegisterDBPool(reg, poolStats)

	return &Metrics{
		registry: reg,
		requests: requests,
		duration: duration,
		inflight: inflight,
	}
}

// Handler 把 registry 里的指标转成 Prometheus 文本格式。
// 每次 GET /metrics 时 Gather，读取的是调用那一刻的当前值。
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// ObserveRequest 记录一次已完成的 HTTP 请求。
// route 必须是路由模板（如 /api/v1/posts/:id），由调用方保证。
func (m *Metrics) ObserveRequest(method, route, status string, durationSeconds float64) {
	m.requests.WithLabelValues(method, route, status).Inc()
	m.duration.WithLabelValues(method, route).Observe(durationSeconds)
}

// InflightInc 请求开始时调用。
func (m *Metrics) InflightInc() {
	m.inflight.Inc()
}

// InflightDec 请求结束时调用，必须与 InflightInc 成对出现。
func (m *Metrics) InflightDec() {
	m.inflight.Dec()
}
