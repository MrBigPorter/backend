package service

import (
	"context"
	"errors"

	"blog/pkg/counter"
	"blog/repository"
)

// LikeResult 是点赞接口的返回：liked 恒为 true（只增不减），
// like_count 为数据库已落库值 + 内存尚未落库的增量。
type LikeResult struct {
	Liked     bool
	LikeCount int64
}

// LikeService 承载文章点赞：唯一约束幂等、内存分片计数与批量落库。
type LikeService struct {
	likes  repository.LikeRepository
	counts *counter.Counter
}

// NewLikeService 注入点赞 repository，并创建独立的 16 分片计数器。
func NewLikeService(likes repository.LikeRepository) *LikeService {
	return &LikeService{
		likes:  likes,
		counts: counter.New(),
	}
}

// WithCounter 替换内存计数器，主要用于测试观察 pending 或与外部共享实例。
// 必须在开始处理请求之前调用。
func (s *LikeService) WithCounter(c *counter.Counter) *LikeService {
	if c != nil {
		s.counts = c
	}
	return s
}

// Like 处理一次点赞：校验文章可点赞 → 幂等插入点赞记录 → 首次点赞才累加内存计数。
// 重复点赞返回成功且不重复计数；文章不存在/草稿/已删返回 ErrPostNotFound。
func (s *LikeService) Like(ctx context.Context, userID, postID uint) (*LikeResult, error) {
	if userID == 0 || postID == 0 {
		return nil, ErrInvalidInput
	}

	base, err := s.likes.PublishedLikeCount(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}

	inserted, err := s.likes.Add(ctx, userID, postID)
	if err != nil {
		if repository.IsPostForeignKeyViolation(err) {
			return nil, ErrPostNotFound
		}
		return nil, err
	}
	if inserted {
		s.counts.Inc(postID)
	}

	return &LikeResult{
		Liked:     true,
		LikeCount: base + s.counts.Pending(postID),
	}, nil
}

// FlushLikes 把内存里攒的点赞增量批量写进 posts.like_count：
// TakeBatch 取走并清零 → 一条批量 UPDATE → 失败整批 Add 回内存。
// 成功返回落库的文章数；失败返回 0 和错误，等待下一轮重试。
func (s *LikeService) FlushLikes(ctx context.Context, limit int) (int, error) {
	batch := s.counts.TakeBatch(limit)
	if len(batch) == 0 {
		return 0, nil
	}
	if err := s.likes.BatchIncrementLikeCount(ctx, batch); err != nil {
		for id, delta := range batch {
			s.counts.Add(id, delta)
		}
		return 0, err
	}
	return len(batch), nil
}

// FlushAllLikes 反复调用 FlushLikes 直到取空，用于停机收尾。
// 中途失败返回已成功部分和错误（失败批次已由 FlushLikes 加回内存）。
func (s *LikeService) FlushAllLikes(ctx context.Context, limit int) (int, error) {
	total := 0
	for {
		n, err := s.FlushLikes(ctx, limit)
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, nil
		}
	}
}
