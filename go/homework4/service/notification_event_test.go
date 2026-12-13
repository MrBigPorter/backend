package service

// 本文件验收 tasks 3.1–3.5：四类业务事件都在 service 层登记投递，
// 响应契约不变，失败或未命中的分支不产生投递。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"blog/models"

	"gorm.io/gorm"
)

const testMailTopic = "notification.email"

func findDeliveryByEventID(t *testing.T, conn *gorm.DB, eventID string) models.NotificationDelivery {
	t.Helper()

	var row models.NotificationDelivery
	if err := conn.Where("event_id = ?", eventID).First(&row).Error; err != nil {
		t.Fatalf("按 event_id=%q 查询投递失败: %v", eventID, err)
	}
	return row
}

// assertOneMailOutbox 断言该投递恰好对应一条 outbox，payload 只有 delivery_id。
func assertOneMailOutbox(t *testing.T, conn *gorm.DB, deliveryID uint) {
	t.Helper()

	var rows []models.Outbox
	if err := conn.Where("topic = ? AND payload->>'delivery_id' = ?",
		testMailTopic, strconv.FormatUint(uint64(deliveryID), 10)).
		Find(&rows).Error; err != nil {
		t.Fatalf("查询 outbox 失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("outbox 行数 = %d，期望 1", len(rows))
	}

	var payload map[string]any
	if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
		t.Fatalf("解析 payload 失败: %v", err)
	}
	if len(payload) != 1 {
		t.Fatalf("payload 字段 = %v，期望只有 delivery_id", payload)
	}
}

func countDeliveriesForUser(t *testing.T, conn *gorm.DB, userID uint) int64 {
	t.Helper()

	var n int64
	if err := conn.Model(&models.NotificationDelivery{}).
		Where("user_id = ?", userID).Count(&n).Error; err != nil {
		t.Fatalf("统计投递失败: %v", err)
	}
	return n
}

// 迭代 4.5b 起注册登记的是验证信，不再是欢迎信。
// 事件里不带 token：token 由 mail-worker 发送时现签。
func TestRegisterRegistersVerifyDelivery(t *testing.T) {
	env := newTestAuthService(t)

	user, err := env.Register(context.Background(), "alice", "alice@example.com", "123456")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	delivery := findDeliveryByEventID(t, env.db, fmt.Sprintf("register_verify:%d", user.ID))
	if delivery.EventType != models.NotificationEventRegisterVerify {
		t.Fatalf("event_type = %q", delivery.EventType)
	}
	if delivery.UserID != user.ID || delivery.RecipientEmail != user.Email {
		t.Fatalf("投递归属不对: user_id=%d email=%q", delivery.UserID, delivery.RecipientEmail)
	}
	if delivery.Status != models.NotificationStatusPending {
		t.Fatalf("status = %q，期望 pending", delivery.Status)
	}
	var data map[string]any
	if err := json.Unmarshal(delivery.TemplateData, &data); err != nil {
		t.Fatalf("解析 template_data 失败: %v", err)
	}
	if len(data) != 0 {
		t.Fatalf("template_data 应为空（token 发送时才生成），实际: %+v", data)
	}
	assertOneMailOutbox(t, env.db, delivery.ID)
}

func TestLoginRegistersAlertDelivery(t *testing.T) {
	env := newTestAuthService(t)
	ctx := context.Background()

	user, err := env.Register(ctx, "alice", "alice@example.com", "123456")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	// 未验证账号会被登录门禁拦下，先模拟完成验证。
	markEmailVerified(t, env, user.ID)

	loginAndFindLatest := func() models.NotificationDelivery {
		t.Helper()
		if _, err := env.Login(ctx, user.Username, "123456"); err != nil {
			t.Fatalf("登录失败: %v", err)
		}
		var rows []models.NotificationDelivery
		if err := env.db.Where("user_id = ? AND event_type = ?", user.ID, models.NotificationEventLoginAlert).
			Order("id").Find(&rows).Error; err != nil {
			t.Fatalf("查询登录提醒失败: %v", err)
		}
		return rows[len(rows)-1]
	}

	first := loginAndFindLatest()
	wantPrefix := fmt.Sprintf("login_alert:%d:", user.ID)
	if !strings.HasPrefix(first.EventID, wantPrefix) {
		t.Fatalf("event_id = %q，期望前缀 %q", first.EventID, wantPrefix)
	}
	if first.RecipientEmail != user.Email {
		t.Fatalf("recipient_email = %q，期望 %q", first.RecipientEmail, user.Email)
	}
	assertOneMailOutbox(t, env.db, first.ID)

	// 每次登录都是独立事件：第 2 次登录必须生成不同的 event_id。
	second := loginAndFindLatest()
	if second.EventID == first.EventID {
		t.Fatalf("两次登录 event_id 相同: %q", first.EventID)
	}
	if n := countDeliveriesForUser(t, env.db, user.ID); n != 3 {
		// 欢迎信 + 两条登录提醒
		t.Fatalf("投递总数 = %d，期望 3", n)
	}
}

func TestChangePasswordRegistersDelivery(t *testing.T) {
	env := newTestAuthService(t)
	ctx := context.Background()

	user, err := env.Register(ctx, "alice", "alice@example.com", "123456")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	if err := env.ChangePassword(ctx, user.ID, "123456", "654321"); err != nil {
		t.Fatalf("改密失败: %v", err)
	}

	// token_version 从 0 增到 1，event_id 带上新版本号。
	delivery := findDeliveryByEventID(t, env.db, fmt.Sprintf("password_changed:%d:1", user.ID))
	if delivery.EventType != models.NotificationEventPasswordChanged {
		t.Fatalf("event_type = %q", delivery.EventType)
	}
	if delivery.RecipientEmail != user.Email {
		t.Fatalf("recipient_email = %q，期望 %q", delivery.RecipientEmail, user.Email)
	}
	assertOneMailOutbox(t, env.db, delivery.ID)
}

func TestReviewCommentRegistersModerationDelivery(t *testing.T) {
	env := newTestCommentService(t)
	ctx := context.Background()

	author := mustCreateCommentUser(t, env.db, "alice")
	post := mustCreateCommentPost(t, env.db, author.ID, "文章")
	comment := mustCreateComment(t, env, author.ID, post.ID, "待审核内容")

	// 反例：非法目标状态在进 repository 前就被拦下，不产生投递。
	if _, err := env.ReviewComment(ctx, comment.ID, models.CommentStatusPending); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v，期望 ErrInvalidInput", err)
	}
	if n := countDeliveriesForUser(t, env.db, author.ID); n != 0 {
		t.Fatalf("非法审核后投递数 = %d，期望 0", n)
	}

	if _, err := env.ReviewComment(ctx, comment.ID, models.CommentStatusApproved); err != nil {
		t.Fatalf("审核失败: %v", err)
	}

	delivery := findDeliveryByEventID(t, env.db, fmt.Sprintf("comment_moderation:%d:approved", comment.ID))
	if delivery.EventType != models.NotificationEventCommentModeration {
		t.Fatalf("event_type = %q", delivery.EventType)
	}
	if delivery.UserID != author.ID || delivery.RecipientEmail != author.Email {
		t.Fatalf("投递归属不对: user_id=%d email=%q", delivery.UserID, delivery.RecipientEmail)
	}
	if !strings.Contains(string(delivery.TemplateData), strconv.FormatUint(uint64(post.ID), 10)) {
		t.Fatalf("template_data 缺少 post_id: %s", delivery.TemplateData)
	}
	var data map[string]any
	if err := json.Unmarshal(delivery.TemplateData, &data); err != nil {
		t.Fatalf("解析 template_data 失败: %v", err)
	}
	if len(data) != 2 {
		t.Fatalf("template_data = %v，期望只有 post_id 与 status", data)
	}
	if got, _ := data["post_id"].(float64); uint(got) != post.ID {
		t.Fatalf("template_data.post_id = %v，期望 %d", data["post_id"], post.ID)
	}
	if data["status"] != models.CommentStatusApproved {
		t.Fatalf("template_data.status = %v，期望 approved", data["status"])
	}
	// 审核邮件不能带评论正文。
	if strings.Contains(string(delivery.TemplateData), "待审核内容") {
		t.Fatalf("template_data 泄露评论正文: %s", delivery.TemplateData)
	}
	assertOneMailOutbox(t, env.db, delivery.ID)
}

func TestReviewCommentConcurrentRegistersOnce(t *testing.T) {
	env := newTestCommentService(t)
	ctx := context.Background()

	author := mustCreateCommentUser(t, env.db, "alice")
	post := mustCreateCommentPost(t, env.db, author.ID, "文章")
	comment := mustCreateComment(t, env, author.ID, post.ID, "并发审核")

	const workers = 8
	var wg sync.WaitGroup
	var succeeded int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := env.ReviewComment(ctx, comment.ID, models.CommentStatusApproved); err == nil {
				atomic.AddInt32(&succeeded, 1)
			}
		}()
	}
	wg.Wait()

	if succeeded != 1 {
		t.Fatalf("审核成功次数 = %d，期望 1", succeeded)
	}
	if n := countDeliveriesForUser(t, env.db, author.ID); n != 1 {
		t.Fatalf("投递数 = %d，期望 1", n)
	}
}
