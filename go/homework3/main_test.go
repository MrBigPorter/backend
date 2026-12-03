package main

import (
	"errors"
	"path/filepath"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// newTestDB 每个测试用独立的临时 sqlite 文件，绝不碰开发用的 blog.db。
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := filepath.Join(t.TempDir(), "test.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&User{}, &Post{}, &Comment{}); err != nil {
		t.Fatalf("迁移测试数据库失败: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("获取底层连接失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	return db
}

func TestInitDB(t *testing.T) {
	// 切到临时目录，避免 InitDB 删掉开发用的 blog.db。
	t.Chdir(t.TempDir())

	db := InitDB()
	for _, table := range []any{&User{}, &Post{}, &Comment{}} {
		if !db.Migrator().HasTable(table) {
			t.Errorf("InitDB 后缺少表 %T", table)
		}
	}
}

func TestCreateUserCascadesPostsAndComments(t *testing.T) {
	db := newTestDB(t)

	user := User{
		Name:  "porter",
		Email: "porter@example.com",
		Posts: []Post{
			{
				Title:   "GO 入门",
				Content: "指针很难",
				Comments: []Comment{
					{Content: "今天学，明天忘"},
					{Content: "学完怀疑自己"},
				},
			},
			{Title: "GORM 入门", Content: "Preload 是啥"},
		},
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}

	var got User
	if err := db.First(&got, user.ID).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if got.PostCount != 2 {
		t.Errorf("PostCount = %d，期望 2（AfterCreate 钩子应把文章数写回）", got.PostCount)
	}

	var postCount, commentCount int64
	db.Model(&Post{}).Where("user_id = ?", user.ID).Count(&postCount)
	db.Model(&Comment{}).Count(&commentCount)
	if postCount != 2 {
		t.Errorf("文章数 = %d，期望 2", postCount)
	}
	if commentCount != 2 {
		t.Errorf("评论数 = %d，期望 2", commentCount)
	}
}

func TestPreloadPostsAndComments(t *testing.T) {
	db := newTestDB(t)

	user := User{
		Name:  "porter",
		Email: "porter@example.com",
		Posts: []Post{
			{
				Title:    "GO 入门",
				Comments: []Comment{{Content: "评论一"}, {Content: "评论二"}},
			},
			{Title: "GORM 入门"},
		},
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建数据失败: %v", err)
	}

	var got User
	if err := db.Preload("Posts").Preload("Posts.Comments").First(&got, user.ID).Error; err != nil {
		t.Fatalf("Preload 查询失败: %v", err)
	}

	if len(got.Posts) != 2 {
		t.Fatalf("文章数 = %d，期望 2", len(got.Posts))
	}
	comments := 0
	for _, p := range got.Posts {
		comments += len(p.Comments)
	}
	if comments != 2 {
		t.Errorf("评论总数 = %d，期望 2", comments)
	}
}

func TestTopCommentedPostQuery(t *testing.T) {
	db := newTestDB(t)

	user := User{
		Name:  "porter",
		Email: "porter@example.com",
		Posts: []Post{
			{
				Title:    "评论最多",
				Comments: []Comment{{Content: "a"}, {Content: "b"}},
			},
			{
				Title:    "评论较少",
				Comments: []Comment{{Content: "c"}},
			},
		},
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建数据失败: %v", err)
	}

	var stat CommentStat
	if err := db.Model(&Comment{}).
		Select("post_id, COUNT(*) AS total").
		Group("post_id").
		Order("total DESC").
		Limit(1).
		Scan(&stat).Error; err != nil {
		t.Fatalf("统计查询失败: %v", err)
	}
	if stat.Total != 2 {
		t.Fatalf("最多评论数 = %d，期望 2", stat.Total)
	}

	var post Post
	if err := db.First(&post, stat.PostID).Error; err != nil {
		t.Fatalf("查询文章失败: %v", err)
	}
	if post.Title != "评论最多" {
		t.Errorf("评论最多的文章 = %q，期望 %q", post.Title, "评论最多")
	}
}

func TestCommentAfterDeleteUpdatesPostStatus(t *testing.T) {
	db := newTestDB(t)

	t.Run("删光评论后标记无评论", func(t *testing.T) {
		post := Post{
			Title:    "只有一条评论",
			Comments: []Comment{{Content: "唯一评论"}},
		}
		if err := db.Create(&post).Error; err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}

		if err := db.Delete(&post.Comments[0]).Error; err != nil {
			t.Fatalf("删除评论失败: %v", err)
		}

		var got Post
		if err := db.First(&got, post.ID).Error; err != nil {
			t.Fatalf("查询文章失败: %v", err)
		}
		if got.CommentStatus != "无评论" {
			t.Errorf("CommentStatus = %q，期望 %q", got.CommentStatus, "无评论")
		}
	})

	t.Run("还有评论时不改状态", func(t *testing.T) {
		post := Post{
			Title:    "有两条评论",
			Comments: []Comment{{Content: "评论一"}, {Content: "评论二"}},
		}
		if err := db.Create(&post).Error; err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}

		if err := db.Delete(&post.Comments[0]).Error; err != nil {
			t.Fatalf("删除评论失败: %v", err)
		}

		var got Post
		if err := db.First(&got, post.ID).Error; err != nil {
			t.Fatalf("查询文章失败: %v", err)
		}
		if got.CommentStatus == "无评论" {
			t.Errorf("还剩一条评论，CommentStatus 不应变成 %q", got.CommentStatus)
		}
	})
}

func TestCommentCountMaintainedOnCreateAndDelete(t *testing.T) {
	db := newTestDB(t)

	post := Post{
		Title:    "计数文章",
		Comments: []Comment{{Content: "评论一"}, {Content: "评论二"}},
	}
	if err := db.Create(&post).Error; err != nil {
		t.Fatalf("创建文章失败: %v", err)
	}

	var got Post
	if err := db.First(&got, post.ID).Error; err != nil {
		t.Fatalf("查询文章失败: %v", err)
	}
	if got.CommentCount != 2 {
		t.Errorf("创建两条评论后 CommentCount = %d，期望 2", got.CommentCount)
	}

	if err := db.Delete(&post.Comments[0]).Error; err != nil {
		t.Fatalf("删除第一条评论失败: %v", err)
	}
	if err := db.First(&got, post.ID).Error; err != nil {
		t.Fatalf("查询文章失败: %v", err)
	}
	if got.CommentCount != 1 {
		t.Errorf("删掉一条评论后 CommentCount = %d，期望 1", got.CommentCount)
	}

	if err := db.Delete(&post.Comments[1]).Error; err != nil {
		t.Fatalf("删除第二条评论失败: %v", err)
	}
	if err := db.First(&got, post.ID).Error; err != nil {
		t.Fatalf("查询文章失败: %v", err)
	}
	if got.CommentCount != 0 {
		t.Errorf("删光评论后 CommentCount = %d，期望 0", got.CommentCount)
	}
	if got.CommentStatus != "无评论" {
		t.Errorf("删光评论后 CommentStatus = %q，期望 %q", got.CommentStatus, "无评论")
	}
}

func TestPostCountDecrementsOnPostDelete(t *testing.T) {
	db := newTestDB(t)

	user := User{
		Name:  "porter",
		Email: "porter@example.com",
		Posts: []Post{{Title: "文章一"}, {Title: "文章二"}},
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}

	var got User
	if err := db.First(&got, user.ID).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if got.PostCount != 2 {
		t.Fatalf("创建后 PostCount = %d，期望 2", got.PostCount)
	}

	if err := db.Delete(&user.Posts[0]).Error; err != nil {
		t.Fatalf("删除文章失败: %v", err)
	}
	if err := db.First(&got, user.ID).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if got.PostCount != 1 {
		t.Errorf("删掉一篇文章后 PostCount = %d，期望 1", got.PostCount)
	}
}

func TestSoftDeletePostHiddenByDefault(t *testing.T) {
	db := newTestDB(t)

	post := Post{Title: "要删除的文章"}
	if err := db.Create(&post).Error; err != nil {
		t.Fatalf("创建文章失败: %v", err)
	}

	if err := db.Delete(&post).Error; err != nil {
		t.Fatalf("删除文章失败: %v", err)
	}

	var got Post
	err := db.First(&got, post.ID).Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("软删后 First 返回 %v，期望 ErrRecordNotFound", err)
	}

	// 行其实还在，只是 deleted_at 不为空。
	var count int64
	db.Unscoped().Model(&Post{}).Where("id = ?", post.ID).Count(&count)
	if count != 1 {
		t.Errorf("Unscoped 查询行数 = %d，期望 1（软删不删行）", count)
	}
}
