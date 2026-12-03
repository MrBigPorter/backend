package main

import (
	"fmt"

	"gorm.io/gorm"
)

// 1. 定义结构体
type CommentStat struct {
	PostID uint
	Total  int64
}

func main() {
	db := InitDB()
	_ = db

	//某个用户发布的文章，对应的评论
	user := User{
		Name:  "porter",
		Email: "mrporter@gmail.com",
		Posts: []Post{
			{
				Title:   "GO 入门",
				Content: "指针很难",
				Comments: []Comment{
					{
						Content: "今天学，明天忘记",
					},
					{
						Content: "学完了怀疑自己",
					},
				},
			},
			{
				Title:   "GORM 入门",
				Content: "Preload 是啥",
			},
		},
	}

	db.Create(&user)
	var u User

	//使用Gorm查询某个用户发布的所有文章及其对应的评论信息
	if err := db.Preload("Posts").Preload("Posts.Comments").First(&u, 1).Error; err != nil {
		fmt.Println("失败", err)
		return
	}

	for _, p := range u.Posts {
		fmt.Printf("文章：%s\n", p.Title)
		if len(p.Comments) == 0 {
			fmt.Println("暂无评论")
		}

		for _, c := range p.Comments {
			fmt.Printf("评论: %s\n", c.Content)
		}
	}

	var stat CommentStat
	//使用Gorm查询评论数量最多的文章信息。
	db.Model(&Comment{}).
		Select("post_id,COUNT(*) AS total").
		Group("post_id").
		Order("total DESC").
		Limit(1).
		Scan(&stat)

	//把文章查出来
	var post Post
	if err := db.First(&post, stat.PostID).Error; err != nil {
		fmt.Println("查询文章失败", err)
		return
	}
	fmt.Println(stat.PostID, stat.Total)
	fmt.Printf("评论最多的文章: %s\n", post.Title)
	fmt.Printf("内容: %s\n", post.Content)
	fmt.Printf("评论数: %d\n", stat.Total)

	//删除评论
	var c1 Comment
	db.First(&c1, "post_id", 1)
	db.Delete(&c1)

	var c2 Comment
	db.First(&c2, "post_id", 1)
	db.Delete(&c2)

}

func (p *Post) AfterCreate(tx *gorm.DB) error {
	return tx.Model(&User{}).
		Where("id = ?", p.UserID).
		UpdateColumn("post_count", gorm.Expr("post_count + 1")).Error
}

// AfterDelete 文章删除（含软删）时，把作者的文章数减一。
func (p *Post) AfterDelete(tx *gorm.DB) error {
	return tx.Model(&User{}).
		Where("id = ?", p.UserID).
		UpdateColumn("post_count", gorm.Expr("post_count - 1")).Error
}

// AfterCreate 评论创建时，把所属文章的评论数加一。
func (c *Comment) AfterCreate(tx *gorm.DB) error {
	return tx.Model(&Post{}).
		Where("id = ?", c.PostID).
		UpdateColumn("comment_count", gorm.Expr("comment_count + 1")).Error
}

func (c *Comment) AfterDelete(tx *gorm.DB) error {
	//先查着文章的评论数量
	var count int64
	if err := tx.Model(&Comment{}).Where("post_id = ?", c.PostID).Count(&count).Error; err != nil {
		return err
	}

	// 重算后写回，顺便自愈历史漂移
	if err := tx.Model(&Post{}).Where("id = ?", c.PostID).
		UpdateColumn("comment_count", count).Error; err != nil {
		return err
	}

	if count == 0 {
		return tx.Model(&Post{}).Where("id = ?", c.PostID).UpdateColumn("comment_status", "无评论").Error
	}

	return nil
}
