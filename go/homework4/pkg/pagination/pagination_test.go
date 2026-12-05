package pagination_test

import (
	"errors"
	"testing"

	"blog/pkg/pagination"
)

// 2.2：解析字符串参数，拒绝非整数与溢出。
func TestParse(t *testing.T) {
	cases := []struct {
		name       string
		page, size string
		want       pagination.Params
		wantErr    bool
	}{
		{"空参数走默认", "", "", pagination.Normalize(0, 0), false},
		{"合法值", "2", "20", pagination.Normalize(2, 20), false},
		{"page 非整数", "abc", "10", pagination.Params{}, true},
		{"size 小数", "1", "1.5", pagination.Params{}, true},
		{"size 溢出", "1", "99999999999999999999", pagination.Params{}, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := pagination.Parse(c.page, c.size)
			if c.wantErr {
				if err == nil {
					t.Fatalf("Parse() = %+v, want error", got)
				}
				if !errors.Is(err, pagination.ErrInvalid) {
					t.Fatalf("Parse() error = %v, want ErrInvalid", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if got != c.want {
				t.Errorf("Parse() = %+v, want %+v", got, c.want)
			}
		})
	}
}

// 2.1 第二步：Page[T] 的总页数与“是否还有下一页”。
func TestPageTotals(t *testing.T) {
	cases := []struct {
		name        string
		total       int64
		page, size  int
		wantPages   int
		wantHasNext bool
	}{
		{"空结果", 0, 1, 10, 0, false},
		{"不足一页", 5, 1, 10, 1, false},
		{"刚好一页", 10, 1, 10, 1, false},
		{"多一条", 11, 1, 10, 2, true},
		{"第二页", 11, 2, 10, 2, false},
		{"越界页", 11, 3, 10, 2, false},
		{"整十页", 100, 1, 10, 10, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := pagination.Page[int]{Total: c.total, Page: c.page, Size: c.size}
			if got := p.TotalPages(); got != c.wantPages {
				t.Errorf("TotalPages() = %d, want %d", got, c.wantPages)
			}
			if got := p.HasNext(); got != c.wantHasNext {
				t.Errorf("HasNext() = %v, want %v", got, c.wantHasNext)
			}
		})
	}
}

// 2.1 的最小一步：先把 Normalize 写对，别管其他函数。
func TestNormalize(t *testing.T) {
	cases := []struct {
		name                  string
		page, size            int
		wantPage              int
		wantSize              int
		wantOffset, wantLimit int
	}{
		{"都传 0，走默认", 0, 0, 1, 10, 0, 10},
		{"正常 2/20", 2, 20, 2, 20, 20, 20},
		{"page 为负", -5, 10, 1, 10, 0, 10},
		{"page 超上限", 1000001, 10, 1000000, 10, 9999990, 10},
		{"size 为 0", 1, 0, 1, 10, 0, 10},
		{"size 超上限", 1, 101, 1, 100, 0, 100},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := pagination.Normalize(c.page, c.size)
			if got.Page != c.wantPage {
				t.Errorf("Page = %d, want %d", got.Page, c.wantPage)
			}
			if got.Size != c.wantSize {
				t.Errorf("Size = %d, want %d", got.Size, c.wantSize)
			}
			if got.Offset != c.wantOffset {
				t.Errorf("Offset = %d, want %d", got.Offset, c.wantOffset)
			}
			if got.Limit != c.wantLimit {
				t.Errorf("Limit = %d, want %d", got.Limit, c.wantLimit)
			}
		})
	}
}
