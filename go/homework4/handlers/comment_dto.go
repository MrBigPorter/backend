package handlers

import (
	"blog/models"
	"time"
)

type commentRequest struct {
	Content string `json:"content" binding:"required" example:"这是一条示例评论"` // 评论内容，1–1000 字符
}

// commentReviewRequest 是管理端审核请求体：只接受 approved/rejected。
// 不设 binding:required，让空值也进入 service 统一返回 400。
type commentReviewRequest struct {
	Status string `json:"status" enums:"approved,rejected" example:"approved"` // 审核结果：approved 通过、rejected 拒绝
}

type commentResponse struct {
	ID        uint      `json:"id" example:"1"`                                      // 评论 ID
	Content   string    `json:"content" example:"这是一条示例评论"`                          // 评论内容
	PostID    uint      `json:"post_id" example:"1"`                                 // 所属文章 ID
	UserID    uint      `json:"user_id" example:"1"`                                 // 评论作者用户 ID
	Username  string    `json:"username" example:"alice"`                            // 评论作者用户名
	Nickname  string    `json:"nickname" example:"示例昵称"`                             // 评论作者昵称
	AvatarURL string    `json:"avatar_url" example:"https://example.com/avatar.png"` // 评论作者头像地址，无头像为空字符串
	Status    string    `json:"status" example:"approved"`                           // pending / approved / rejected
	CreatedAt time.Time `json:"created_at"`                                          // 创建时间（RFC3339）
}

func toCommentResponse(comment models.Comment) commentResponse {
	return commentResponse{
		ID:        comment.ID,
		PostID:    comment.PostID,
		UserID:    comment.UserID,
		Content:   comment.Content,
		Username:  comment.User.Username,
		Nickname:  comment.User.Nickname,
		AvatarURL: comment.User.AvatarURL,
		Status:    comment.Status,
		CreatedAt: comment.CreatedAt,
	}
}

func toCommentResponses(comments []models.Comment) []commentResponse {
	res := make([]commentResponse, 0, len(comments))
	for i := range comments {
		res = append(res, toCommentResponse(comments[i]))
	}
	return res
}
