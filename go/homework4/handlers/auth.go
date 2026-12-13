// Package handlers 是 HTTP 层：只负责参数绑定、调用 service、把结果翻译成统一响应。
// 业务规则不写在这里，写进 service。
package handlers

import (
	"blog/pkg/logger"
	"blog/pkg/response"
	"blog/service"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
)

// AuthHandler 持有 auth 业务服务。
// 依赖由 main 通过 NewAuthHandler 注入，handler 自己不创建 service。
type AuthHandler struct {
	auth *service.AuthService
}

// NewAuthHandler 是构造函数：装配时传入已初始化好的 service。
func NewAuthHandler(auth *service.AuthService) *AuthHandler {
	return &AuthHandler{auth: auth}
}

// AuthRoutes 声明本模块的 HTTP 路由。
// router 包只需保证每个 handler 都有对应方法，不用知道具体路径。
// 路径是相对分组前缀的：这里写 "/register"，最终是 /api/v1/register。
func (h *AuthHandler) AuthRoutes(rg *gin.RouterGroup) {
	rg.POST("/register", h.Register)
	rg.POST("/login", h.Login)
	rg.GET("/auth/verify-email", h.VerifyEmail)
	rg.POST("/auth/resend-verification", h.ResendVerification)
}

// Register 处理 POST /api/v1/register。
// 流程：绑定并校验请求体 → 调 service → 把哨兵错误映射成 HTTP 状态码。
func (h *AuthHandler) Register(c *gin.Context) {
	// 1. 绑定 JSON。缺字段、类型不对、不是合法 JSON 都会在这里失败。
	var req registerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}

	// 2. 业务交给 service，handler 不做任何业务判断。
	user, err := h.auth.Register(c.Request.Context(), req.Username, req.Email, req.Password)

	if err != nil {
		// 校验失败（用户名格式、邮箱格式、密码长度等）。
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}
		// 用户名或邮箱已被占用，统一文案，不区分具体字段。
		if errors.Is(err, service.ErrUsernameTaken) || errors.Is(err, service.ErrEmailTaken) {
			response.Conflict(c, "用户名或邮箱已被注册")
			return
		}

		//  兜底：未知错误只记日志，响应里不暴露内部细节。
		logger.FromContext(c.Request.Context()).Error("register failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}

	// 3.成功返回 DTO 而不是 models.User，避免 password 等字段泄露。
	response.Created(c, toUserResponse(user))
}

// Login 处理 POST /api/v1/login。
// 流程：绑定 account/password → 调 service → 把哨兵错误映射成 400/401/500。
// 失败文案统一为“用户名或密码错误”，不区分账号不存在和密码错误。
func (h *AuthHandler) Login(c *gin.Context) {
	// 1. 绑定 JSON。缺字段、非法 JSON 都返回 400，与 service 的输入校验共用同一文案。
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}

	// 2. 登录逻辑全在 service：归一化、查用户、比对密码、版本自增、签发 token。
	result, err := h.auth.Login(c.Request.Context(), req.Account, req.Password)
	if err != nil {
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}

		// 账号不存在、密码错误、密码超长以外的凭据问题都走这里，响应必须一致。
		if errors.Is(err, service.ErrInvalidCredentials) {
			response.Unauthorized(c, "用户名或密码错误")
			return
		}

		if errors.Is(err, service.ErrEmailNotVerified) {
			response.EmailNotVerified(c, "邮箱未验证")
			return
		}

		logger.FromContext(c.Request.Context()).Error("login failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}

	// 3. 成功：token 不能被浏览器或代理缓存。
	c.Header("Cache-Control", "no-store")
	response.Ok(c, toLoginResponse(result.Token, result.User))
}

func (h *AuthHandler) VerifyEmail(c *gin.Context) {
	//校验参数query
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		response.BadRequest(c, "验证链接无效或已过期")
		return
	}
	//调用service
	err := h.auth.VerifyEmail(c.Request.Context(), token)
	if err != nil {
		if errors.Is(err, service.ErrInvalidVerificationToken) {
			response.BadRequest(c, "验证链接无效或已过期")
			return
		}
		respondInternal(c, err, "服务器内部错误")
		return
	}
	response.Ok(c, nil)
}

func (h *AuthHandler) ResendVerification(c *gin.Context) {
	var req resendVerificationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法") // 400/40000
		return
	}
	err := h.auth.RegisterVerifyResend(c.Request.Context(), req.Email, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidInput):
			response.BadRequest(c, "参数不合法")
		case errors.Is(err, service.ErrInvalidCredentials):
			response.Unauthorized(c, "用户名或密码错误")
		case errors.Is(err, service.ErrResendTooSoon):
			response.TooManyRequests(c, "操作过于频繁，请稍后再试", 60)
		default:
			logger.FromContext(c.Request.Context()).Error("resend verification failed", "err", err)
			respondInternal(c, err, "服务器内部错误") // 500/50000
		}
		return
	}

	response.Ok(c, nil)

}
