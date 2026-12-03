package service

import (
	"context"
	"errors"

	"blog/models"
	"blog/repository"
)

// PostService 承载文章业务：入参校验、作者判断与数据读写。
// 读写全部通过 PostRepository，service 不再直接持有 *gorm.DB。
type PostService struct {
	posts repository.PostRepository
}

// NewPostService 注入文章 repository。
func NewPostService(posts repository.PostRepository) *PostService {
	return &PostService{posts: posts}
}

// Create 校验并创建文章，返回带作者信息的文章。
func (s *PostService) Create(ctx context.Context, userID uint, title, content string, status *string) (*models.Post, error) {
	// 标题 trim 后按字符计 1–200，校验函数返回 trim 后的值
	newTitle, err := validatePostTitle(title)
	if err != nil {
		return nil, err
	}
	// 内容只检查 trim 后非空，入库保留原文
	if err := validatePostContent(content); err != nil {
		return nil, err
	}

	//校验状态
	postStatus := models.PostStatusDraft
	if status != nil {
		if *status != models.PostStatusDraft && *status != models.PostStatusPublished {
			return nil, ErrInvalidStatus
		}
		postStatus = *status
	}

	// 作者只取自鉴权上下文，不读请求体
	post := models.Post{
		UserID:  userID,
		Title:   newTitle,
		Content: content,
		Status:  postStatus,
	}
	// 写库，GORM 会回填 ID 与创建/更新时间
	if err := s.posts.Create(ctx, &post); err != nil {
		return nil, err
	}
	// 再查一次以加载作者，响应里需要 username
	created, err := s.posts.FindByID(ctx, post.ID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrPostNotFound
		}
		return nil, err
	}
	return created, nil
}

// List 返回全部文章，最新在前；无数据时返回空切片而不是 nil。
func (s *PostService) List(ctx context.Context) ([]models.Post, error) {
	// 排序（created_at DESC, id DESC）与空切片都在 repository 里保证
	return s.posts.ListPublished(ctx)
}

// ListMine 返回当前作者的未删除文章（含草稿）。
func (s *PostService) ListMine(ctx context.Context, userID uint) ([]models.Post, error) {
	// 列表不判断「没查到」：0 行是合法的空集合，repository 返回 [] + nil，
	// 业务上对应 200 + []。只有数据库故障才走 err。
	return s.posts.ListByAuthor(ctx, userID)
}

// GetMine 作者查自己的文章；他人或已删一律 ErrPostNotFound。
func (s *PostService) GetMine(ctx context.Context, userID, postID uint) (*models.Post, error) {
	// 单条必须判断：0 行意味着「这一篇不存在/不属于我/已删除」，
	// repository 已把 gorm.ErrRecordNotFound 转成 ErrNotFound，
	// 这里再转成业务错误，handler 才能映射 404。
	post, err := s.posts.FindByIDForAuthor(ctx, postID, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	return post, err
}

// Get 公开查询单篇文章；文章不存在返回 ErrPostNotFound。
func (s *PostService) Get(ctx context.Context, postID uint) (*models.Post, error) {
	// 带作者一起查；记录不存在映射成业务错误，handler 转 404
	post, err := s.posts.FindPublishedByID(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	return post, nil
}

// Update 局部更新文章；判断顺序固定为 400 → 404 → 403。
func (s *PostService) Update(ctx context.Context, userID, postID uint, title, content *string) (*models.Post, error) {
	// 1. 两个字段都没传视为参数错误；传了的字段必须合法
	// *string 才能区分“没传”（nil）和“传了空串”
	if title == nil && content == nil {
		return nil, ErrInvalidInput
	}

	var newTitle string
	if title != nil {
		t, err := validatePostTitle(*title)
		if err != nil {
			return nil, err
		}
		newTitle = t
	}

	if content != nil {
		if err := validatePostContent(*content); err != nil {
			return nil, err
		}
	}

	// 2. 先查文章：不存在返回 404，优先于作者判断。
	//    FindForAuth 只取 id、user_id、status，权限判断不需要正文和作者详情。
	existing, err := s.posts.FindForAuth(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	// 3. 再判作者：草稿对非作者 404，已发布对非作者 403。
	if err := s.checkAuthor(existing, userID); err != nil {
		return nil, err
	}
	// 4. 只把本次传入的字段放进 map：Updates(map) 生成的 SQL 只包含这些列，
	//    不会像 Save 那样整行写回，避免并发更新不同字段时互相覆盖。
	updates := map[string]any{}
	if title != nil {
		updates["title"] = newTitle
	}
	if content != nil {
		updates["content"] = *content
	}
	// 5. WHERE 里再带一次 user_id，防止预查之后文章易主；
	//    文章若已被并发删除，RowsAffected 为 0，按 404 处理。
	rows, err := s.posts.UpdateFields(ctx, postID, userID, updates)
	if err != nil {
		return nil, err
	}
	if rows == 0 {
		return nil, ErrPostNotFound
	}
	// 6. 重新查询，返回更新后的字段和作者信息
	updated, err := s.posts.FindByID(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// Delete 删除作者本人的文章；文章不存在或已被删除返回 ErrPostNotFound。
func (s *PostService) Delete(ctx context.Context, userID, postID uint) error {
	// 1. 查文章：不存在 404，数据库错误原样返回
	existing, err := s.posts.FindForAuth(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrPostNotFound
	}
	if err != nil {
		return err
	}
	// 2. 非作者：草稿 404，已发布 403。
	if err := s.checkAuthor(existing, userID); err != nil {
		return err
	}
	// 3. 条件删除：WHERE 再带一次 user_id，防止判断之后文章易主；
	//    并发删除导致 RowsAffected 为 0 时按 404 处理。
	rows, err := s.posts.Delete(ctx, postID, userID)
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrPostNotFound
	}
	return nil
}

// 查 → 幂等判断 → 更新 → 0 行重读
func (s *PostService) Publish(ctx context.Context, userID, postID uint) error {
	post, err := s.loadPublishTarget(ctx, postID, userID)
	if err != nil {
		return err
	}
	if post.Status == models.PostStatusPublished {
		return nil // 幂等
	}
	rows, err := s.posts.Publish(ctx, postID, userID)
	if err != nil {
		return err
	}
	//发布成功,不往下走
	if rows == 1 {
		return nil
	}

	//rows == 0 → 没改成，重查后判断是「别人先发布了」还是「文章被删了」
	// 并发下别人先发布或文章被删：重读一次再判断
	post, err = s.loadPublishTarget(ctx, postID, userID)
	if err != nil {
		return err
	}
	if post.Status == models.PostStatusPublished {
		return nil
	}
	return ErrPostNotFound

}

// loadPublishTarget 查文章并校验发布权限。
// 404：不存在/已删除；403：非作者的已发布文章；草稿非作者按 404 处理。
func (s *PostService) loadPublishTarget(ctx context.Context, postID, userID uint) (*models.Post, error) {
	post, err := s.posts.FindForAuth(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.checkAuthor(post, userID); err != nil {
		return nil, err
	}
	return post, nil
}

// checkAuthor 校验请求者是否是文章作者。
// 非作者对草稿返回 404（不泄露文章存在），对已发布返回 403。
func (s *PostService) checkAuthor(post *models.Post, userID uint) error {
	if post.UserID == userID {
		return nil
	}
	if post.Status == models.PostStatusPublished {
		return ErrForbidden
	}
	return ErrPostNotFound
}
