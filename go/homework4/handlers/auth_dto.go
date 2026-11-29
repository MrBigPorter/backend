package handlers

import (
	"blog/models"
	"time"
)

// registerRequest 是 POST /api/v1/register 的请求体。
// binding:"required" 交给 Gin 做“字段存在且非空”的检查；
// 格式与长度规则（用户名 3–50、密码 6–72 字节等）在 service 里校验。
type registerRequest struct {
	Username string `json:"username" binding:"required"`
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// loginRequest 是 POST /api/v1/login 的请求体。
// account 同时接受 username 和 email，由 service 统一归一化后查询。
type loginRequest struct {
	Account  string `json:"account" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// userResponse 是用户信息的对外视图。
// 只挑可以公开的字段，password、token_version 等内部字段不进来，
// 这样即使以后给 User 加敏感列，也不会顺手泄露。
type userResponse struct {
	ID        uint      `json:"id"`
	Username  string    `json:"username"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

// loginResponse 是登录成功的 data：token 给客户端保存，user 用于渲染当前用户。
type loginResponse struct {
	Token string       `json:"token"`
	User  userResponse `json:"user"`
}

// toUserResponse 把数据库模型转成对外结构，注册和登录共用。
func toUserResponse(u *models.User) userResponse {
	return userResponse{
		ID:        u.ID,
		Username:  u.Username,
		Email:     u.Email,
		CreatedAt: u.CreatedAt,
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
