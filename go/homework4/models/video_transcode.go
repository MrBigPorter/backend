package models

import "time"

const (
	TranscodeStatusQueued     = "queued"
	TranscodeStatusProcessing = "processing"
	TranscodeStatusReady      = "ready"
	TranscodeStatusFailed     = "failed"
)

// VideoTranscode 映射 video_transcodes 表，一个文件最多一行任务。
type VideoTranscode struct {
	ID     uint   `gorm:"primaryKey"`
	FileID uint   `gorm:"not null"`
	Status string `gorm:"size:20;not null;default:'queued'"`

	Attempts    int       `gorm:"not null;default:0"`
	MaxAttempts int       `gorm:"not null;default:3"`
	NextRunAt   time.Time `gorm:"not null"`
	LockedAt    *time.Time
	WorkerID    *string `gorm:"type:text"`

	HLSPrefix   *string `gorm:"type:text"`
	PlaylistKey *string `gorm:"type:text"`
	DurationMS  *int64
	Width       *int
	Height      *int
	OutputBytes *int64
	ErrorCode   *string `gorm:"size:40"`

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (VideoTranscode) TableName() string { return "video_transcodes" }
