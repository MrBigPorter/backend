package repository

import "testing"

// 3.2 第一步：ILIKE 模式转义。
// escapeLikePattern 只替换 LIKE 的特殊字符，不负责包首尾的 %：
//
//	\  → \\   （必须最先替换，否则会把后面新加的 \ 也转义掉）
//	%  → \%
//	_  → \_
//
// 这样查询里的 % 和 _ 都按普通字符匹配。
func TestEscapeLikePattern(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"空串", "", ""},
		{"普通文本", "go 并发", "go 并发"},
		{"百分号", "100%", `100\%`},
		{"下划线", "a_b", `a\_b`},
		{"反斜杠", `a\b`, `a\\b`},
		{"反斜杠在百分号前", `\%`, `\\\%`},
		{"混合", `a\_b%c`, `a\\\_b\%c`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := escapeLikePattern(c.in); got != c.want {
				t.Fatalf("escapeLikePattern(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
