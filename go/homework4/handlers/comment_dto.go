package handlers

import (
	"blog/models"
	"time"
)

type commentRequest struct {
	Content string `json:"content" binding:"required"`
}

// commentReviewRequest 是管理端审核请求体：只接受 approved/rejected。
// 不设 binding:required，让空值也进入 service 统一返回 400。
type commentReviewRequest struct {
	Status string `json:"status"`
}

type commentResponse struct {
	ID        uint      `json:"id"`
	Content   string    `json:"content"`
	PostID    uint      `json:"post_id"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Nickname  string    `json:"nickname"`
	AvatarURL string    `json:"avatar_url"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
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
