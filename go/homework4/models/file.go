package models

import (
	"time"

	"gorm.io/gorm"
)

const (
	FilePurposeAvatar     = "avatar"
	FilePurposeAttachment = "attachment"

	FileStatusPending  = "pending"
	FileStatusReady    = "ready"
	FileStatusRejected = "rejected"
	FileStatusDeleted  = "deleted"
)

// File 映射 files 表；建表由迁移 000006 负责，不使用 AutoMigrate。
type File struct {
	ID      uint   `gorm:"primaryKey"`
	UserID  uint   `gorm:"not null"`
	Purpose string `gorm:"size:20;not null"`
	Status  string `gorm:"size:20;not null;default:'pending'"`

	IncomingKey string `gorm:"type:text;not null"`
	FinalBucket string `gorm:"size:63;not null"`
	FinalKey    string `gorm:"type:text;not null"`

	OriginalName string `gorm:"size:255;not null"`
	ContentType  string `gorm:"size:127;not null"`
	SizeBytes    int64  `gorm:"not null"`
	Width        *int
	Height       *int
	ETag         *string `gorm:"column:etag;type:text"`
	ErrorCode    *string `gorm:"size:40"`

	ExpiresAt   *time.Time
	AttachedAt  *time.Time
	CompletedAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   gorm.DeletedAt `gorm:"index"`
}

func (File) TableName() string { return "files" }
