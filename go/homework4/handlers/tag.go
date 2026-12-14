package handlers

import (
	"blog/pkg/logger"
	"blog/pkg/response"
	"blog/service"

	"github.com/gin-gonic/gin"
)

// TagHandler 只提供标签的公开只读接口。
type TagHandler struct {
	tags *service.TagService
}

func NewTagHandler(tags *service.TagService) *TagHandler {
	return &TagHandler{tags: tags}
}

// TagRoutes 挂在公开组：标签列表是匿名可读的，沿用 IP 限流。
func (h *TagHandler) TagRoutes(public *gin.RouterGroup) {
	public.GET("/tags", h.List)
}

// tagListResponse 是 GET /tags 的 data；标签量小，不分页。
type tagListResponse struct {
	Items []service.TagSummary `json:"items"`
}

// List 返回全部标签及已发布文章数，按文章数降序、标签名升序。
func (h *TagHandler) List(c *gin.Context) {
	items, err := h.tags.List(c.Request.Context())
	if err != nil {
		logger.FromContext(c.Request.Context()).Error("get tag list failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	response.Ok(c, tagListResponse{Items: items})
}
