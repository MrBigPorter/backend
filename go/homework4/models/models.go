package models

import (
	"time"

	"gorm.io/gorm"
)

// User表结构体
type User struct {
	ID       uint   `gorm:"primaryKey"`
	Username string `gorm:"size:50;uniqueIndex;not null"`
	// Nickname 必填；注册时默认等于 username。迁移 000007 回填并设为 NOT NULL。
	Nickname string `gorm:"size:50;not null"`
	// AvatarFileID 是内部绑定关系，不对外序列化；nil 表示没有头像。
	AvatarFileID *uint `json:"-"`
	// AvatarURL 是可空列；nil 与空串都表示没有头像。
	AvatarURL *string `gorm:"type:text"`
	// Role 只存数据库，不进 JWT、不对外序列化；每次鉴权从库里读。
	Role              string `gorm:"size:20;not null;default:'user'" json:"-"`
	Email             string `gorm:"size:255;uniqueIndex;not null"`
	Password          string `gorm:"size:60;not null" json:"-"`   //json:"-" 是给 encoding/json 看的：序列化时完全忽略这个字段。
	TokenVersion      uint   `gorm:"not null;default:0" json:"-"` //json:"-" 是给 encoding/json 看的：序列化时完全忽略这个字段。
	CreatedAt         time.Time
	UpdatedAt         time.Time
	PasswordUpdatedAt *time.Time `json:"-"`
	EmailVerifiedAt   *time.Time `json:"-"` // nil = 未验证；登录门禁据此返回 403

}

// UserPublic 是 users 表的公开投影，只用于文章/评论的作者关联。
// 与 User 映射同一张表，但字段集里没有 password、token_version、email。
type UserPublic struct {
	ID        uint   `gorm:"primaryKey" json:"id"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
}

const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

// TableName 让 UserPublic 复用 users 表，而不是 user_publics。
func (UserPublic) TableName() string { return "users" }

const (
	PostStatusDraft     = "draft"
	PostStatusPublished = "published"
)

// Post 表结构体
type Post struct {
	ID        uint           `gorm:"primaryKey"`
	Title     string         `gorm:"size:200;not null"`
	Content   string         `gorm:"type:text;not null"`
	UserID    uint           `gorm:"index;not null"` //外键列，加索引
	User      UserPublic     `gorm:"foreignKey:UserID;references:ID"`
	Status    string         `gorm:"type:text;not null;default:'draft'"` // 零值时由数据库默认成 draft，避免空串撞 CHECK
	ViewCount int64          `gorm:"not null;default:0"`
	LikeCount int64          `gorm:"not null;default:0"`
	Tags      []Tag          `gorm:"many2many:post_tags;"`
	DeletedAt gorm.DeletedAt `gorm:"index"` //GORM 的 Delete 变成 UPDATE deleted_at，查询自动加 deleted_at IS NULL。
	CreatedAt time.Time
	UpdatedAt time.Time
}

const (
	CommentStatusPending  = "pending"
	CommentStatusApproved = "approved"
	CommentStatusRejected = "rejected"
)

type Comment struct {
	ID        uint           `gorm:"primaryKey"`
	Content   string         `gorm:"type:text;not null"`
	PostID    uint           `gorm:"index;not null"`
	UserID    uint           `gorm:"index;not null"`
	User      UserPublic     `gorm:"foreignKey:UserID;references:ID"`
	Status    string         `gorm:"size:20;not null;default:'pending'"` //pending/approved/rejected
	DeletedAt gorm.DeletedAt `gorm:"index"`                              //gorm.DeletedAt 才能让 GORM 查询自动过滤软删除行
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Tag 对应 tags 表；name 唯一，标签按名字复用。
type Tag struct {
	ID   uint   `gorm:"primaryKey"`
	Name string `gorm:"size:30;not null;uniqueIndex"`
}

// PostLike 对应 post_likes 表；主键 (user_id, post_id) 保证同一用户对同一文章只点赞一次。
type PostLike struct {
	UserID    uint `gorm:"primaryKey"`
	PostID    uint `gorm:"primaryKey"`
	CreatedAt time.Time
}

func (PostLike) TableName() string { return "post_likes" }
