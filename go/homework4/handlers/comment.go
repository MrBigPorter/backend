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

// CommentRoutes 设置评论相关的路由。
// admin 组由 router 挂 RequireAuth + RequireAdmin，只有管理员能到达审核接口。
func (h *CommentHandler) CommentRoutes(public, protected, admin *gin.RouterGroup) {
	public.GET("/posts/:id/comments", h.List)
	protected.POST("/posts/:id/comments", h.Create)
	protected.DELETE("/comments/:id", h.Delete)
	admin.GET("/comments/pending", h.ListPending)
	admin.PATCH("/comments/:id/status", h.Review)
}

// Create 处理 POST /api/v1/posts/{id}/comments。
//
// @Summary 创建评论
// @Description 登录用户对文章发表评论；新评论默认进入 pending 状态，管理员审核通过后公开展示。
// @Tags comments
// @Security Bearer
// @Accept json
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Param request body commentRequest true "评论请求体"
// @Success 201 {object} response.Response{data=commentResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文章不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/{id}/comments [post]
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

// List 处理 GET /api/v1/posts/{id}/comments。
//
// @Summary 评论列表
// @Description 公开接口，只返回审核通过（approved）的评论，分页信封共六个字段。
// @Tags comments
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Param page query int false "页码，从 1 开始" default(1)
// @Param size query int false "每页条数" default(10)
// @Success 200 {object} response.Response{data=pageResponse[commentResponse]}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 404 {object} response.Response "文章不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/{id}/comments [get]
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

// Delete 处理 DELETE /api/v1/comments/{id}。
//
// @Summary 删除评论
// @Description 仅评论作者本人或管理员可删除。
// @Tags comments
// @Security Bearer
// @Produce json
// @Param id path int true "评论 ID" minimum(1)
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 403 {object} response.Response "无权限删除该评论（40300）"
// @Failure 404 {object} response.Response "评论不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/comments/{id} [delete]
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

// ListPending 返回待审核评论队列（仅管理员）。
// 复用评论列表的六字段信封与九字段 DTO。
//
// @Summary 待审核评论列表（管理员）
// @Description 需要 admin 角色；返回 pending 状态评论的分页列表。
// @Tags admin
// @Security Bearer
// @Produce json
// @Param page query int false "页码，从 1 开始" default(1)
// @Param size query int false "每页条数" default(10)
// @Success 200 {object} response.Response{data=pageResponse[commentResponse]}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 403 {object} response.Response "无权限（40300）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/admin/comments/pending [get]
func (h *CommentHandler) ListPending(c *gin.Context) {
	// 分页参数：非法直接 400，不查库
	params, err := parsePage(c)
	if err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	page, err := h.comment.ListPending(c.Request.Context(), params)
	if err != nil {
		logger.FromContext(c.Request.Context()).Error("list pending comments failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	response.Ok(c, newPageResponse(pagination.Page[commentResponse]{
		Items: toCommentResponses(page.Items),
		Total: page.Total,
		Page:  page.Page,
		Size:  page.Size,
	}))
}

// Review 审核评论（仅管理员）：approved 通过、rejected 拒绝。
//
// @Summary 审核评论（管理员）
// @Description 需要 admin 角色；只接受 approved 或 rejected，已审核过的评论返回 409。
// @Tags admin
// @Security Bearer
// @Accept json
// @Produce json
// @Param id path int true "评论 ID" minimum(1)
// @Param request body commentReviewRequest true "审核请求体"
// @Success 200 {object} response.Response{data=commentResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 403 {object} response.Response "无权限（40300）"
// @Failure 404 {object} response.Response "评论不存在（40400）"
// @Failure 409 {object} response.Response "评论已审核（40900）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/admin/comments/{id}/status [patch]
func (h *CommentHandler) Review(c *gin.Context) {
	// 评论 ID 非法时不查库
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}
	// 请求体非法（含空 status）也走 400；具体状态值由 service 校验。
	req := commentReviewRequest{}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	comment, err := h.comment.ReviewComment(c.Request.Context(), uint(id), req.Status)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidInput):
			response.BadRequest(c, "参数不合法")
		case errors.Is(err, service.ErrCommentNotFound):
			response.NotFound(c, "评论不存在")
		case errors.Is(err, service.ErrCommentAlreadyReviewed):
			response.Conflict(c, "评论已审核")
		default:
			logger.FromContext(c.Request.Context()).Error("review comment failed", "err", err)
			respondInternal(c, err, "服务器内部错误")
		}
		return
	}
	response.Ok(c, toCommentResponse(*comment))
}
