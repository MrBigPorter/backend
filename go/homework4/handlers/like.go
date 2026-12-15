package handlers

import (
	"errors"
	"strconv"

	"blog/pkg/logger"
	"blog/pkg/response"
	"blog/service"

	"github.com/gin-gonic/gin"
)

// LikeHandler 处理文章点赞接口。
type LikeHandler struct {
	like *service.LikeService
}

func NewLikeHandler(like *service.LikeService) *LikeHandler {
	return &LikeHandler{like: like}
}

// LikeRoutes 注册受保护路由：点赞必须登录。
func (h *LikeHandler) LikeRoutes(protected *gin.RouterGroup) {
	protected.POST("/posts/:id/like", h.Like)
}

// likeResponse 是对外响应契约，固定三个字段。
type likeResponse struct {
	PostID    uint  `json:"post_id"`
	Liked     bool  `json:"liked"`
	LikeCount int64 `json:"like_count"`
}

// Like 处理 POST /api/v1/posts/{id}/like。
//
// @Summary 点赞文章
// @Description 登录用户对已发布文章点赞；同一用户重复点赞幂等，不重复计数。like_count 包含尚未落库的内存增量。
// @Tags posts
// @Security Bearer
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Success 200 {object} response.Response{data=likeResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文章不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/{id}/like [post]
func (h *LikeHandler) Like(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}

	userID := c.GetUint("user_id")
	if userID == 0 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return
	}

	res, err := h.like.Like(c.Request.Context(), userID, uint(id))
	if err != nil {
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "文章不存在")
			return
		}
		logger.FromContext(c.Request.Context()).Error("like post failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}

	response.Ok(c, likeResponse{
		PostID:    uint(id),
		Liked:     res.Liked,
		LikeCount: res.LikeCount,
	})
}
