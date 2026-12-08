package middleware

import (
	"context"
	"log/slog"
	"time"

	"blog/pkg/logger"
	"blog/pkg/logqueue"
	"blog/pkg/requestid"

	"github.com/gin-gonic/gin"
)

// AccessLog 为每个请求记录一条结构化访问日志，并把带 request_id 的 logger
// 放进请求 context，handler 可用 logger.FromContext 取到同一个 logger。
//
// q 用来异步写访问日志：队列满时丢弃并计数，请求不受影响；
// 5xx（含 panic 转成的 500）始终同步写，故障日志不能丢。
// q 为 nil 时全部同步写（测试或未启用队列的场景）。
//
// 必须挂在 Recovery 外层：panic 被 Recovery 转成 500 后，这里才能记录最终状态。
func AccessLog(base *slog.Logger, q *logqueue.Queue) gin.HandlerFunc {
	if base == nil {
		base = slog.Default()
	}

	return func(c *gin.Context) {
		start := time.Now()
		requestID := requestid.FromGin(c)

		reqLog := base.With("request_id", requestID, "component", "http")
		ctx := logger.WithContext(c.Request.Context(), reqLog)
		c.Request = c.Request.WithContext(ctx)

		c.Next()

		status := c.Writer.Status()
		// Recovery 会把 panic 转成 500；如果响应写得很早，状态码还是旧的，
		// 这里按标记统一记成 500，方便按状态码检索日志。
		if c.GetBool(panicRecoveredKey) {
			status = 500
		}
		level := slog.LevelInfo
		switch {
		case status >= 500:
			level = slog.LevelError
		case status >= 400:
			level = slog.LevelWarn
		}

		// 关键：先把 *gin.Context 上的值读成局部变量。
		// Gin 会复用 Context，闭包晚执行时不能再碰 c。
		attrs := []any{
			"user_id", c.GetUint("user_id"),
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", status,
			"latency", time.Since(start),
			"client_ip", c.ClientIP(),
			"size", c.Writer.Size(),
		}

		// 故障日志同步写；q 为 nil 时退化为同步，方便测试。
		if status >= 500 || q == nil {
			reqLog.Log(ctx, level, "http_request", attrs...)
			return
		}

		// 其它访问日志异步写：Enqueue 非阻塞，队列满时内部 dropped+1 并返回 false，
		// 这里不需要再做兜底同步写（否则异步就失去意义）。
		q.Enqueue(func() {
			// 请求已经结束，ctx 可能被取消，用 Background。
			reqLog.Log(context.Background(), level, "http_request", attrs...)
		})
	}
}
