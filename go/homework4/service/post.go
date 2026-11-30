package service

import (
	"blog/models"
	"errors"

	"gorm.io/gorm"
)

// PostService 承载文章业务：入参校验、作者判断与数据库读写。
type PostService struct {
	db *gorm.DB
}

// NewPostService 注入数据库连接。
func NewPostService(db *gorm.DB) *PostService {
	return &PostService{db: db}
}

// Create 校验并创建文章，返回带作者信息的文章。
func (s *PostService) Create(userID uint, title, content string) (*models.Post, error) {
	// 标题 trim 后按字符计 1–200，校验函数返回 trim 后的值
	newTitle, err := validatePostTitle(title)
	if err != nil {
		return nil, err
	}
	// 内容只检查 trim 后非空，入库保留原文
	if err := validatePostContent(content); err != nil {
		return nil, err
	}
	// 作者只取自鉴权上下文，不读请求体
	post := models.Post{
		UserID:  userID,
		Title:   newTitle,
		Content: content,
	}
	// 写库，GORM 会回填 ID 与创建/更新时间
	if err := s.db.Create(&post).Error; err != nil {
		return nil, err
	}
	// 再查一次以加载作者，响应里需要 username
	if err := s.db.Preload("User").First(&post).Error; err != nil {
		return nil, err
	}
	return &post, nil

}

// List 返回全部文章，最新在前；无数据时返回空切片而不是 nil。
func (s *PostService) List() ([]models.Post, error) {
	// 初始化为非 nil 空切片，保证无数据时 JSON 是 []
	posts := []models.Post{}
	// 文章与作者分两条 SQL 查询；迭代 0 不分页
	// 排序：创建时间倒序，时间相同再按 ID 倒序
	err := s.db.Preload("User").Order("created_at DESC, ID DESC").Find(&posts).Error
	// 数据库错误原样上抛
	if err != nil {
		return nil, err
	}
	return posts, nil
}

// Get 公开查询单篇文章；文章不存在返回 ErrPostNotFound。
func (s *PostService) Get(postID uint) (*models.Post, error) {
	post := models.Post{}
	// 带作者一起查；记录不存在映射成业务错误，handler 转 404
	if err := s.db.Preload("User").First(&post, "id = ?", postID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPostNotFound
		}
		return nil, err
	}
	return &post, nil
}

// Update 局部更新文章；判断顺序固定为 400 → 404 → 403。
func (s *PostService) Update(userID, postID uint, title, content *string) (*models.Post, error) {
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

	// 2. 先查文章：不存在返回 404，优先于作者判断
	post := models.Post{}
	err := s.db.Preload("User").First(&post, "id = ?", postID).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrPostNotFound
		}
		return nil, err
	}
	// 3. 再判作者：不是作者返回 403
	if post.UserID != userID {
		return nil, ErrForbidden
	}
	// 4. 只覆盖传入的字段，nil 的保持原值
	if title != nil {
		post.Title = newTitle
	}
	if content != nil {
		post.Content = *content
	}
	// 5. 跳过 User 关联，避免 Save 连带写 users 表
	if err := s.db.Omit("User").Save(&post).Error; err != nil {
		return nil, err
	}
	// 6. 返回已带作者信息的文章
	return &post, nil

}

// Delete 删除作者本人的文章；文章不存在或已被删除返回 ErrPostNotFound。
func (s *PostService) Delete(userID, postID uint) error {
	//1.检查postID -> 不存在 404、数据库错误 返回err
	post := models.Post{}
	//文章不存在
	err := s.db.First(&post, "id = ?", postID).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrPostNotFound
		}
		//数据库报错
		return err
	}
	//3.检查文章作者和编辑者是否相同 -> 不同 无权限
	if post.UserID != userID {
		return ErrForbidden
	}
	//4.文章删除 -> 1.删除失败 返回err，
	res := s.db.Where("id = ? AND user_id = ?", postID, userID).Delete(&post)
	if res.Error != nil {
		return res.Error
	}
	// 2.删除RowsAffected到底有没有,文章是空的
	if res.RowsAffected == 0 {
		return ErrPostNotFound
	}
	// 5.返回nil
	return nil
}
