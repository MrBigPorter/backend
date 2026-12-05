package pagination

// 分页参数的默认值与上限。handler 解析请求时统一走 Normalize，
// 避免每个接口各写一套默认值和边界判断。
const (
	DefaultPage = 1         // 不传 page 时从第 1 页开始
	DefaultSize = 10        // 不传 size 时每页 10 条
	MaxPage     = 1_000_000 // 防止 OFFSET 过大，跳过的行数不能无限增长
	MaxSize     = 100       // 每页最多 100 条，避免一次拉取过多数据
)

// Params 是归一化后的分页参数，直接用于 SQL 的 LIMIT/OFFSET。
type Params struct {
	Page   int // 页码，从 1 开始
	Size   int // 每页条数，1..MaxSize
	Offset int // 跳过多少条：(Page-1)*Size
	Limit  int // 最多取多少条：等于 Size
}

// Normalize 把外部传入的 page/size 收敛到合法范围：
//   - page 默认 1，范围 1..MaxPage
//   - size 默认 10，范围 1..MaxSize
//   - Offset = (Page-1)*Size，Limit = Size
//
// 非法值不报错，直接取最近的合法值；是否返回 400 由 handler 层决定。
func Normalize(page, size int) Params {
	if page <= 0 {
		page = DefaultPage
	}
	if page > MaxPage {
		page = MaxPage
	}
	if size <= 0 {
		size = DefaultSize
	}
	if size > MaxSize {
		size = MaxSize
	}
	return Params{
		Page:   page,
		Size:   size,
		Offset: (page - 1) * size,
		Limit:  size,
	}
}

// Page 是列表接口的统一分页结果，handler 再把它转成 JSON 信封：
//
//	{"items":[...],"total":11,"page":1,"size":10,"total_pages":2,"has_next":true}
//
// T 是列表元素类型（文章、评论等），同一套分页逻辑可以复用。
// Items 只装当前页的数据；Total 是过滤后的总条数，由数据库 count 得出。
type Page[T any] struct {
	Items []T   // 当前页数据，空结果也应是空切片而不是 nil
	Total int64 // 满足过滤条件的总条数
	Page  int   // 当前页码，从 1 开始
	Size  int   // 每页条数
}

// TotalPages 返回总页数，向上取整。
// 例如 Total=11、Size=10 时为 2 页；Total=0 时为 0 页。
func (p Page[T]) TotalPages() int {
	if p.Size <= 0 {
		return 0
	}
	// 整数除法默认向下取整；加 Size-1 后等价于向上取整。
	return int((p.Total + int64(p.Size) - 1) / int64(p.Size))
}

// HasNext 表示当前页之后是否还有数据。
// 当前页已经数到第 Page*Size 条，小于 Total 就说明还有下一页。
func (p Page[T]) HasNext() bool {
	return p.Page*p.Size < int(p.Total)
}
