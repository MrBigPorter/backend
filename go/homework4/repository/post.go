package repository

import (
	"context"
	"errors"
	"strings"

	"blog/models"

	"gorm.io/gorm"
)

// PostRepository 收口 posts 表的读写。
type PostRepository interface {
	// Create 插入文章；成功后 GORM 会把自增 ID 回填到 post.ID。
	Create(ctx context.Context, post *models.Post) error

	// FindByID 查单篇文章并带作者（只含 id、username）。
	// 文章不存在返回 ErrNotFound。
	FindByID(ctx context.Context, id uint) (*models.Post, error)

	// List 返回全部文章，最新在前，带作者（只含 id、username）。
	List(ctx context.Context) ([]models.Post, error)

	// ListPublished 返回全部已发布且未删除的文章，按创建时间倒序。
	ListPublished(ctx context.Context) ([]models.Post, error)

	//只查当前用户，包含 draft 和 published；不含他人文章。
	ListByAuthor(ctx context.Context, userID uint) ([]models.Post, error)

	//按id，user_id条件，草稿和已发布都能查到
	FindByIDForAuthor(ctx context.Context, usrID, postID uint) (*models.Post, error)

	// FindPublishedByID 只查已发布且未删除的文章；草稿/已删/不存在都返回 ErrNotFound。
	FindPublishedByID(ctx context.Context, id uint) (*models.Post, error)

	// FindForAuth 只查 id、user_id，用于 404 和 403 判断。
	// 不加载作者，也不读正文，减少不必要的数据。
	FindForAuth(ctx context.Context, id uint) (*models.Post, error)

	// UpdateFields 只更新 updates 里出现的列，返回影响行数。
	// WHERE 同时带 id 和 user_id，防止预查之后文章易主。
	UpdateFields(ctx context.Context, id, userID uint, updates map[string]any) (int64, error)

	// Delete 删除作者本人的文章，返回影响行数。
	Delete(ctx context.Context, id, userID uint) (int64, error)

	// Publish 发布作者本人的草稿，返回影响行数。
	Publish(ctx context.Context, id, userID uint) (int64, error)

	//浏览量批量落库:批量入库 = 不是每来一次浏览就写一次数据库，而是攒一批，用一条 SQL 一起写进去
	BatchIncrementViewCount(ctx context.Context, deltas map[uint]int64) error
}

type postRepository struct {
	db *gorm.DB
}

func NewPostRepository(db *gorm.DB) PostRepository {
	return &postRepository{db: db}
}

func (r *postRepository) Create(ctx context.Context, post *models.Post) error {
	return r.db.WithContext(ctx).Create(post).Error
}

// FindByID 查文章详情，并 Preload 作者。
// 先给 post.ID 赋值，是为了兼容测试里按 Dest.ID 判断目标的 GORM 回调。
func (r *postRepository) FindByID(ctx context.Context, id uint) (*models.Post, error) {
	post := models.Post{ID: id}

	err := r.db.WithContext(ctx).
		Preload("User", selectUserPublic).
		First(&post, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &post, nil
}

// List 返回全部文章。作者和文章分两条 SQL 查询，迭代 0 不分页。
func (r *postRepository) List(ctx context.Context) ([]models.Post, error) {
	posts := []models.Post{}

	// 初始化为非 nil 空切片，保证无数据时 JSON 是 [] 而不是 null。
	// 排序：创建时间倒序，时间相同再按 ID 倒序。
	err := r.db.WithContext(ctx).
		Select("id", "title", "user_id", "status", "view_count", "created_at", "updated_at").
		Preload("User", selectUserPublic).
		Order("created_at DESC, id DESC").
		Find(&posts).Error
	if err != nil {
		return nil, err
	}
	return posts, nil
}

// ListPublished 返回全部已发布且未删除的文章，按创建时间倒序。
func (r *postRepository) ListPublished(ctx context.Context) ([]models.Post, error) {
	//初始化切片，确保没有数据的时候可以返回[]
	posts := []models.Post{}
	// 查作者(公开信息)以及发布且未删除的文章，按创建时间倒序
	err := r.db.WithContext(ctx).
		Select("id", "title", "user_id", "status", "view_count", "created_at", "updated_at").
		Preload("User", selectUserPublic).Where("status = ?", models.PostStatusPublished).
		Order("created_at DESC, id DESC").Find(&posts).Error
	if err != nil {
		return nil, err
	}
	return posts, nil
}

// FindPublishedByID 只查已发布且未删除的文章；草稿/已删/不存在都返回 ErrNotFound。
func (r *postRepository) FindPublishedByID(ctx context.Context, id uint) (*models.Post, error) {
	post := models.Post{}

	// 查作者，文章
	err := r.db.WithContext(ctx).
		Preload("User", selectUserPublic).
		Where("id = ? AND status = ?", id, models.PostStatusPublished).First(&post).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &post, nil
}

// 只查当前用户，包含 draft 和 published；不含他人文章。
func (r *postRepository) ListByAuthor(ctx context.Context, userID uint) ([]models.Post, error) {
	//初始化空切片
	posts := []models.Post{}
	//查用户的文章，包含draft、published,排序时间，ID
	err := r.db.WithContext(ctx).
		Select("id", "title", "user_id", "status", "view_count", "created_at", "updated_at").
		Preload("User", selectUserPublic).Where("user_id = ?", userID).Order("created_at DESC, id DESC").Find(&posts).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return posts, err

}

// 按id，user_id条件查一条数据，草稿和已发布都能查到
func (r *postRepository) FindByIDForAuthor(ctx context.Context, id, userID uint) (*models.Post, error) {
	//初始化数据
	post := models.Post{}
	//查一条数据，包含作者，文章
	err := r.db.WithContext(ctx).Preload("User", selectUserPublic).Where("id = ? AND user_id = ?", id, userID).First(&post).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &post, nil
}

// FindForAuth 只取权限判断需要的两列。
func (r *postRepository) FindForAuth(ctx context.Context, id uint) (*models.Post, error) {
	post := models.Post{ID: id}

	err := r.db.WithContext(ctx).
		Select("id", "user_id", "status").
		First(&post, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &post, nil
}

// UpdateFields 局部更新。updates 里没有的列不会被写回，
// 避免并发更新不同字段时用旧值覆盖新值。
func (r *postRepository) UpdateFields(ctx context.Context, id, userID uint, updates map[string]any) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.Post{}).
		Where("id = ? AND user_id = ? AND deleted_at IS NULL ", id, userID).
		Updates(updates)
	return res.RowsAffected, res.Error
}

// Delete 删除文章。调用前 service 已经判断过作者，WHERE 再带一次 user_id
// 是为了防止判断之后文章易主。
func (r *postRepository) Delete(ctx context.Context, id, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Where("id = ? AND user_id = ? AND deleted_at IS NULL", id, userID).
		Delete(&models.Post{})
	return res.RowsAffected, res.Error
}

// Publish 发布作者本人的草稿，返回影响行数。
func (r *postRepository) Publish(ctx context.Context, id, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.Post{}).
		Where("id = ? AND user_id = ? AND status = ? AND deleted_at IS NULL", id, userID, models.PostStatusDraft).
		Updates(map[string]any{"status": models.PostStatusPublished})
	return res.RowsAffected, res.Error
}

// BatchIncrementViewCount 把内存里攒的一批浏览量增量，用一条 SQL 写进数据库。
//
// deltas 的 key 是文章 ID，value 是这一批要加的浏览数，例如：
//
//	deltas := map[uint]int64{1: 5, 2: 10}
//
// 生成的 SQL（以两个 ID 为例）：
//
//	UPDATE posts SET view_count = view_count + v.delta
//	FROM (VALUES ($1::bigint, $2::bigint), ($3::bigint, $4::bigint)) AS v(id, delta)
//	WHERE posts.id = v.id AND posts.deleted_at IS NULL
//
// 等价于分别执行：
//
//	UPDATE posts SET view_count = view_count + 5  WHERE id = 1 AND deleted_at IS NULL;
//	UPDATE posts SET view_count = view_count + 10 WHERE id = 2 AND deleted_at IS NULL;
//
// 但只发一条 SQL，减少网络往返和加锁次数。
// 已软删的文章被 WHERE 跳过（增量丢弃、不回加），不存在的 ID 无影响。
// deltas 为空时直接返回，不发 SQL。
func (r *postRepository) BatchIncrementViewCount(ctx context.Context, deltas map[uint]int64) error {
	if len(deltas) == 0 {
		return nil
	}

	//SQL 片段：[]string{"(?, ?)", "(?, ?)", "(?, ?)"}
	values := make([]string, 0, len(deltas))
	//文章 ID：这一批要增加的浏览量，即增量，不是总阅读量
	args := make([]any, 0, len(deltas)*2)
	// (?::bigint, ?::bigint) 里的 ::bigint 是 Postgres 的显式类型转换
	//第一个 ? 是文章 ID（uint 转成 int64），对应 id
	//第二个 ? 是增量 delta，对应 delta
	for id, delta := range deltas {
		values = append(values, "(?::bigint, ?::bigint)")
		args = append(args, int64(id), delta)
	}
	//拼 SQL 并执行
	sql := "UPDATE posts SET view_count = view_count + v.delta " +
		"FROM (VALUES " + strings.Join(values, ", ") + ") AS v(id, delta) " +
		"WHERE posts.id = v.id AND posts.deleted_at IS NULL"
	return r.db.WithContext(ctx).Exec(sql, args...).Error

}
