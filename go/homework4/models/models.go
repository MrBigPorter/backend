package models

import "time"

// User表结构体
type User struct {
	ID           uint   `gorm:"primaryKey"`
	Username     string `gorm:"size:50;uniqueIndex;not null"`
	Email        string `gorm:"size:255;uniqueIndex;not null"`
	Password     string `gorm:"size:60;not null"`
	TokenVersion uint   `gorm:"not null;default:0"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Post 表结构体
type Post struct {
	ID        uint   `gorm:"primaryKey"`
	Title     string `gorm:"size:200;not null"`
	Content   string `gorm:"type:text;not null"`
	UserID    uint   `gorm:"index;not null"` //外键列，加索引
	User      User   //关联字段，可不加 foreignKey，GORM 按约定推断
	CreatedAt time.Time
	UpdatedAt time.Time
}
