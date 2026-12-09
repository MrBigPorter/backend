package repository

import (
	"context"
	"errors"

	"blog/models"

	"gorm.io/gorm"
)

// CommentRepository 收口 comments 表的读写。
type CommentRepository interface {
	// Create 插入评论；成功后 GORM 会把自增 ID 回填到 comment.ID。
	Create(ctx context.Context, comment *models.Comment) error

	// FindByID 查单条评论并带作者（只含 id、username）。
	// 评论不存在或已软删除返回 ErrNotFound。
	FindByID(ctx context.Context, id uint) (*models.Comment, error)

	// FindForAuth 只查 id、user_id，用于删除前的 404 和 403 判断。
	FindForAuth(ctx context.Context, id uint) (*models.Comment, error)

	// ListApprovedByPost 返回文章下已通过的评论（分页），先发的在前。
	// 第一个返回值是当前页，第二个是与过滤条件一致的评论总数。
	ListApprovedByPost(ctx context.Context, postID uint, limit, offset int) ([]models.Comment, int64, error)

	// Delete 软删除作者本人的评论，返回影响行数。
	Delete(ctx context.Context, id, userID uint) (int64, error)

	// ListByStatus 是审核队列：某状态下的评论，按提交时间升序分页，带作者。
	// 已软删除的评论、以及所属文章已软删除的评论都不出现。
	// 第一个返回值是当前页，第二个是与过滤条件一致的总数。
	ListByStatus(ctx context.Context, status string, limit, offset int) ([]models.Comment, int64, error)

	// Review 条件流转评论状态：只有当前状态仍是 from 且评论未删、文章未删时才改成 to。
	// 返回 0 行表示已被别人审过（或已删除），service 据此返回 ErrCommentAlreadyReviewed。
	Review(ctx context.Context, id uint, from, to string) (int64, error)
}

type commentRepository struct {
	db *gorm.DB
}

func NewCommentRepository(db *gorm.DB) CommentRepository {
	return &commentRepository{db: db}
}

func (r *commentRepository) Create(ctx context.Context, comment *models.Comment) error {
	return r.db.WithContext(ctx).Create(comment).Error
}

// FindByID 查评论详情，并 Preload 作者。
// 先给 comment.ID 赋值，是为了兼容测试里按 Dest.ID 判断目标的 GORM 回调。
func (r *commentRepository) FindByID(ctx context.Context, id uint) (*models.Comment, error) {
	comment := models.Comment{ID: id}

	err := r.db.WithContext(ctx).
		Preload("User", selectUserPublic).
		First(&comment, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comment, nil
}

// FindForAuth 只取删除权限判断需要的两列。
func (r *commentRepository) FindForAuth(ctx context.Context, id uint) (*models.Comment, error) {
	comment := models.Comment{ID: id}

	err := r.db.WithContext(ctx).
		Select("id", "user_id").
		First(&comment, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comment, nil
}

// ListApprovedByPost 返回文章下已通过的评论（分页）。
// GORM 会自动加 deleted_at IS NULL，软删除的评论不会出现。
func (r *commentRepository) ListApprovedByPost(ctx context.Context, postID uint, limit, offset int) ([]models.Comment, int64, error) {
	// applyFilters 只拼 WHERE，不执行 SQL。Count() 会改写 SELECT 子句，
	// 所以 count 和列表必须各用一条新链，不能复用同一个 *gorm.DB。
	applyFilters := func(db *gorm.DB) *gorm.DB {
		return db.Model(&models.Comment{}).
			Where("post_id = ? AND status = ?", postID, models.CommentStatusApproved)
	}

	// 第一步：总数，条件与下面的列表完全一致。
	var total int64
	if err := applyFilters(r.db.WithContext(ctx)).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// 第二步：当前页。空结果返回 []，不能是 nil。
	comments := []models.Comment{}
	err := applyFilters(r.db.WithContext(ctx)).
		Preload("User", selectUserPublic).
		Order("created_at ASC, id ASC").
		Limit(limit).
		Offset(offset).
		Find(&comments).Error
	if err != nil {
		return nil, 0, err
	}
	return comments, total, nil
}

// Delete 软删除评论。调用前 service 已经判断过作者，
// WHERE 再带一次 user_id，防止判断之后评论易主。
func (r *commentRepository) Delete(ctx context.Context, id, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Where("id = ? AND user_id = ?", id, userID).
		Delete(&models.Comment{})
	return res.RowsAffected, res.Error
}

// ListByStatus 供管理员看某个状态的评论。
// 用 EXISTS 而不是 JOIN：JOIN 会让 Count 在极端情况下因文章表重复行而算错，
// EXISTS 只判断存在性，一条评论始终算一条。
func (r *commentRepository) ListByStatus(ctx context.Context, status string, limit, offset int) ([]models.Comment, int64, error) {
	applyFilters := func(db *gorm.DB) *gorm.DB {
		return db.Model(&models.Comment{}).
			Where("comments.status = ?", status).
			Where("EXISTS (SELECT 1 FROM posts p WHERE p.id = comments.post_id AND p.deleted_at IS NULL)")
	}

	var total int64
	if err := applyFilters(r.db.WithContext(ctx)).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	comments := []models.Comment{}
	err := applyFilters(r.db.WithContext(ctx)).
		Preload("User", selectUserPublic).
		Order("comments.created_at ASC, comments.id ASC").
		Limit(limit).
		Offset(offset).
		Find(&comments).Error
	if err != nil {
		return nil, 0, err
	}
	return comments, total, nil
}

// Review 用一个 UPDATE 完成「检查 + 改状态」，不先查后写：
// WHERE status = from 保证两个管理员同时点通过时只有一个成功。
func (r *commentRepository) Review(ctx context.Context, id uint, from, to string) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.Comment{}).
		Where("id = ? AND status = ?", id, from).
		Where("EXISTS (SELECT 1 FROM posts p WHERE p.id = comments.post_id AND p.deleted_at IS NULL)").
		Update("status", to)
	return res.RowsAffected, res.Error
}
