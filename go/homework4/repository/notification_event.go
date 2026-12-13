package repository

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"blog/models"

	"gorm.io/gorm"
)

// notificationMailTopic 是通知邮件主 topic。任务组 7 接配置前先用固定值，
// 与 relay/worker 的默认 topic 保持一致。
const notificationMailTopic = "notification.email"

// NotificationEvent 是「业务成功后要发一封邮件」的领域事件。
//
// 它不直接发信，也不自带数据库连接：由业务 repository 在同一个事务里
// 交给 createDeliveryWithOutbox 落成 notification_deliveries 一行 + outbox 一行。
// 真正的发送发生在 mail-worker 里。
//
// EventID 是幂等键：同一业务结果重复构造时，靠它让 ON CONFLICT DO NOTHING
// 去重，避免同一次注册/审核发出两封邮件。
type NotificationEvent struct {
	EventID        string
	EventType      string
	UserID         uint
	RecipientEmail string
	TemplateData   map[string]any
}

// NewRegisterWelcomeEvent 构造注册欢迎信。
// 每个用户只会注册成功一次，所以 event_id 只需 user_id：
// 重试或重复提交时永远落在同一个 event_id 上。
func NewRegisterWelcomeEvent(userID uint, email, nickname string) NotificationEvent {
	return NotificationEvent{
		EventID:        fmt.Sprintf("register_welcome:%d", userID),
		EventType:      models.NotificationEventRegisterWelcome,
		UserID:         userID,
		RecipientEmail: email,
		TemplateData:   map[string]any{"nickname": nickname},
	}
}

// NewRegisterVerifyEvent 构造注册验证信。
// 验证 token 不在事件里：由 mail-worker 每次发送（含重试）时现签，
// 库里只存哈希，事件只负责告诉 worker「给这个用户发一封验证信」。
// 每个用户只会注册一次，event_id 用 user_id 即可去重。
func NewRegisterVerifyEvent(userID uint, email string) NotificationEvent {
	return NotificationEvent{
		EventID:        fmt.Sprintf("register_verify:%d", userID),
		EventType:      models.NotificationEventRegisterVerify,
		UserID:         userID,
		RecipientEmail: email,
		TemplateData:   map[string]any{},
	}
}

// NewRegisterVerifyResendEvent 构造重发的验证信。
// 每次重发都是一封新信，event_id 必须带随机 UUID：用 user_id 会被
// ON CONFLICT 当成重复事件吞掉，用户永远收不到第二封。
func NewRegisterVerifyResendEvent(userID uint, email string) NotificationEvent {
	return NotificationEvent{
		EventID:        fmt.Sprintf("register_verify:%d:%s", userID, newEventUUID()),
		EventType:      models.NotificationEventRegisterVerify,
		UserID:         userID,
		RecipientEmail: email,
		TemplateData:   map[string]any{},
	}
}

// NewLoginAlertEvent 构造登录提醒。
// 每次登录都是独立事件，因此 event_id 带一个随机 UUID。
// 模板数据留空：提醒正文只需要「账号刚登录」这一事实，不含 IP 等客户端信息。
func NewLoginAlertEvent(userID uint, email string) NotificationEvent {
	return NotificationEvent{
		EventID:        fmt.Sprintf("login_alert:%d:%s", userID, newEventUUID()),
		EventType:      models.NotificationEventLoginAlert,
		UserID:         userID,
		RecipientEmail: email,
		TemplateData:   map[string]any{},
	}
}

// NewPasswordChangedEvent 构造改密通知。
// 用新的 token_version 做后缀：同一版本号只对应一次改密，
// 重复提交天然去重；版本号本身也不进模板，用户看不到。
func NewPasswordChangedEvent(userID uint, email string, newVersion uint) NotificationEvent {
	return NotificationEvent{
		EventID:        fmt.Sprintf("password_changed:%d:%d", userID, newVersion),
		EventType:      models.NotificationEventPasswordChanged,
		UserID:         userID,
		RecipientEmail: email,
		TemplateData:   map[string]any{},
	}
}

// NewCommentModerationEvent 构造评论审核结果通知。
// 一条评论的每个终态各算一个事件：pending→approved 和 pending→rejected
// 的 event_id 不同；同一条评论重复审核到同一状态则去重。
// 模板只带 post_id 和状态，不带评论正文（正文可能含敏感内容）。
func NewCommentModerationEvent(commentID, userID uint, email string, postID uint, status string) NotificationEvent {
	return NotificationEvent{
		EventID:        fmt.Sprintf("comment_moderation:%d:%s", commentID, status),
		EventType:      models.NotificationEventCommentModeration,
		UserID:         userID,
		RecipientEmail: email,
		TemplateData: map[string]any{
			"post_id": postID,
			"status":  status,
		},
	}
}

// newEventUUID 用标准库生成 RFC 4122 v4 UUID，不新增第三方依赖。
func newEventUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand 失败说明系统熵不可用。构造函数不能返回 error，
		// 这里 panic 好过退化成可预测的 event_id 导致事件被误去重。
		panic(fmt.Sprintf("生成事件 UUID 失败: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// createDeliveryWithOutbox 在调用方的事务里登记一封待发邮件：
// 插投递行（event_id 去重），新插入才写 outbox。
// 重复事件不写 outbox，否则 mail-worker 会把同一封信再发一次。
func createDeliveryWithOutbox(tx *gorm.DB, ev NotificationEvent) error {
	data, err := json.Marshal(ev.TemplateData)
	if err != nil {
		return fmt.Errorf("序列化投递模板数据 %s: %w", ev.EventID, err)
	}
	// RETURNING 只在新插入时返回 id；ON CONFLICT 命中去重时返回 0 行。
	var id uint
	err = tx.Raw(`
		INSERT INTO notification_deliveries
			(event_id, event_type, user_id, recipient_email, template_data,
			 status, attempts, max_attempts, next_run_at)
		VALUES (?, ?, ?, ?, ?, 'pending', 0, 4, now())
		ON CONFLICT (event_id) DO NOTHING
		RETURNING id`,
		ev.EventID, ev.EventType, ev.UserID, ev.RecipientEmail, data,
	).Scan(&id).Error
	if err != nil {
		return fmt.Errorf("登记通知投递 %s: %w", ev.EventID, err)
	}
	if id == 0 {
		return nil // 重复事件：投递已存在，不再写 outbox
	}
	// outbox 只放 delivery_id，邮箱和模板数据都留在投递表里。
	payload, err := marshalDeliveryID(id)
	if err != nil {
		return err
	}
	// partition_key 用 user_id：同一用户的通知落同一分区，保持相对顺序。
	return insertOutboxAt(tx, notificationMailTopic, ev.UserID, payload, time.Now())
}
