package models

import "time"

// Outbox 映射 outbox 表；GORM 默认会找 outboxes，必须显式指定表名。
type Outbox struct {
	ID           uint   `gorm:"primaryKey"`
	Topic        string `gorm:"type:text;not null"`
	PartitionKey string `gorm:"type:text;not null"`
	Payload      []byte `gorm:"type:jsonb;not null"`

	AvailableAt time.Time `gorm:"not null"`
	PublishedAt *time.Time
	Attempts    int     `gorm:"not null;default:0"`
	LastError   *string `gorm:"type:text"`

	CreatedAt time.Time
}

func (Outbox) TableName() string { return "outbox" }
