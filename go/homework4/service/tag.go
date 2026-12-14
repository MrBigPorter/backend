package service

import (
	"context"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"blog/repository"
)

const (
	// maxTagCount 一篇文章最多 5 个标签（归一化、去重之后计数）。
	maxTagCount = 5
	// maxTagRunes 单个标签名上限，与 tags.name varchar(30) 对齐。
	maxTagRunes = 30
)

// normalizeTagNames 把请求里的标签名归一化成可入库的规范形式。
// 规则：trim + 连续空白折叠、Unicode 小写、1–30 rune、拒绝控制字符、
// 去重保序；去重后超过 5 个返回 ErrTooManyTags。
func normalizeTagNames(raw []string) ([]string, error) {
	names := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))

	for _, item := range raw {
		// Fields 会在所有 Unicode 空白处切开，Join 再拼回单个空格：
		// "  Go   并发 " → "Go 并发"。NUL、换行等控制字符不会被当空白切掉，
		// 留给下面的 IsControl 拒绝。
		name := strings.ToLower(strings.Join(strings.Fields(item), " "))
		if name == "" {
			return nil, ErrInvalidInput
		}
		if utf8.RuneCountInString(name) > maxTagRunes {
			return nil, ErrInvalidInput
		}
		if strings.ContainsFunc(name, unicode.IsControl) {
			return nil, ErrInvalidInput
		}
		// 去重保序：归一化后相同（如 "Go" 与 "go"）只保留第一次出现。
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}

	if len(names) > maxTagCount {
		return nil, ErrTooManyTags
	}
	return names, nil
}

// normalizeTagFilter 归一化列表筛选参数 ?tag=。
// 空值返回空串（表示不筛选）；非法值返回 ErrInvalidInput，对应 400/40000。
func normalizeTagFilter(raw string) (string, error) {
	tag := strings.ToLower(strings.Join(strings.Fields(raw), " "))
	if tag == "" {
		return "", nil
	}
	if utf8.RuneCountInString(tag) > maxTagRunes || strings.ContainsFunc(tag, unicode.IsControl) {
		return "", ErrInvalidInput
	}
	return tag, nil
}

// TagSummary 是 GET /tags 的一项：标签名 + 已发布文章数。
type TagSummary struct {
	Name      string `json:"name" example:"go"`      // 标签名
	PostCount int64  `json:"post_count" example:"3"` // 已发布文章数
}

// TagService 承载标签的只读业务：列表统计。
type TagService struct {
	tags repository.TagRepository
}

func NewTagService(tags repository.TagRepository) *TagService {
	return &TagService{tags: tags}
}

// List 返回全部标签及已发布文章数；无标签时返回空切片而不是 nil。
// repository 已按 post_count DESC, name ASC 排序，这里再排一次，
// 让服务层不依赖 SQL 的隐式顺序（换存储或改 SQL 时输出仍稳定）。
func (s *TagService) List(ctx context.Context) ([]TagSummary, error) {
	counts, err := s.tags.ListWithPublishedCount(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]TagSummary, len(counts))
	for i, c := range counts {
		out[i] = TagSummary{Name: c.Name, PostCount: c.PostCount}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].PostCount != out[j].PostCount {
			return out[i].PostCount > out[j].PostCount
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
