// Package middleware 存放所有 HTTP 中间件，由 router 统一挂载。
package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// BodyLimit 限制单个请求体的最大字节数。
// 它把 ctx.Request.Body 换成带计数的 MaxBytesReader：后续 ShouldBindJSON
// 读超过 maxBytes 时返回错误，由 handler 的绑定失败分支转成 400。
// 必须在路由注册前通过 router.Use 全局挂载。
func BodyLimit(maxBytes int64) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		// 只替换读取入口，不在这里读 body，否则 handler 就读不到了。
		// 超限错误会在真正读取时（如 ShouldBindJSON）返回。
		ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, maxBytes)
		// 继续执行后续中间件和 handler。
		ctx.Next()
	}
}
