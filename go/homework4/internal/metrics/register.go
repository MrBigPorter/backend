package metrics

import (
	"database/sql"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// RegisterRuntimeCollectors 注册 Go 运行时与进程指标。
func RegisterRuntimeCollectors(reg prometheus.Registerer) {
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
}

// RegisterDBPool 注册与 API 同名的 db_pool_* 连接池指标。
// poolStats 为 nil 时返回空快照，避免测试缺少回调时 panic。
func RegisterDBPool(reg prometheus.Registerer, poolStats func() sql.DBStats) {
	if poolStats == nil {
		poolStats = func() sql.DBStats { return sql.DBStats{} }
	}
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "db_pool_open_connections",
			Help: "数据库连接池当前打开的连接数。",
		}, func() float64 { return float64(poolStats().OpenConnections) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "db_pool_in_use_connections",
			Help: "数据库连接池当前正在使用的连接数。",
		}, func() float64 { return float64(poolStats().InUse) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "db_pool_idle_connections",
			Help: "数据库连接池当前空闲的连接数。",
		}, func() float64 { return float64(poolStats().Idle) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "db_pool_wait_count_total",
			Help: "等待数据库连接的累计次数。",
		}, func() float64 { return float64(poolStats().WaitCount) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "db_pool_wait_duration_seconds_total",
			Help: "等待数据库连接的累计耗时（秒）。",
		}, func() float64 { return poolStats().WaitDuration.Seconds() }),
	)
}
