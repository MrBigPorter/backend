package handlers

import (
	"time"

	"blog/service"
)

// ProfileResponse 是用户资料的对外视图，恰好八个字段。
// 不包含 password、token_version、avatar_file_id、deleted_at；
// avatar_url 无头像时是空字符串，不是 null。
type ProfileResponse struct {
	ID        uint      `json:"id"`
	Username  string    `json:"username"`
	Email     string    `json:"email"`
	Nickname  string    `json:"nickname"`
	AvatarURL string    `json:"avatar_url"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// UpdateProfileRequest 是 PUT /users/me 的请求体。
// 目前只支持改昵称；avatar_file_id 在头像绑定功能里再加。
type UpdateProfileRequest struct {
	Nickname     *string `json:"nickname"`
	AvatarFileID *uint   `json:"avatar_file_id"`
}

// ChangePasswordRequest 是 PUT /users/me/password 的请求体。
// 长度、新旧密码是否相同等规则在 service 校验。
type ChangePasswordRequest struct {
	OldPassword string `json:"old_password" binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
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
