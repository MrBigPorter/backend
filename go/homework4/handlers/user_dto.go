package handlers

import (
	"time"

	"blog/service"
)

// ProfileResponse 是用户资料的对外视图，恰好八个字段。
// 不包含 password、token_version、avatar_file_id、deleted_at；
// avatar_url 无头像时是空字符串，不是 null。
type ProfileResponse struct {
	ID        uint      `json:"id" example:"1"`                                      // 用户 ID
	Username  string    `json:"username" example:"alice"`                            // 用户名
	Email     string    `json:"email" example:"alice@example.com"`                   // 邮箱
	Nickname  string    `json:"nickname" example:"示例昵称"`                             // 昵称
	AvatarURL string    `json:"avatar_url" example:"https://example.com/avatar.png"` // 头像地址，无头像为空字符串
	Role      string    `json:"role" example:"user"`                                 // user / admin
	CreatedAt time.Time `json:"created_at"`                                          // 创建时间（RFC3339）
	UpdatedAt time.Time `json:"updated_at"`                                          // 更新时间（RFC3339）
}

// UpdateProfileRequest 是 PUT /users/me 的请求体。
// 目前只支持改昵称；avatar_file_id 在头像绑定功能里再加。
type UpdateProfileRequest struct {
	Nickname     *string `json:"nickname" example:"新昵称"`     // 可选；不传不修改
	AvatarFileID *uint   `json:"avatar_file_id" example:"1"` // 可选；已 complete 的头像文件 ID
}

// ChangePasswordRequest 是 PUT /users/me/password 的请求体。
// 长度、新旧密码是否相同等规则在 service 校验。
type ChangePasswordRequest struct {
	OldPassword string `json:"old_password" binding:"required" example:"example-old-password"` // 旧密码
	NewPassword string `json:"new_password" binding:"required" example:"example-new-password"` // 新密码，6–72 字节且不能与旧密码相同
}

// toProfileResponse 把 service 已投影好的资料转成 DTO。
// AvatarURL 是 *string，无头像时转成空字符串，避免解引用 nil。
func toProfileResponse(profile *service.ProfileResult) ProfileResponse {
	avatarURL := ""
	if profile.AvatarURL != nil {
		avatarURL = *profile.AvatarURL
	}
	return ProfileResponse{
		ID:        profile.ID,
		Username:  profile.Username,
		Email:     profile.Email,
		Nickname:  profile.Nickname,
		AvatarURL: avatarURL,
		Role:      profile.Role,
		CreatedAt: profile.CreatedAt,
		UpdatedAt: profile.UpdatedAt,
	}
}
