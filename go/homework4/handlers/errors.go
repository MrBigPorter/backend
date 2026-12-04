package handlers

import (
	"context"
	"errors"

	"blog/pkg/response"

	"github.com/gin-gonic/gin"
)

// respondInternal 统一处理 handler 的未知错误：
// 请求因 deadline 到期而失败时映射 504/50400，其余按 500/50000。
// 与 timeout 中间件配合：谁先写谁生效，避免 504 被误报成 500。
//
// 驱动返回的错误不一定会包 context.DeadlineExceeded（pgx 会拼成
// "timeout: context deadline exceeded; sql: ..."），所以还要看请求 ctx 本身。
func respondInternal(c *gin.Context, err error, msg string) {
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(c.Request.Context().Err(), context.DeadlineExceeded) {
		response.Timeout(c, "请求超时")
		return
	}
	response.Internal(c, msg)
}
