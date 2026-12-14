package middleware

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

// MetricsRecorder 是指标中间件依赖的最小能力，*metrics.Metrics 满足。
// 用接口而不是具体类型，测试可以注入假实现。
type MetricsRecorder interface {
	InflightInc()
	InflightDec()
	ObserveRequest(method, route, status string, durationSeconds float64)
}

// Metrics 记录每个 HTTP 请求的次数、耗时与在途数。
// 必须挂在 RequestID 之后、AccessLog 之前（外层于 Recovery）：
// 这样 c.Next() 返回时 panic 已被 Recovery 处理完，能记录到最终状态码。
func Metrics(rec MetricsRecorder) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		start := time.Now()
		rec.InflightInc()
		defer rec.InflightDec()

		ctx.Next()
		// FullPath 是路由模板（/api/v1/posts/:id）；未匹配路由时为空，记 unmatched。
		route := ctx.FullPath()
		if route == "" {
			route = "unmatched"

		}
		status := ctx.Writer.Status()
		if ctx.GetBool(panicRecoveredKey) {
			status = http.StatusInternalServerError
		}
		rec.ObserveRequest(ctx.Request.Method, route, strconv.Itoa(status), time.Since(start).Seconds())

	}
}
