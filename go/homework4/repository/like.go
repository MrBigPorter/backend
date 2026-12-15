package repository

import (
	"context"
	"errors"
	"strings"

	"blog/models"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// LikeRepository 收口文章点赞记录与已落库点赞数的读写。
type LikeRepository interface {
	// Add 幂等插入一条点赞记录；返回 true 表示本次是首次点赞。
	Add(ctx context.Context, userID, postID uint) (bool, error)

	// PublishedLikeCount 返回已发布且未软删文章的已落库点赞数；
	// 文章不可公开（草稿/已删/不存在）返回 ErrNotFound。
	PublishedLikeCount(ctx context.Context, postID uint) (int64, error)

	// BatchIncrementLikeCount 把内存攒的一批点赞增量一条 SQL 写进 posts.like_count。
	BatchIncrementLikeCount(ctx context.Context, deltas map[uint]int64) error
}

type likeRepository struct {
	db *gorm.DB
}

func NewLikeRepository(db *gorm.DB) LikeRepository {
	return &likeRepository{db: db}
}

// Add 用唯一约束兜底幂等：同一用户重复点赞时 ON CONFLICT DO NOTHING，
// RowsAffected=0 表示已经点过，不报错也不重复插入。
func (r *likeRepository) Add(ctx context.Context, userID, postID uint) (bool, error) {
	res := r.db.WithContext(ctx).Exec(
		"INSERT INTO post_likes (user_id, post_id) VALUES (?, ?) ON CONFLICT (user_id, post_id) DO NOTHING",
		userID, postID,
	)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// IsPostForeignKeyViolation 判断错误是否为 post_likes.post_id 外键失败，
// 用于点赞时文章被并发物理删除的竞态映射成 404。
func IsPostForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "23503" && pgErr.ConstraintName == "post_likes_post_id_fkey"
}

func (r *likeRepository) PublishedLikeCount(ctx context.Context, postID uint) (int64, error) {
	var row struct {
		LikeCount int64 `gorm:"column:like_count"`
	}
	err := r.db.WithContext(ctx).
		Table("posts").
		Select("like_count").
		Where("id = ? AND status = ? AND deleted_at IS NULL", postID, models.PostStatusPublished).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return row.LikeCount, nil
}

// BatchIncrementLikeCount 与 BatchIncrementViewCount 同构：
// 一条 UPDATE 累加一批文章，已软删文章被 WHERE 跳过（增量丢弃、不回加）。
func (r *likeRepository) BatchIncrementLikeCount(ctx context.Context, deltas map[uint]int64) error {
	if len(deltas) == 0 {
		return nil
	}

	values := make([]string, 0, len(deltas))
	args := make([]any, 0, len(deltas)*2)
	for id, delta := range deltas {
		values = append(values, "(?::bigint, ?::bigint)")
		args = append(args, int64(id), delta)
	}
	sql := "UPDATE posts SET like_count = like_count + v.delta " +
		"FROM (VALUES " + strings.Join(values, ", ") + ") AS v(id, delta) " +
		"WHERE posts.id = v.id AND posts.deleted_at IS NULL"
	return r.db.WithContext(ctx).Exec(sql, args...).Error
}
