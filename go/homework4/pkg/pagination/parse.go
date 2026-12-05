package pagination

import (
	"errors"
	"fmt"
	"strconv"
)

// ErrInvalid 表示分页参数不是合法整数（含 64 位溢出）。
// handler 用它映射 400/40000，不把 strconv 的原始错误暴露给客户端。
var ErrInvalid = errors.New("pagination: invalid parameter")

// Parse 解析 URL 查询参数 page/size，再交给 Normalize 收敛。
// 空字符串表示调用方没传，使用默认值；非整数、小数、超过 int64 均返回 ErrInvalid。
func Parse(pageRaw, sizeRaw string) (Params, error) {
	page, err := parseIntParam("page", pageRaw, DefaultPage)
	if err != nil {
		return Params{}, err
	}
	size, err := parseIntParam("size", sizeRaw, DefaultSize)
	if err != nil {
		return Params{}, err
	}
	return Normalize(page, size), nil
}

func parseIntParam(name, raw string, def int) (int, error) {
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		// Atoi 会拒绝 "abc"、"1.5" 和超出 int 范围的数字。
		return 0, fmt.Errorf("%w: %s=%q", ErrInvalid, name, raw)
	}
	return v, nil
}
