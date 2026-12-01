package middleware

import (
	"log/slog"
	"time"

	"blog/pkg/logger"
	"blog/pkg/requestid"

	"github.com/gin-gonic/gin"
)

// AccessLog 为每个请求记录一条结构化访问日志，并把带 request_id 的 logger
// 放进请求 context，handler 可用 logger.FromContext 取到同一个 logger。
//
// 必须挂在 Recovery 外层：panic 被 Recovery 转成 500 后，这里才能记录最终状态。
func AccessLog(base *slog.Logger) gin.HandlerFunc {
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

		reqLog.Log(ctx, level, "http_request",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", status,
			"latency", time.Since(start),
			"client_ip", c.ClientIP(),
			"size", c.Writer.Size(),
		)
	}
}
