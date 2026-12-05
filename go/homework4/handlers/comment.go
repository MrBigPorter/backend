package handlers

import (
	"blog/pkg/logger"
	"blog/pkg/pagination"
	"blog/pkg/response"
	"blog/service"
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
)

// CommentHandler 处理评论相关的 HTTP 请求
type CommentHandler struct {
	comment *service.CommentService
}

// NewCommentHandler 创建一个新的 CommentHandler 实例
func NewCommentHandler(comment *service.CommentService) *CommentHandler {
	return &CommentHandler{comment: comment}
}

// CommentRoutes 设置评论相关的路由
func (h *CommentHandler) CommentRoutes(public, protected *gin.RouterGroup) {
	public.GET("/posts/:id/comments", h.List)
	protected.POST("/posts/:id/comments", h.Create)
	protected.DELETE("/comments/:id", h.Delete)
}

// Create 创建评论
func (h *CommentHandler) Create(c *gin.Context) {
	//取得ID->校验ID
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}
	//检验参数
	req := commentRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	//校验用户是否登录
	userID := c.GetUint("user_id")
	if userID == 0 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return
	}
	// 调用service
	comment, err := h.comment.Create(c.Request.Context(), userID, uint(id), req.Content)
	if err != nil {
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "文章不存在")
			return
		}
		logger.FromContext(c.Request.Context()).Error("create comment failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	//返回结果
	response.Created(c, toCommentResponse(*comment))
}

// 获取评论列表
func (h *CommentHandler) List(c *gin.Context) {
	// 获取文章ID -> c.param("id") -> strconv.Atoi -> uint
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}
	// 分页参数：非法直接 400，不查库
	params, err := parsePage(c)
	if err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	// 调用service.ListByPost
	page, err := h.comment.ListByPost(c.Request.Context(), uint(id), params)
	if err != nil {
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "文章不存在")
			return
		}
		logger.FromContext(c.Request.Context()).Error("list comments failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	// 六字段信封：items 为评论 DTO 数组
	response.Ok(c, newPageResponse(pagination.Page[commentResponse]{
		Items: toCommentResponses(page.Items),
		Total: page.Total,
		Page:  page.Page,
		Size:  page.Size,
	}))
}

// 删除评论
func (h *CommentHandler) Delete(c *gin.Context) {
	// 获取评论ID -> c.param("id") -> strconv.Atoi -> uint
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}
	// 获取用户ID -> c.GetUint("user_id")
	userID := c.GetUint("user_id")
	if userID == 0 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return
	}
	// 调用service.Delete
	err = h.comment.Delete(c.Request.Context(), userID, uint(id))
	if err != nil {
		if errors.Is(err, service.ErrCommentNotFound) {
			response.NotFound(c, "评论不存在")
			return
		}
		if errors.Is(err, service.ErrForbidden) {
			response.Forbidden(c, "没有权限删除该评论")
			return
		}
		logger.FromContext(c.Request.Context()).Error("delete comment failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	// 返回结果
	response.Ok(c, nil)
}
