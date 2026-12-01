package middleware

import (
	"fmt"
	"runtime/debug"

	"blog/pkg/logger"
	"blog/pkg/response"

	"github.com/gin-gonic/gin"
)

// panicRecoveredKey 标记本次请求发生过 panic。
// 响应可能已经写出，状态码改不了，AccessLog 靠这个标记把日志状态记为 500。
const panicRecoveredKey = "panic_recovered"

// Recovery 捕获 handler 的 panic：记录堆栈、返回统一 500 JSON、中止后续 handler。
// 必须挂在 AccessLog 内层，这样 AccessLog 才能看到 panic 后的最终状态。
func Recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}

			c.Set(panicRecoveredKey, true)

			logger.FromContext(c.Request.Context()).Error("panic recovered",
				"panic", fmt.Sprint(rec),
				"stack", string(debug.Stack()),
				"method", c.Request.Method,
				"path", c.Request.URL.Path,
			)

			// 已经写过响应就不能再写第二份 JSON，否则 body 会变成两段拼接。
			if !c.Writer.Written() {
				response.Internal(c, "服务器内部错误")
			}

			// 必须 Abort：panic 恢复后 Gin 的中间件循环可能继续执行后面的 handler。
			c.Abort()
		}()

		c.Next()
	}
}
