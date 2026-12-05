package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"blog/pkg/pagination"
)

// 3.4：公开列表的分页与搜索。
// SQL 细节由 repository 测试覆盖，这里验 service 三件事：
// 搜索词校验、参数是否原样传给 repository、结果是否装进 pagination.Page。
func TestListPagedAndSearch(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")
	ctx := context.Background()

	t.Run("空表", func(t *testing.T) {
		page, err := svc.List(ctx, "", pagination.Normalize(1, 10))
		if err != nil {
			t.Fatalf("查询空列表失败: %v", err)
		}
		if page.Items == nil || len(page.Items) != 0 {
			t.Fatalf("空表 items = %#v, 期望非 nil 空切片", page.Items)
		}
		if page.Total != 0 || page.Page != 1 || page.Size != 10 {
			t.Fatalf("空表分页信息不对: %+v", page)
		}
		if page.TotalPages() != 0 || page.HasNext() {
			t.Fatalf("空表 total_pages/has_next 不对: %d, %v", page.TotalPages(), page.HasNext())
		}
	})

	p1 := mustCreatePost(t, svc, user.ID, "Go 并发入门", "内容1")
	p2 := mustCreatePost(t, svc, user.ID, "并发模型对比", "内容2")
	p3 := mustCreatePost(t, svc, user.ID, "无关文章", "内容3")
	// 草稿不可见，也不计入 total。
	mustCreateDraftPost(t, svc, user.ID, "并发草稿", "内容4")

	t.Run("第一页", func(t *testing.T) {
		page, err := svc.List(ctx, "", pagination.Normalize(1, 2))
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if page.Total != 3 {
			t.Fatalf("total = %d, want 3", page.Total)
		}
		if len(page.Items) != 2 {
			t.Fatalf("len(items) = %d, want 2", len(page.Items))
		}
		if page.Items[0].ID != p3.ID || page.Items[1].ID != p2.ID {
			t.Fatalf("排序不对: %d, %d", page.Items[0].ID, page.Items[1].ID)
		}
		if page.Items[0].User.Username != "porter" {
			t.Fatalf("作者没有加载: %+v", page.Items[0].User)
		}
		if page.TotalPages() != 2 || !page.HasNext() {
			t.Fatalf("total_pages/has_next 不对: %d, %v", page.TotalPages(), page.HasNext())
		}
	})

	t.Run("最后一页", func(t *testing.T) {
		page, err := svc.List(ctx, "", pagination.Normalize(2, 2))
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if page.Total != 3 || len(page.Items) != 1 || page.Items[0].ID != p1.ID {
			t.Fatalf("最后一页不对: total=%d items=%+v", page.Total, page.Items)
		}
		if page.HasNext() {
			t.Fatal("最后一页 has_next 应为 false")
		}
	})

	t.Run("越界页", func(t *testing.T) {
		page, err := svc.List(ctx, "", pagination.Normalize(3, 2))
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if page.Total != 3 {
			t.Fatalf("越界页 total = %d, want 3", page.Total)
		}
		if page.Items == nil || len(page.Items) != 0 {
			t.Fatalf("越界页 items = %#v, 期望 []", page.Items)
		}
	})

	t.Run("搜索命中并排除草稿", func(t *testing.T) {
		page, err := svc.List(ctx, "并发", pagination.Normalize(1, 10))
		if err != nil {
			t.Fatalf("搜索失败: %v", err)
		}
		if page.Total != 2 || len(page.Items) != 2 {
			t.Fatalf("搜索 total=%d len=%d, want 2/2", page.Total, len(page.Items))
		}
		got := map[uint]bool{page.Items[0].ID: true, page.Items[1].ID: true}
		if !got[p1.ID] || !got[p2.ID] {
			t.Fatalf("搜索结果不对: %v", got)
		}
	})

	t.Run("搜索词先 trim", func(t *testing.T) {
		page, err := svc.List(ctx, "  并发  ", pagination.Normalize(1, 10))
		if err != nil {
			t.Fatalf("搜索失败: %v", err)
		}
		if page.Total != 2 {
			t.Fatalf("trim 后 total = %d, want 2", page.Total)
		}
	})

	t.Run("搜索无结果", func(t *testing.T) {
		page, err := svc.List(ctx, "不存在的标题", pagination.Normalize(1, 10))
		if err != nil {
			t.Fatalf("搜索失败: %v", err)
		}
		if page.Total != 0 || len(page.Items) != 0 {
			t.Fatalf("无结果 total=%d items=%d, want 0/0", page.Total, len(page.Items))
		}
		if page.HasNext() {
			t.Fatal("无结果 has_next 应为 false")
		}
	})

	t.Run("非法搜索词返回 ErrInvalidInput", func(t *testing.T) {
		_, err := svc.List(ctx, strings.Repeat("中", 201), pagination.Normalize(1, 10))
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("err = %v, want ErrInvalidInput", err)
		}
	})
}
