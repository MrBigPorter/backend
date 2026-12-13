package models_test

// 本文件是 models.NotificationDelivery 的验收测试（tasks 2.1）：
// 表名、状态/事件常量、JSON 不暴露收件邮箱与模板数据。

import (
	"encoding/json"
	"strings"
	"testing"

	"blog/models"
)

func TestNotificationDeliveryTableName(t *testing.T) {
	if got := (models.NotificationDelivery{}).TableName(); got != "notification_deliveries" {
		t.Fatalf("TableName() = %q, 期望 %q", got, "notification_deliveries")
	}
}

func TestNotificationDeliveryStatusConstants(t *testing.T) {
	want := map[string]string{
		"pending":    models.NotificationStatusPending,
		"processing": models.NotificationStatusProcessing,
		"sent":       models.NotificationStatusSent,
		"failed":     models.NotificationStatusFailed,
	}
	for expected, got := range want {
		if got != expected {
			t.Fatalf("状态常量 = %q，期望 %q", got, expected)
		}
	}
}

func TestNotificationEventTypeConstants(t *testing.T) {
	want := map[string]string{
		"register_welcome":   models.NotificationEventRegisterWelcome,
		"register_verify":    models.NotificationEventRegisterVerify,
		"login_alert":        models.NotificationEventLoginAlert,
		"password_changed":   models.NotificationEventPasswordChanged,
		"comment_moderation": models.NotificationEventCommentModeration,
	}
	for expected, got := range want {
		if got != expected {
			t.Fatalf("事件类型常量 = %q，期望 %q", got, expected)
		}
	}
}

func TestNotificationDeliveryJSONOmitsSensitiveFields(t *testing.T) {
	raw, err := json.Marshal(models.NotificationDelivery{
		ID:             7,
		EventID:        "register_welcome:1",
		EventType:      models.NotificationEventRegisterWelcome,
		UserID:         1,
		RecipientEmail: "alice@example.com",
		TemplateData:   []byte(`{"nickname":"alice"}`),
		Status:         models.NotificationStatusPending,
	})
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}

	out := string(raw)
	for _, forbidden := range []string{
		"recipient_email", "RecipientEmail", "alice@example.com",
		"template_data", "TemplateData", "nickname",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("JSON 不应包含 %q: %s", forbidden, out)
		}
	}
	if !strings.Contains(out, `"event_type":"register_welcome"`) {
		t.Fatalf("JSON 缺少公开字段 event_type: %s", out)
	}
}
