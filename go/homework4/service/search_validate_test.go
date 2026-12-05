package service

import (
	"errors"
	"strings"
	"testing"
)

// 3.3：搜索词校验。
// validateSearchQuery 返回 trim 后的搜索词；空串表示「不过滤」。
// 超过 200 个字符（rune）、非法 UTF-8、含 NUL 返回包装了 ErrInvalidInput 的错误。
func TestValidateSearchQuery(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"空串不过滤", "", "", false},
		{"纯空白不过滤", " \t\n ", "", false},
		{"去首尾空白", "  Go 并发  ", "Go 并发", false},
		{"单字符", "a", "a", false},
		{"200 个字符可搜索", strings.Repeat("中", 200), strings.Repeat("中", 200), false},
		{"201 个字符超长", strings.Repeat("中", 201), "", true},
		{"含 NUL", "go\x00", "", true},
		{"非法 UTF-8", string([]byte{0xff, 0xfe}), "", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := validateSearchQuery(c.in)
			if c.wantErr {
				if err == nil {
					t.Fatalf("validateSearchQuery(%q) = %q, want error", c.in, got)
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("err = %v, want ErrInvalidInput", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateSearchQuery(%q) error = %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("validateSearchQuery(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
