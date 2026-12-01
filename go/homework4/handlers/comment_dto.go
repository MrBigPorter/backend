package handlers

import (
	"blog/models"
	"time"
)

type commentRequest struct {
	Content string `json:"content" binding:"required"`
}

type commentResponse struct {
	ID        uint      `json:"id"`
	Content   string    `json:"content"`
	PostID    uint      `json:"post_id"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
}

func toCommentResponse(comment models.Comment) commentResponse {
	return commentResponse{
		ID:        comment.ID,
		PostID:    comment.PostID,
		UserID:    comment.UserID,
		Content:   comment.Content,
		Username:  comment.User.Username,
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
