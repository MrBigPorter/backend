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

// healthResponse 是 GET /healthz 的 data，也用于 Swagger 文档展示。
type healthResponse struct {
	Status string `json:"status" example:"ok"` // 固定为 ok
}

// Health 处理 GET /healthz。
//
// @Summary 健康检查
// @Description 检查数据库连通性；免鉴权、不限流，不在 /api/v1 下。
// @Tags health
// @Produce json
// @Success 200 {object} response.Response{data=healthResponse}
// @Failure 503 {object} response.Response "数据库不可用（50301）"
// @Router /healthz [get]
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
	response.Ok(c, healthResponse{Status: "ok"})

}
