package handlers

import (
	"blog/models"
	"sort"
	"time"
)

type createPostRequest struct {
	Title   string   `json:"title" binding:"required" example:"示例标题"`   // 标题，非空
	Content string   `json:"content" binding:"required" example:"示例正文"` // 正文，非空
	Status  *string  `json:"status" example:"draft"`                    // nil = 缺失或 null，默认草稿；可选 draft/published
	Tags    []string `json:"tags" example:"go,backend"`                 // nil/[] = 不带标签；最多 5 个，归一化与上限在 service
}

type postResponse struct {
	ID        uint      `json:"id" example:"1"`                                      // 文章 ID
	Title     string    `json:"title" example:"示例标题"`                                // 标题
	Content   string    `json:"content" example:"示例正文"`                              // 正文
	UserID    uint      `json:"user_id" example:"1"`                                 // 作者用户 ID
	Username  string    `json:"username" example:"alice"`                            // 作者用户名
	Nickname  string    `json:"nickname" example:"示例昵称"`                             // 作者昵称
	AvatarURL string    `json:"avatar_url" example:"https://example.com/avatar.png"` // 作者头像地址，无头像为空字符串
	Status    string    `json:"status" example:"published"`                          // draft / published / archived
	ViewCount int64     `json:"view_count" example:"0"`                              // 浏览量
	Tags      []string  `json:"tags" example:"go,backend"`                           // 标签名，按字母序；无标签为 []
	CreatedAt time.Time `json:"created_at"`                                          // 创建时间（RFC3339）
	UpdatedAt time.Time `json:"updated_at"`                                          // 更新时间（RFC3339）
}

type postSummaryResponse struct {
	ID        uint      `json:"id" example:"1"`                                      // 文章 ID
	Title     string    `json:"title" example:"示例标题"`                                // 标题
	UserID    uint      `json:"user_id" example:"1"`                                 // 作者用户 ID
	Username  string    `json:"username" example:"alice"`                            // 作者用户名
	Nickname  string    `json:"nickname" example:"示例昵称"`                             // 作者昵称
	AvatarURL string    `json:"avatar_url" example:"https://example.com/avatar.png"` // 作者头像地址，无头像为空字符串
	Status    string    `json:"status" example:"published"`                          // draft / published / archived
	ViewCount int64     `json:"view_count" example:"0"`                              // 浏览量
	Tags      []string  `json:"tags" example:"go,backend"`                           // 标签名，按字母序；无标签为 []
	CreatedAt time.Time `json:"created_at"`                                          // 创建时间（RFC3339）
	UpdatedAt time.Time `json:"updated_at"`                                          // 更新时间（RFC3339）
}

// 用普通 string，{} 和 {"title":""} 都是 ""，没法区分“没传”和“传了空”
// 空值判断交给 service
type updatePostRequest struct {
	Title   *string   `json:"title" example:"新标题"`   // 可选；不传不修改
	Content *string   `json:"content" example:"新正文"` // 可选；不传不修改
	Tags    *[]string `json:"tags" example:"go"`     // 可选；nil = 不动；[] = 清空；非空 = 整体替换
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
	Items []postSummaryResponse `json:"items"`              // 热门文章摘要，按浏览量降序
	Limit int                   `json:"limit" example:"10"` // 实际生效的返回条数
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
