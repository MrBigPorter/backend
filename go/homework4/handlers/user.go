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
	protected.PUT("/users/me/password", h.ChangePassword)
}

// GetProfile 处理 GET /api/v1/users/me。
// 响应恰好八个字段；这是个人信息，显式禁止中间层缓存。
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
// 目前只接受 nickname；格式校验在 service，成功后返回更新后的完整资料。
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

// ChangePassword 处理 PUT /api/v1/users/me/password。
// 成功后 service 已递增 token_version，所有旧 token（包括当前 token）立即失效。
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
