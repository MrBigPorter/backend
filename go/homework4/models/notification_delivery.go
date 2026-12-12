package models

import "time"

// 投递状态机：pending -> processing -> sent / failed。
const (
	NotificationStatusPending    = "pending"
	NotificationStatusProcessing = "processing"
	NotificationStatusSent       = "sent"
	NotificationStatusFailed     = "failed"
)

// 四类业务事件，event_type 落库并决定模板。
const (
	NotificationEventRegisterWelcome   = "register_welcome"
	NotificationEventRegisterVerify    = "register_verify"
	NotificationEventLoginAlert        = "login_alert"
	NotificationEventPasswordChanged   = "password_changed"
	NotificationEventCommentModeration = "comment_moderation"
)

// NotificationDelivery 映射 notification_deliveries；event_id 唯一，用于业务事件去重。
// RecipientEmail 与 TemplateData 只在服务端使用，不参与 JSON 序列化。
type NotificationDelivery struct {
	ID             uint   `gorm:"primaryKey" json:"id"`
	EventID        string `gorm:"type:text;not null" json:"event_id"`
	EventType      string `gorm:"type:varchar(40);not null" json:"event_type"`
	UserID         uint   `gorm:"not null" json:"user_id"`
	RecipientEmail string `gorm:"type:varchar(255);not null" json:"-"`
	TemplateData   []byte `gorm:"type:jsonb;not null" json:"-"`

	Status      string     `gorm:"type:varchar(20);not null;default:pending" json:"status"`
	Attempts    int        `gorm:"not null;default:0" json:"attempts"`
	MaxAttempts int        `gorm:"not null;default:4" json:"max_attempts"`
	NextRunAt   time.Time  `gorm:"not null" json:"next_run_at"`
	LockedAt    *time.Time `json:"locked_at"`
	WorkerID    *string    `gorm:"type:text" json:"worker_id"`
	LastError   *string    `gorm:"type:text" json:"last_error"`
	SentAt      *time.Time `json:"sent_at"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (NotificationDelivery) TableName() string { return "notification_deliveries" }
