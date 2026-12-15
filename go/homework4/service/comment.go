package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"blog/models"
	"blog/pkg/pagination"
	"blog/repository"

	"github.com/jackc/pgx/v5/pgconn"
)

// CommentService 提供评论相关的业务逻辑。
// 评论读写走 CommentRepository，文章存在性判断走 PostRepository。
type CommentService struct {
	comments repository.CommentRepository
	posts    repository.PostRepository
	events   EventSubmitter
}

// NewCommentService 注入评论与文章 repository。
func NewCommentService(comments repository.CommentRepository, posts repository.PostRepository) *CommentService {
	return &CommentService{comments: comments, posts: posts}
}

// Create 创建评论
func (s *CommentService) Create(ctx context.Context, userID uint, postID uint, content string) (*models.Comment, error) {
	// 校验内容合法性
	content = strings.TrimSpace(content)
	//不要用 len，否则中文按字节算会误判
	if n := utf8.RuneCountInString(content); n < 1 || n > 1000 {
		return nil, ErrInvalidInput
	}
	//查文章是否存在：权限/正文都不需要，只有存在性影响 404
	if _, err := s.posts.FindPublishedByID(ctx, postID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrPostNotFound
		}
		return nil, fmt.Errorf("query post: %w", err)
	}
	//创建评论
	comment := &models.Comment{
		Content: content,
		PostID:  postID,
		UserID:  userID,
		Status:  models.CommentStatusPending, // 迭代 4 起新评论默认待审核
	}
	//保存评论
	if err := s.comments.Create(ctx, comment); err != nil {
		return nil, mapCommentCreateError(err)
	}
	//查找评论和用户信息
	created, err := s.comments.FindByID(ctx, comment.ID)
	if err != nil {
		return nil, fmt.Errorf("load comment: %w", err)
	}
	return created, nil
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

// 返回文章下已通过的评论（分页）
func (s *CommentService) ListByPost(ctx context.Context, postID uint, params pagination.Params) (pagination.Page[models.Comment], error) {
	// 查找文章 -> 不存在/未发布/已删除 -> 404，内部报错
	if _, err := s.posts.FindPublishedByID(ctx, postID); err != nil {
		//文章不存在
		if errors.Is(err, repository.ErrNotFound) {
			return pagination.Page[models.Comment]{}, ErrPostNotFound
		}
		return pagination.Page[models.Comment]{}, fmt.Errorf("query post: %w", err)
	}
	// 查找 comment：过滤 approved、按 created_at 正序、软删除排除都在 repository 里；
	// 无数据时返回非 nil 空切片，JSON 才是 []。
	comments, total, err := s.comments.ListApprovedByPost(ctx, postID, params.Limit, params.Offset)
	if err != nil {
		return pagination.Page[models.Comment]{}, fmt.Errorf("query comments: %w", err)
	}
	return pagination.Page[models.Comment]{
		Items: comments,
		Total: total,
		Page:  params.Page,
		Size:  params.Size,
	}, nil
}

// 删除评论
func (s *CommentService) Delete(ctx context.Context, userID, commentID uint) error {
	// 查找评论 -> 不存在 -> 404，内部报错
	existing, err := s.comments.FindForAuth(ctx, commentID)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrCommentNotFound
	}
	if err != nil {
		return fmt.Errorf("query comment: %w", err)
	}
	// 查找权限 -> 不允许 -> 403，内部报错
	if existing.UserID != userID {
		return ErrForbidden
	}
	// 软删除；WHERE 再带一次 user_id，防止判断之后评论易主。
	// 并发删除导致 RowsAffected 为 0 时按“评论不存在”处理。
	rows, err := s.comments.Delete(ctx, commentID, userID)
	if err != nil {
		return fmt.Errorf("delete comment: %w", err)
	}
	if rows == 0 {
		return ErrCommentNotFound
	}
	return nil
}

// ListPending 返回待审核评论队列（管理端）。
// 过滤与排序都由 repository 完成：只含 pending、评论未软删、文章未软删，
// 按 created_at ASC, id ASC，早提交的排在前面。
func (s *CommentService) ListPending(ctx context.Context, params pagination.Params) (pagination.Page[models.Comment], error) {
	comments, total, err := s.comments.ListByStatus(ctx, models.CommentStatusPending, params.Limit, params.Offset)
	if err != nil {
		return pagination.Page[models.Comment]{}, fmt.Errorf("query pending comments: %w", err)
	}
	return pagination.Page[models.Comment]{
		Items: comments,
		Total: total,
		Page:  params.Page,
		Size:  params.Size,
	}, nil
}

// ReviewComment 把一条待审核评论改成 approved 或 rejected。
// 状态流转用条件 UPDATE 完成，两个管理员同时审核时只有一个能成功；
// 失败后再查一次，区分「404 不存在/已删」与「409 已被审过」。
func (s *CommentService) ReviewComment(ctx context.Context, commentID uint, status string) (*models.Comment, error) {
	// 只允许两个终态；pending 不是审核动作，其他值一律非法。
	if status != models.CommentStatusApproved && status != models.CommentStatusRejected {
		return nil, ErrInvalidInput
	}
	// 条件更新与审核结果通知在同一事务里完成：
	// 命中 1 行才登记投递，未命中（404/409）不产生任何通知。
	rows, err := s.comments.ReviewWithEvent(ctx, commentID, models.CommentStatusPending, status,
		func(comment models.Comment, email string) repository.NotificationEvent {
			return repository.NewCommentModerationEvent(comment.ID, comment.UserID, email, comment.PostID, comment.Status)
		})
	if err != nil {
		return nil, fmt.Errorf("review comment: %w", err)
	}
	if rows == 0 {
		// 条件更新没命中，区分两种情况：
		// 评论或所属文章不存在/已软删 -> 404；评论还在但已是终态 -> 409。
		existing, err := s.comments.FindByID(ctx, commentID)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrCommentNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("query comment: %w", err)
		}
		if _, err := s.posts.FindForAuth(ctx, existing.PostID); errors.Is(err, repository.ErrNotFound) {
			return nil, ErrCommentNotFound
		} else if err != nil {
			return nil, fmt.Errorf("query post: %w", err)
		}
		return nil, ErrCommentAlreadyReviewed
	}
	reviewed, err := s.comments.FindByID(ctx, commentID)
	if errors.Is(err, repository.ErrNotFound) {
		// 更新与重新加载之间被作者软删：对外等价于评论不存在。
		return nil, ErrCommentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load comment: %w", err)
	}
	// 审计事件是非关键异步副作用：仅在审核成功后提交，失败不改变返回结果。
	s.submitModerationAudit(reviewed)
	return reviewed, nil
}
