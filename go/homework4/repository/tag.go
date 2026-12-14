package repository

import (
	"context"
	"strings"

	"blog/models"

	"gorm.io/gorm"
)

// TagCount 是标签列表的一项：标签名 + 已发布文章数。
type TagCount struct {
	Name      string
	PostCount int64
}

// TagRepository 收口 tags 表的读写。
// post_tags 不在这里写：它属于文章事务，由 PostRepository 负责。
type TagRepository interface {
	// UpsertByNames 批量建/复用标签，返回的 Tag 带 ID。
	// names 为空时返回 nil, nil。
	UpsertByNames(ctx context.Context, names []string) ([]models.Tag, error)

	// ListWithPublishedCount 返回全部标签及各自的已发布文章数，
	// 按文章数降序、标签名升序；0 篇文章的标签也会出现。
	ListWithPublishedCount(ctx context.Context) ([]TagCount, error)
}

type tagRepository struct {
	db *gorm.DB
}

func NewTagRepository(db *gorm.DB) TagRepository {
	return &tagRepository{db: db}
}

// upsertTags 是包级函数而不是方法：2.2 的文章事务要传 tx 进来，
// 才能和 posts/post_tags 共用同一条连接；写死 r.db 会跑到事务外面。
func upsertTags(db *gorm.DB, names []string) ([]models.Tag, error) {
	// 空输入直接返回：否则拼出 "VALUES ON CONFLICT..."，SQL 语法错误。
	if len(names) == 0 {
		return nil, nil
	}

	// 每个名字一个 (?) 占位符和参数；循环只用来拼 SQL，执行仍是一条语句。
	placeholders := make([]string, len(names))
	args := make([]any, len(names))
	for i, name := range names {
		placeholders[i] = "(?)"
		args[i] = name
	}

	// DO UPDATE SET name = EXCLUDED.name 值不变，只为让冲突行进入 RETURNING：
	// DO NOTHING 只返回真正插入的行，已存在的标签就拿不到 id 了。
	sql := "INSERT INTO tags (name) VALUES " + strings.Join(placeholders, ", ") +
		" ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING id, name"

	tags := []models.Tag{}
	err := db.Raw(sql, args...).Scan(&tags).Error
	return tags, err
}

func (r *tagRepository) UpsertByNames(ctx context.Context, names []string) ([]models.Tag, error) {
	return upsertTags(r.db.WithContext(ctx), names)
}

// ListWithPublishedCount 以 tags 为主表：
// LEFT JOIN 保证 0 篇文章的标签也出现，count(p.id) 而不是 count(*)
// 才不会把 LEFT JOIN 补出来的 NULL 行算成 1；
// published 与未软删条件写在 ON 上，写进 WHERE 会把 NULL 行过滤掉。
func (r *tagRepository) ListWithPublishedCount(ctx context.Context) ([]TagCount, error) {
	counts := []TagCount{}
	err := r.db.WithContext(ctx).
		Table("tags AS t").
		Select("t.name AS name, count(p.id) AS post_count").
		Joins("LEFT JOIN post_tags pt ON pt.tag_id = t.id").
		Joins("LEFT JOIN posts p ON p.id = pt.post_id AND p.status = ? AND p.deleted_at IS NULL",
			models.PostStatusPublished).
		Group("t.id, t.name").
		Order("post_count DESC, t.name ASC").
		Scan(&counts).Error
	return counts, err
}
