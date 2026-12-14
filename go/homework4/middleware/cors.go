package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// CORS 允许的方法与请求头固定，不接受业务配置。
// 请求头带 Authorization（Bearer）与 Range（视频拖动），响应暴露 X-Request-ID。
const (
	corsAllowMethods = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
	corsAllowHeaders = "Authorization, Content-Type, X-Request-ID, Range"
	corsMaxAge       = "600"
)

// CORS 按完整 origin 精确匹配允许列表：
//   - 不允许的来源不打任何 CORS 头，普通请求仍继续执行（由浏览器拦截响应）；
//   - 预检（OPTIONS + Origin + Access-Control-Request-Method）在中间件内直接 204，
//     不进入鉴权、限流和业务 handler；
//   - 永不设置 Access-Control-Allow-Credentials：认证只走 Authorization 头。
//
// 必须在鉴权与限流之前挂载；允许列表为空时等同于不启用跨域。
func CORS(allowedOrigins []string) gin.HandlerFunc {
	allowSet := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		if origin = strings.TrimSpace(origin); origin != "" {
			allowSet[origin] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin == "" {
			// 同源请求或非浏览器客户端不会带 Origin。
			c.Next()
			return
		}

		// 响应随 Origin 变化，缓存必须按 Origin 区分，允许与否都要声明。
		c.Writer.Header().Add("Vary", "Origin")

		_, allowed := allowSet[origin]
		if allowed {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Expose-Headers", "X-Request-ID")
		}

		// 预检必须在这里结束，否则会落到 NoMethod/鉴权/限流，返回 405 或 401。
		if c.Request.Method == http.MethodOptions &&
			c.GetHeader("Access-Control-Request-Method") != "" {
			if allowed {
				c.Header("Access-Control-Allow-Methods", corsAllowMethods)
				c.Header("Access-Control-Allow-Headers", corsAllowHeaders)
				c.Header("Access-Control-Max-Age", corsMaxAge)
			}
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		// 普通请求即使来源不在列表里也照常处理，只是不加 CORS 头。
		c.Next()
	}
}
