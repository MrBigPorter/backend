package handlers

import (
	"blog/pkg/logger"
	"blog/pkg/response"
	"context"
	"database/sql"
	"time"

	"github.com/gin-gonic/gin"
)

type HealthHandler struct {
	db *sql.DB
}

func NewHealthHandler(db *sql.DB) *HealthHandler {
	return &HealthHandler{db: db}
}

func (h *HealthHandler) HealthRoutes(r *gin.Engine) {
	r.GET("/healthz", h.Health) // 根路径，不在 /api/v1
}

func (h *HealthHandler) Health(c *gin.Context) {
	// 1. 继承请求 ctx：客户端断开也会取消
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	// 提前返回时释放定时器，不用干等 2 秒
	defer cancel()

	if err := h.db.PingContext(ctx); err != nil {
		logger.FromContext(c.Request.Context()).Warn("健康测试失败", "err", err)
		response.Unavailable(c, "服务器不可用")
		return
	}
	response.Ok(c, gin.H{"status": "ok"})

}
