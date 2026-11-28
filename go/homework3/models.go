package main

import (
	"time"

	"gorm.io/gorm"
)

type User struct {
	ID        uint   `gorm:"primarykey"` //uint 无符号整数，增永远不为负数
	Name      string `gorm:"not null;size:50"`
	Email     string `gorm:"not null;size:255"`
	PostCount int    //加减运算安全，减到负数能看出来
	Posts     []Post
	CreatedAt time.Time //CreatedAt,GORM看到会自动填充时间
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`
}

type Post struct {
	ID            uint   `gorm:"primarykey"` //主键
	Title         string `gorm:"size:200"`   //文本
	Content       string `gorm:"type:text"`
	Comments      []Comment
	CommentCount  int    // 有几条评论
	CommentStatus string //有评论 无评论
	UserID        uint   `gorm:"index"` //外键 指向user.id，索引，查询某人的文章
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     gorm.DeletedAt `gorm:"index"`
}

type Comment struct {
	ID        uint   `gorm:"primarykey"`
	Content   string `gorm:"type:text;not null"`
	PostID    uint   `gorm:"index;not null"` // 外键 指向 posts.id index索引，搜索某个文章的评论
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`
}
