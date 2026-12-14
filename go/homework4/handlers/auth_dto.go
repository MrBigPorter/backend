package handlers

import (
	"blog/models"
)

// registerRequest 是 POST /api/v1/register 的请求体。
// binding:"required" 交给 Gin 做“字段存在且非空”的检查；
// 格式与长度规则（用户名 3–50、密码 6–72 字节等）在 service 里校验。
type registerRequest struct {
	Username string `json:"username" binding:"required" example:"alice"`            // 用户名，3–50 字符
	Email    string `json:"email" binding:"required" example:"alice@example.com"`   // 邮箱，需通过格式校验
	Password string `json:"password" binding:"required" example:"example-password"` // 密码，6–72 字节
}

// loginRequest 是 POST /api/v1/login 的请求体。
// account 同时接受 username 和 email，由 service 统一归一化后查询。
type loginRequest struct {
	Account  string `json:"account" binding:"required" example:"alice"`             // 用户名或邮箱
	Password string `json:"password" binding:"required" example:"example-password"` // 密码
}

// userResponse 与 ProfileResponse 共用同一份对外视图，
// 保证注册、登录、资料接口返回的用户字段完全一致。
// 仍然不包含 password、token_version、avatar_file_id、deleted_at。
type userResponse = ProfileResponse

// loginResponse 是登录成功的 data：token 给客户端保存，user 用于渲染当前用户。
type loginResponse struct {
	Token string       `json:"token" example:"example.jwt.token"` // JWT，后续请求放在 Authorization: Bearer <token>
	User  userResponse `json:"user"`                              // 当前用户资料
}

// 必须带密码：否则任何人都能凭一个邮箱替别人刷验证信。
type resendVerificationRequest struct {
	Email    string `json:"email" binding:"required" example:"alice@example.com"`   // 注册邮箱
	Password string `json:"password" binding:"required" example:"example-password"` // 账号密码
}

// toUserResponse 把数据库模型转成八字段对外结构，注册和登录共用。
// avatar_url 是 *string，无头像时转成空字符串，避免解引用 nil。
func toUserResponse(u *models.User) userResponse {
	avatarURL := ""
	if u.AvatarURL != nil {
		avatarURL = *u.AvatarURL
	}
	return userResponse{
		ID:        u.ID,
		Username:  u.Username,
		Email:     u.Email,
		Nickname:  u.Nickname,
		AvatarURL: avatarURL,
		Role:      u.Role,
		CreatedAt: u.CreatedAt,
		UpdatedAt: u.UpdatedAt,
	}
}

// toLoginResponse 组装登录成功响应。
// 注意调到这里时 user 已经被 service 更新过 token_version，但 DTO 不暴露该字段。
func toLoginResponse(token string, u *models.User) loginResponse {
	return loginResponse{
		Token: token,
		User:  toUserResponse(u),
	}
}
