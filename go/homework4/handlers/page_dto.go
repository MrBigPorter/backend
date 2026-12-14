package handlers

import (
	"blog/pkg/pagination"

	"github.com/gin-gonic/gin"
)

// pageResponse 是列表接口的 JSON 信封，恰好六个字段。
// 内部使用的是 pagination.Page（Items/Total/Page/Size），
// 这里额外暴露由 TotalPages()/HasNext() 算出的两个派生值。
// T 是列表元素类型：文章摘要、评论等。
type pageResponse[T any] struct {
	Items      []T   `json:"items"`                   // 当前页数据；空结果输出 []，不是 null
	Page       int   `json:"page" example:"1"`        // 当前页码，从 1 开始
	Size       int   `json:"size" example:"10"`       // 每页条数
	Total      int64 `json:"total" example:"42"`      // 过滤后的总条数，来自数据库 count(*)
	TotalPages int   `json:"total_pages" example:"5"` // 总页数，向上取整；total=0 时为 0
	HasNext    bool  `json:"has_next" example:"true"` // 当前页之后是否还有数据
}

// newPageResponse 把内部的分页结果转成对外 DTO。
// 只做三件事：补空切片、搬运四个原始值、调用方法算两个派生值。
// 不查库、不做业务判断，方便 handler 在多个列表接口复用。
func newPageResponse[T any](p pagination.Page[T]) pageResponse[T] {
	// Go 的 nil 切片会被 encoding/json 序列化成 null，
	// 前端通常按数组处理 items，所以这里统一换成空切片。
	items := p.Items
	if items == nil {
		items = make([]T, 0)
	}
	return pageResponse[T]{
		Items:      items,
		Page:       p.Page,
		Size:       p.Size,
		Total:      p.Total,
		TotalPages: p.TotalPages(),
		HasNext:    p.HasNext(),
	}
}

// parsePage 读取 URL 查询参数 page/size 并做归一化。
// 空参数走默认值；非整数、小数、溢出返回 pagination.ErrInvalid，
// 由调用方映射成 400/40000，不在这里直接写响应。
func parsePage(c *gin.Context) (pagination.Params, error) {
	return pagination.Parse(c.Query("page"), c.Query("size"))
}
