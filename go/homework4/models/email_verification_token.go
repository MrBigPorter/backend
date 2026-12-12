package models

import "time"

// EmailVerificationToken 映射 email_verification_tokens 表。
//
// 表里只保存 token 的 SHA-256 十六进制哈希，明文只出现在邮件链接里；
// used_at 非空表示已被使用或已被新 token 作废。
type EmailVerificationToken struct {
	ID        uint       `gorm:"primaryKey" json:"id"`
	UserID    uint       `gorm:"not null" json:"user_id"`                // 所属用户，随用户删除级联删除
	TokenHash string     `gorm:"type:char(64);not null;unique" json:"-"` // SHA-256 十六进制；明文只进邮件，不入库也不序列化
	ExpiresAt time.Time  `gorm:"not null" json:"expires_at"`             // 过期时间，默认签发后 24h
	UsedAt    *time.Time `json:"used_at"`                                // nil = 未使用；非空 = 已点击或已被新 token 作废
	CreatedAt time.Time  `gorm:"not null" json:"created_at"`             // 签发时间，用于重发 60 秒冷却判断
}

func (EmailVerificationToken) TableName() string { return "email_verification_tokens" }
