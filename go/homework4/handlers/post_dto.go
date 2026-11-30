package handlers

import (
	"blog/models"
	"time"
)

type createPostRequest struct {
	Title   string `json:"title" binding:"required"`
	Content string `json:"content" binding:"required"`
}

type postResponse struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type deletePostRequest struct {
	ID     uint `json:"id" binding:"required"`
	UserID uint `json:"user_id" binding:"required"`
}

// 用普通 string，{} 和 {"title":""} 都是 ""，没法区分“没传”和“传了空”
// 空值判断交给 service
type updatePostRequest struct {
	Title   *string `json:"title"`
	Content *string `json:"content"`
}

func toPostResponse(p *models.Post) postResponse {
	return postResponse{
		ID:        p.ID,
		Title:     p.Title,
		Content:   p.Content,
		UserID:    p.UserID,
		Username:  p.User.Username,
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}
}

func toPostResponses(posts []models.Post) []postResponse {
	result := make([]postResponse, 0, len(posts))
	for i := range posts {
		result = append(result, toPostResponse(&posts[i]))
	}
	return result
}
