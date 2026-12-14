package handlers

import (
	"blog/models"
	"sort"
	"time"
)

type createPostRequest struct {
	Title   string   `json:"title" binding:"required"`
	Content string   `json:"content" binding:"required"`
	Status  *string  `json:"status"` // nil = 缺失或 null
	Tags    []string `json:"tags"`   // nil/[] = 不带标签；归一化与上限在 service
}

type postResponse struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Nickname  string    `json:"nickname"`
	AvatarURL string    `json:"avatar_url"`
	Status    string    `json:"status"`
	ViewCount int64     `json:"view_count"`
	Tags      []string  `json:"tags"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type postSummaryResponse struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Nickname  string    `json:"nickname"`
	AvatarURL string    `json:"avatar_url"`
	Status    string    `json:"status"`
	ViewCount int64     `json:"view_count"`
	Tags      []string  `json:"tags"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// 用普通 string，{} 和 {"title":""} 都是 ""，没法区分“没传”和“传了空”
// 空值判断交给 service
type updatePostRequest struct {
	Title   *string   `json:"title"`
	Content *string   `json:"content"`
	Tags    *[]string `json:"tags"` // nil = 不动；[] = 清空；非空 = 整体替换
}

// tagNames 把模型里的标签转成响应用的名字切片。
// 排序后再输出，保证接口结果稳定（不依赖 Preload 的行顺序）；
// 无标签返回空切片而不是 nil，JSON 里输出 [] 而不是 null。
func tagNames(p *models.Post) []string {
	names := make([]string, 0, len(p.Tags))
	for _, tag := range p.Tags {
		names = append(names, tag.Name)
	}
	sort.Strings(names)
	return names
}

// hotResponse 是热门接口的 data，只有两个字段。
type hotResponse struct {
	Items []postSummaryResponse `json:"items"`
	Limit int                   `json:"limit"`
}

func toPostResponse(p *models.Post) postResponse {
	return postResponse{
		ID:        p.ID,
		Title:     p.Title,
		Content:   p.Content,
		UserID:    p.UserID,
		Username:  p.User.Username,
		Nickname:  p.User.Nickname,
		AvatarURL: p.User.AvatarURL,
		Status:    p.Status,
		ViewCount: p.ViewCount,
		Tags:      tagNames(p),
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}
}

func toPostResponses(posts []models.Post) []postSummaryResponse {
	result := make([]postSummaryResponse, 0, len(posts))
	for i := range posts {
		result = append(result, toPostSummary(&posts[i]))
	}
	return result
}

func toPostSummary(p *models.Post) postSummaryResponse {
	return postSummaryResponse{
		ID:        p.ID,
		Title:     p.Title,
		UserID:    p.UserID,
		Username:  p.User.Username,
		Nickname:  p.User.Nickname,
		AvatarURL: p.User.AvatarURL,
		Status:    p.Status,
		ViewCount: p.ViewCount,
		Tags:      tagNames(p),
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}
}
