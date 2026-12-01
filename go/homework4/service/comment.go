package service

import (
	"blog/models"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// CommentService 提供评论相关的业务逻辑
type CommentService struct {
	db *gorm.DB
}

// NewCommentService 创建一个新的 CommentService 实例
func NewCommentService(db *gorm.DB) *CommentService {
	return &CommentService{db: db}
}

// Create 创建评论
func (s *CommentService) Create(userID uint, postID uint, content string) (*models.Comment, error) {
	// 校验内容合法性
	content = strings.TrimSpace(content)
	//不要用 len，否则中文按字节算会误判
	if n := utf8.RuneCountInString(content); n < 1 || n > 1000 {
		return nil, ErrInvalidInput
	}
	//查文章是否存在
	post := &models.Post{}
	err := s.db.First(&post, "id = ?", postID).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPostNotFound
		}
		return nil, fmt.Errorf("query post: %w", err)
	}
	//创建评论
	comment := &models.Comment{
		Content: content,
		PostID:  postID,
		UserID:  userID,
		Status:  models.CommentStatusApproved, //默认审核通过
	}
	//保存评论
	if err := s.db.Create(comment).Error; err != nil {
		return nil, mapCommentCreateError(err)
	}
	//查找评论和用户信息
	if err := s.db.Preload("User").First(comment, comment.ID).Error; err != nil {
		return nil, fmt.Errorf("load comment: %w", err)
	}

	return comment, nil

}

// mapCommentCreateError 把评论创建的数据库错误翻译成领域错误。
// 只处理文章外键失败：插入前查过文章，但文章可能在两步之间被删除（竞态）。
// 用户外键失败说明 token 对应的用户已不存在，属于服务端异常，不能伪装成 404。
func mapCommentCreateError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		if pgErr.ConstraintName == "comments_post_id_fkey" ||
			strings.Contains(pgErr.ConstraintName, "post_id") {
			return ErrPostNotFound
		}
	}
	return err
}

// 返回文章下已通过的评论
func (s *CommentService) ListByPost(postID uint) ([]models.Comment, error) {
	// 查找文章 -> 不存在 -> 404，内部报错
	post := &models.Post{}
	if err := s.db.First(post, "id = ?", postID).Error; err != nil {
		//文章不存在
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPostNotFound
		}
		return nil, fmt.Errorf("query post: %w", err)
	}
	//初始化评论列表
	comments := []models.Comment{}
	// 查找comment -> 不存在 -> 404，内部报错,排序先发的在前面
	if err := s.db.Preload("User").Where("post_id = ? AND status = ?", postID, models.CommentStatusApproved).Order("created_at ASC, id ASC").Find(&comments).Error; err != nil {
		return nil, fmt.Errorf("query comments: %w", err)
	}
	// 查找评论列表 -> 返回
	return comments, nil
}

// 删除评论
func (s *CommentService) Delete(userID, commentID uint) error {
	// 查找评论 -> 不存在 -> 404，内部报错
	comment := &models.Comment{}
	if err := s.db.First(comment, "id = ?", commentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrCommentNotFound
		}
		return fmt.Errorf("query comment: %w", err)
	}
	// 查找权限 -> 不允许 -> 403，内部报错
	if comment.UserID != userID {
		return ErrForbidden
	}
	// 删除评论 -> 内部报错,影响的行数为0也算成功
	res := s.db.Delete(comment)
	if res.Error != nil {
		return fmt.Errorf("delete comment: %w", res.Error)
	}

	// 如果没有影响的行数，说明评论不存在
	if res.RowsAffected == 0 {
		return ErrCommentNotFound
	}

	// 返回	nil
	return nil
}
