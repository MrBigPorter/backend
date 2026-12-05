package handlers

import (
	"encoding/json"
	"testing"

	"blog/pkg/pagination"
)

// 2.3：pageResponse 的 JSON 字段集合与派生值。
func TestNewPageResponseJSON(t *testing.T) {
	t.Run("正常结果", func(t *testing.T) {
		resp := newPageResponse(pagination.Page[int]{
			Items: []int{11, 12, 13},
			Total: 25,
			Page:  2,
			Size:  10,
		})
		assertJSON(t, resp, map[string]any{
			"items":       []any{11.0, 12.0, 13.0},
			"page":        2.0,
			"size":        10.0,
			"total":       25.0,
			"total_pages": 3.0,
			"has_next":    true,
		})
	})

	t.Run("空结果 items 是 [] 不是 null", func(t *testing.T) {
		resp := newPageResponse(pagination.Page[int]{
			Items: nil,
			Total: 0,
			Page:  1,
			Size:  10,
		})
		assertJSON(t, resp, map[string]any{
			"items":       []any{},
			"page":        1.0,
			"size":        10.0,
			"total":       0.0,
			"total_pages": 0.0,
			"has_next":    false,
		})
	})
}

// assertJSON 断言字段集合恰好等于 want（不多不少），并逐个比较值。
func assertJSON(t *testing.T, v any, want map[string]any) {
	t.Helper()

	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, raw = %s", err, raw)
	}

	if len(got) != len(want) {
		t.Fatalf("字段数 = %d, want %d, json = %s", len(got), len(want), raw)
	}
	for k, wantV := range want {
		gotV, ok := got[k]
		if !ok {
			t.Fatalf("缺少字段 %q, json = %s", k, raw)
		}
		if !jsonEqual(gotV, wantV) {
			t.Errorf("字段 %q = %#v, want %#v", k, gotV, wantV)
		}
	}
}

func jsonEqual(a, b any) bool {
	ra, _ := json.Marshal(a)
	rb, _ := json.Marshal(b)
	return string(ra) == string(rb)
}
