package handlers

import (
	"errors"

	"blog/pkg/logger"
	"blog/pkg/response"
	"blog/repository"
	"blog/service"

	"github.com/gin-gonic/gin"
)

// UserHandler 处理当前登录用户自己的资料接口。
// 只负责参数绑定、调用 service 和错误映射，业务规则留在 AuthService。
type UserHandler struct {
	auth  *service.AuthService
	users *service.UserService
}

// NewUserHandler 注入用户资料所需的 service。
// 传指针是为了让所有请求共享同一个 AuthService 实例。
func NewUserHandler(auth *service.AuthService, users *service.UserService) *UserHandler {
	return &UserHandler{auth: auth, users: users}
}

// UserRoutes 注册 /users/me 下的路由。
// protected 分组已由 router 统一挂上 RequireAuth。
func (h *UserHandler) UserRoutes(protected *gin.RouterGroup) {
	protected.GET("/users/me", h.GetProfile)
	protected.PUT("/users/me", h.UpdateProfile)
	protected.DELETE("/users/me/avatar", h.DeleteAvatar)
	protected.PUT("/users/me/password", h.ChangePassword)
}

// GetProfile 处理 GET /api/v1/users/me。
// 响应恰好八个字段；这是个人信息，显式禁止中间层缓存。
//
// @Summary 获取当前用户资料
// @Description 返回当前登录用户的八字段资料，响应带 Cache-Control: no-store。
// @Tags users
// @Security Bearer
// @Produce json
// @Success 200 {object} response.Response{data=ProfileResponse}
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "用户不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/users/me [get]
func (h *UserHandler) GetProfile(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}

	profile, err := h.auth.FindProfileByID(c.Request.Context(), userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			response.NotFound(c, "用户不存在")
			return
		}
		logger.FromContext(c.Request.Context()).Error("get user profile failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}

	c.Header("Cache-Control", "no-store")
	response.Ok(c, toProfileResponse(profile))
}

// UpdateProfile 处理 PUT /api/v1/users/me。
// 昵称和头像都可选、可同时传；格式校验在 service，成功后返回更新后的完整资料。
//
// @Summary 更新当前用户资料
// @Description nickname 与 avatar_file_id 都可选、可同时传；上传功能关闭时绑定头像返回 503。
// @Tags users
// @Security Bearer
// @Accept json
// @Produce json
// @Param request body UpdateProfileRequest true "更新资料请求体"
// @Success 200 {object} response.Response{data=ProfileResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）或头像文件状态不对（40001）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 403 {object} response.Response "无权限（40300）"
// @Failure 404 {object} response.Response "用户不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Failure 503 {object} response.Response "上传功能暂不可用（50301）"
// @Router /api/v1/users/me [put]
func (h *UserHandler) UpdateProfile(c *gin.Context) {
	var req UpdateProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}

	userID, ok := currentUserID(c)
	if !ok {
		return
	}

	profile, err := h.users.UpdateProfile(c.Request.Context(), userID, req.Nickname, req.AvatarFileID)
	if err != nil {
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}
		if errors.Is(err, service.ErrAvatarFileInvalid) {
			response.BusinessBadRequest(c, "文件状态不对")
			return
		}
		// 上传功能被关闭：头像绑定依赖对象存储，按服务不可用返回，而不是 404/400。
		if errors.Is(err, service.ErrFileServiceUnavailable) {
			response.Unavailable(c, "上传功能暂不可用")
			return
		}
		if errors.Is(err, repository.ErrNotFound) {
			response.NotFound(c, "用户不存在")
			return
		}
		if errors.Is(err, service.ErrForbidden) {
			response.Forbidden(c, "无权限")
			return
		}
		logger.FromContext(c.Request.Context()).Error("update profile failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}

	response.Ok(c, toProfileResponse(profile))
}

// DeleteAvatar 处理 DELETE /api/v1/users/me/avatar。
// 没有头像时也返回 200（幂等）；成功返回解绑后的完整资料。
//
// @Summary 解绑当前用户头像
// @Description 没有头像时也返回 200（幂等）；头像文件正在使用或转码中返回 409。
// @Tags users
// @Security Bearer
// @Produce json
// @Success 200 {object} response.Response{data=ProfileResponse}
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "用户不存在（40400）"
// @Failure 409 {object} response.Response "文件正在使用或转码中（40900）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/users/me/avatar [delete]
func (h *UserHandler) DeleteAvatar(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		return
	}

	profile, err := h.users.DeleteAvatar(c.Request.Context(), userID)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNotFound):
			response.NotFound(c, "用户不存在")
		case errors.Is(err, repository.ErrFileInUse):
			response.Conflict(c, "文件正在使用或转码中，无法删除")
		default:
			logger.FromContext(c.Request.Context()).Error("delete avatar failed", "err", err)
			respondInternal(c, err, "服务器内部错误")
		}
		return
	}

	response.Ok(c, toProfileResponse(profile))
}

// ChangePassword 处理 PUT /api/v1/users/me/password。
// 成功后 service 已递增 token_version，所有旧 token（包括当前 token）立即失效。
//
// @Summary 修改密码
// @Description 成功后递增 token_version，所有旧 token（包括当前 token）立即失效，需要重新登录。
// @Tags users
// @Security Bearer
// @Accept json
// @Produce json
// @Param request body ChangePasswordRequest true "修改密码请求体"
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response "参数不合法（40000）或旧密码不正确（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/users/me/password [put]
func (h *UserHandler) ChangePassword(c *gin.Context) {
	var req ChangePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}

	userID, ok := currentUserID(c)
	if !ok {
		return
	}

	if err := h.auth.ChangePassword(c.Request.Context(), userID, req.OldPassword, req.NewPassword); err != nil {
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}
		if errors.Is(err, service.ErrWrongPassword) {
			response.BadRequest(c, "旧密码不正确")
			return
		}
		logger.FromContext(c.Request.Context()).Error("change password failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}

	c.Header("Cache-Control", "no-store")
	response.Ok(c, nil)
}
