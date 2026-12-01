// Package requestid 集中 Request-ID 的 header 名和上下文键，避免各层各写一份字符串。
package requestid

import "github.com/gin-gonic/gin"

const (
	// HeaderName 是客户端和网关传递请求 ID 的响应/请求头。
	HeaderName = "X-Request-ID"
	// GinKey 是 Request-ID 存在 gin.Context 里的键。
	GinKey = "request_id"
)

// FromGin 读取当前请求的 Request-ID；中间件未挂载时返回空字符串。
func FromGin(c *gin.Context) string {
	return c.GetString(GinKey)
}

// SetGin 把 Request-ID 写进 gin.Context。
func SetGin(c *gin.Context, id string) {
	c.Set(GinKey, id)
}
