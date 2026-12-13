package repository_test

// 本文件是「业务写 + 通知登记同事务」的验收测试（tasks 2.2、2.5、3.1–3.5）。
// 实现需要提供（design.md §4.1）：
//
//	UserRepository.CreateWithEvent(ctx, user *models.User, fn func(userID uint) repository.NotificationEvent) error
//	UserRepository.IncrementTokenVersionWithEvent(ctx, userID uint, fn func(version uint) repository.NotificationEvent) (uint, error)
//	UserRepository.ChangePasswordWithEvent(ctx, userID uint, oldHash, newHash string, fn func(newVersion uint) repository.NotificationEvent) (int64, error)
//	CommentRepository.ReviewWithEvent(ctx, commentID uint, from, to string, fn func(comment models.Comment, email string) repository.NotificationEvent) (int64, error)
//
// 约定：条件更新未命中（RowsAffected=0）时 fn 不执行、不写投递与 outbox。

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

func countOutbox(t *testing.T, conn *gorm.DB, topic string) int {
	t.Helper()
	return len(listOutbox(t, conn, topic))
}

func findDeliveryByEventID(t *testing.T, conn *gorm.DB, eventID string) models.NotificationDelivery {
	t.Helper()

	var row models.NotificationDelivery
	if err := conn.Where("event_id = ?", eventID).First(&row).Error; err != nil {
		t.Fatalf("按 event_id=%q 查询投递失败: %v", eventID, err)
	}
	return row
}

// assertOutboxPayloadOnlyDeliveryID 断言 outbox payload 只有 delivery_id，
// 不含收件邮箱、昵称或模板数据。
func assertOutboxPayloadOnlyDeliveryID(t *testing.T, row models.Outbox, deliveryID uint, forbidden ...string) {
	t.Helper()

	var payload map[string]any
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		t.Fatalf("解析 outbox payload 失败: %v (%s)", err, row.Payload)
	}
	if len(payload) != 1 {
		t.Fatalf("payload 字段 = %v，期望只有 delivery_id", payload)
	}
	got, ok := payload["delivery_id"].(float64)
	if !ok {
		t.Fatalf("payload 缺少 delivery_id: %s", row.Payload)
	}
	if uint(got) != deliveryID {
		t.Fatalf("payload delivery_id = %v，期望 %d", got, deliveryID)
	}
	for _, s := range forbidden {
		if s != "" && strings.Contains(string(row.Payload), s) {
			t.Fatalf("payload 不应包含 %q: %s", s, row.Payload)
		}
	}
	if row.PartitionKey == "" {
		t.Fatal("partition_key 不能为空")
	}
}

func TestUserRepositoryCreateWithEvent(t *testing.T) {
	ctx := context.Background()

	t.Run("用户与欢迎投递同事务写入", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		user := &models.User{
			Username: "alice",
			Nickname: "Alice",
			Email:    "alice@example.com",
			Password: "hash-alice",
		}

		err := repo.CreateWithEvent(ctx, user, func(userID uint) repository.NotificationEvent {
			return repository.NewRegisterWelcomeEvent(userID, user.Email, user.Nickname)
		})
		if err != nil {
			t.Fatalf("CreateWithEvent 失败: %v", err)
		}
		if user.ID == 0 {
			t.Fatal("用户 ID 没有被回填")
		}

		wantEventID := "register_welcome:" + strconv.FormatUint(uint64(user.ID), 10)
		delivery := findDeliveryByEventID(t, conn, wantEventID)
		if delivery.UserID != user.ID {
			t.Fatalf("delivery.user_id = %d，期望 %d", delivery.UserID, user.ID)
		}
		if delivery.RecipientEmail != user.Email {
			t.Fatalf("delivery.recipient_email = %q，期望 %q", delivery.RecipientEmail, user.Email)
		}
		if delivery.Status != models.NotificationStatusPending {
			t.Fatalf("status = %q，期望 pending", delivery.Status)
		}
		if delivery.Attempts != 0 || delivery.MaxAttempts != 4 {
			t.Fatalf("attempts/max = %d/%d，期望 0/4", delivery.Attempts, delivery.MaxAttempts)
		}
		if !strings.Contains(string(delivery.TemplateData), "Alice") {
			t.Fatalf("template_data 缺少昵称: %s", delivery.TemplateData)
		}

		outbox := listOutbox(t, conn, testNotificationMailTopic)
		if len(outbox) != 1 {
			t.Fatalf("mail outbox 行数 = %d，期望 1", len(outbox))
		}
		if want := strconv.FormatUint(uint64(user.ID), 10); outbox[0].PartitionKey != want {
			t.Fatalf("partition_key = %q，期望 %q", outbox[0].PartitionKey, want)
		}
		assertOutboxPayloadOnlyDeliveryID(t, outbox[0], delivery.ID, user.Email, "Alice")
	})

	t.Run("重复 event_id 不重复写投递与 outbox", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		first := &models.User{Username: "alice", Nickname: "alice", Email: "alice@example.com", Password: "hash"}
		if err := repo.CreateWithEvent(ctx, first, func(userID uint) repository.NotificationEvent {
			return repository.NewRegisterWelcomeEvent(userID, first.Email, first.Nickname)
		}); err != nil {
			t.Fatalf("第一次 CreateWithEvent 失败: %v", err)
		}
		dupEventID := "register_welcome:" + strconv.FormatUint(uint64(first.ID), 10)

		second := &models.User{Username: "bob", Nickname: "bob", Email: "bob@example.com", Password: "hash"}
		err := repo.CreateWithEvent(ctx, second, func(uint) repository.NotificationEvent {
			return repository.NotificationEvent{
				EventID:        dupEventID,
				EventType:      models.NotificationEventRegisterWelcome,
				UserID:         first.ID,
				RecipientEmail: first.Email,
				TemplateData:   map[string]any{"nickname": "alice"},
			}
		})
		if err != nil {
			t.Fatalf("第二次 CreateWithEvent 不应失败: %v", err)
		}
		if second.ID == 0 {
			t.Fatal("第二个用户应正常创建")
		}
		if n := countDeliveries(t, conn); n != 1 {
			t.Fatalf("投递行数 = %d，期望 1（去重）", n)
		}
		if n := countOutbox(t, conn, testNotificationMailTopic); n != 1 {
			t.Fatalf("outbox 行数 = %d，期望 1（重复事件不写 outbox）", n)
		}
	})

	t.Run("投递写入失败时用户回滚", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		user := &models.User{Username: "carol", Nickname: "carol", Email: "carol@example.com", Password: "hash"}

		err := repo.CreateWithEvent(ctx, user, func(uint) repository.NotificationEvent {
			// 不存在的 user_id 触发外键失败，投递与用户应一起回滚。
			return repository.NotificationEvent{
				EventID:        "register_welcome:999999",
				EventType:      models.NotificationEventRegisterWelcome,
				UserID:         999999,
				RecipientEmail: "ghost@example.com",
				TemplateData:   map[string]any{},
			}
		})
		if err == nil {
			t.Fatal("外键失败应返回错误")
		}

		var users int64
		if err := conn.Model(&models.User{}).Count(&users).Error; err != nil {
			t.Fatalf("统计用户失败: %v", err)
		}
		if users != 0 {
			t.Fatalf("用户行数 = %d，期望 0（事务回滚）", users)
		}
		if n := countDeliveries(t, conn); n != 0 {
			t.Fatalf("投递行数 = %d，期望 0", n)
		}
		if n := countOutbox(t, conn, testNotificationMailTopic); n != 0 {
			t.Fatalf("outbox 行数 = %d，期望 0", n)
		}
	})
}

func TestUserRepositoryCreateEvent(t *testing.T) {
	ctx := context.Background()

	t.Run("只登记投递与 outbox", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		user := createUser(t, conn, "alice")

		ev := repository.NewRegisterVerifyResendEvent(user.ID, user.Email)
		if err := repo.CreateEvent(ctx, ev); err != nil {
			t.Fatalf("CreateEvent 失败: %v", err)
		}

		delivery := findDeliveryByEventID(t, conn, ev.EventID)
		if delivery.EventType != models.NotificationEventRegisterVerify {
			t.Fatalf("event_type = %q，期望 register_verify", delivery.EventType)
		}
		if delivery.UserID != user.ID || delivery.RecipientEmail != user.Email {
			t.Fatalf("delivery 用户/邮箱不对: %+v", delivery)
		}
		if string(delivery.TemplateData) != "{}" {
			t.Fatalf("template_data = %s，期望空对象", delivery.TemplateData)
		}
		if delivery.Status != models.NotificationStatusPending {
			t.Fatalf("status = %q，期望 pending", delivery.Status)
		}

		outbox := listOutbox(t, conn, testNotificationMailTopic)
		if len(outbox) != 1 {
			t.Fatalf("outbox 行数 = %d，期望 1", len(outbox))
		}
		assertOutboxPayloadOnlyDeliveryID(t, outbox[0], delivery.ID, user.Email)
	})

	t.Run("两次重发生成两封独立投递", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		user := createUser(t, conn, "bob")

		first := repository.NewRegisterVerifyResendEvent(user.ID, user.Email)
		second := repository.NewRegisterVerifyResendEvent(user.ID, user.Email)
		for _, ev := range []repository.NotificationEvent{first, second} {
			if err := repo.CreateEvent(ctx, ev); err != nil {
				t.Fatalf("CreateEvent(%s) 失败: %v", ev.EventID, err)
			}
		}

		if n := countDeliveries(t, conn); n != 2 {
			t.Fatalf("投递行数 = %d，期望 2（两次重发不能去重）", n)
		}
		if n := countOutbox(t, conn, testNotificationMailTopic); n != 2 {
			t.Fatalf("outbox 行数 = %d，期望 2", n)
		}
	})

	t.Run("用户不存在时整体失败", func(t *testing.T) {
		repo, conn := newTestEnv(t)

		// 外键失败：投递与 outbox 都应回滚。
		err := repo.CreateEvent(ctx, repository.NotificationEvent{
			EventID:        "register_verify:999999:ghost",
			EventType:      models.NotificationEventRegisterVerify,
			UserID:         999999,
			RecipientEmail: "ghost@example.com",
			TemplateData:   map[string]any{},
		})
		if err == nil {
			t.Fatal("外键失败应返回错误")
		}
		if n := countDeliveries(t, conn); n != 0 {
			t.Fatalf("投递行数 = %d，期望 0", n)
		}
		if n := countOutbox(t, conn, testNotificationMailTopic); n != 0 {
			t.Fatalf("outbox 行数 = %d，期望 0", n)
		}
	})
}

func TestUserRepositoryIncrementTokenVersionWithEvent(t *testing.T) {
	ctx := context.Background()

	t.Run("版本自增与登录提醒同事务", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		user := createUser(t, conn, "alice")

		version, err := repo.IncrementTokenVersionWithEvent(ctx, user.ID, func(v uint) repository.NotificationEvent {
			if v != 1 {
				t.Fatalf("fn 收到 version=%d，期望 1", v)
			}
			return repository.NewLoginAlertEvent(user.ID, user.Email)
		})
		if err != nil {
			t.Fatalf("IncrementTokenVersionWithEvent 失败: %v", err)
		}
		if version != 1 {
			t.Fatalf("version = %d，期望 1", version)
		}

		var got models.User
		if err := conn.First(&got, user.ID).Error; err != nil {
			t.Fatalf("查询用户失败: %v", err)
		}
		if got.TokenVersion != 1 {
			t.Fatalf("token_version = %d，期望 1", got.TokenVersion)
		}

		var delivery models.NotificationDelivery
		if err := conn.Where("user_id = ? AND event_type = ?", user.ID, models.NotificationEventLoginAlert).
			First(&delivery).Error; err != nil {
			t.Fatalf("查询登录提醒投递失败: %v", err)
		}
		if !strings.HasPrefix(delivery.EventID, "login_alert:"+strconv.FormatUint(uint64(user.ID), 10)+":") {
			t.Fatalf("event_id = %q，前缀不对", delivery.EventID)
		}
		outbox := listOutbox(t, conn, testNotificationMailTopic)
		if len(outbox) != 1 {
			t.Fatalf("outbox 行数 = %d，期望 1", len(outbox))
		}
		assertOutboxPayloadOnlyDeliveryID(t, outbox[0], delivery.ID, user.Email)
	})

	t.Run("用户不存在不登记", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		called := false

		_, err := repo.IncrementTokenVersionWithEvent(ctx, 999999, func(uint) repository.NotificationEvent {
			called = true
			return repository.NotificationEvent{}
		})
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v，期望 ErrNotFound", err)
		}
		if called {
			t.Fatal("用户不存在时 fn 不应执行")
		}
		if n := countDeliveries(t, conn); n != 0 {
			t.Fatalf("投递行数 = %d，期望 0", n)
		}
	})
}

func TestUserRepositoryChangePasswordWithEvent(t *testing.T) {
	ctx := context.Background()

	t.Run("改密与通知同事务", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		user := createUser(t, conn, "alice")

		rows, err := repo.ChangePasswordWithEvent(ctx, user.ID, "hash-alice", "hash-new",
			func(newVersion uint) repository.NotificationEvent {
				if newVersion != 1 {
					t.Fatalf("fn 收到 newVersion=%d，期望 1", newVersion)
				}
				return repository.NewPasswordChangedEvent(user.ID, user.Email, newVersion)
			})
		if err != nil {
			t.Fatalf("ChangePasswordWithEvent 失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("rows = %d，期望 1", rows)
		}

		var got models.User
		if err := conn.First(&got, user.ID).Error; err != nil {
			t.Fatalf("查询用户失败: %v", err)
		}
		if got.Password != "hash-new" || got.TokenVersion != 1 {
			t.Fatalf("password/token_version = %q/%d", got.Password, got.TokenVersion)
		}
		if got.PasswordUpdatedAt == nil {
			t.Fatal("password_updated_at 应被写入")
		}

		wantEventID := "password_changed:" + strconv.FormatUint(uint64(user.ID), 10) + ":1"
		if delivery := findDeliveryByEventID(t, conn, wantEventID); delivery.UserID != user.ID {
			t.Fatalf("delivery.user_id = %d，期望 %d", delivery.UserID, user.ID)
		}
		if n := countOutbox(t, conn, testNotificationMailTopic); n != 1 {
			t.Fatalf("outbox 行数 = %d，期望 1", n)
		}
	})

	t.Run("旧密码不匹配不登记", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		user := createUser(t, conn, "bob")
		called := false

		rows, err := repo.ChangePasswordWithEvent(ctx, user.ID, "wrong-hash", "hash-new",
			func(uint) repository.NotificationEvent {
				called = true
				return repository.NotificationEvent{}
			})
		if err != nil {
			t.Fatalf("未命中不应返回错误: %v", err)
		}
		if rows != 0 {
			t.Fatalf("rows = %d，期望 0", rows)
		}
		if called {
			t.Fatal("未命中时 fn 不应执行")
		}
		if n := countDeliveries(t, conn); n != 0 {
			t.Fatalf("投递行数 = %d，期望 0", n)
		}
		if n := countOutbox(t, conn, testNotificationMailTopic); n != 0 {
			t.Fatalf("outbox 行数 = %d，期望 0", n)
		}
	})

	t.Run("用户不存在不登记", func(t *testing.T) {
		repo, conn := newTestEnv(t)
		called := false

		rows, err := repo.ChangePasswordWithEvent(ctx, 999999, "old", "new",
			func(uint) repository.NotificationEvent {
				called = true
				return repository.NotificationEvent{}
			})
		if err != nil {
			t.Fatalf("未命中不应返回错误: %v", err)
		}
		if rows != 0 {
			t.Fatalf("rows = %d，期望 0", rows)
		}
		if called {
			t.Fatal("用户不存在时 fn 不应执行")
		}
		if n := countDeliveries(t, conn); n != 0 {
			t.Fatalf("投递行数 = %d，期望 0", n)
		}
	})
}

func TestCommentRepositoryReviewWithEvent(t *testing.T) {
	ctx := context.Background()

	t.Run("审核命中与结果通知同事务", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := repository.NewCommentRepository(conn)
		author := createUser(t, conn, "alice")
		post := createPost(t, conn, author.ID, "文章")
		comment := createComment(t, conn, author.ID, post.ID, "待审核内容", models.CommentStatusPending)

		var seen models.Comment
		var seenEmail string
		rows, err := repo.ReviewWithEvent(ctx, comment.ID, models.CommentStatusPending, models.CommentStatusApproved,
			func(c models.Comment, email string) repository.NotificationEvent {
				seen = c
				seenEmail = email
				return repository.NewCommentModerationEvent(c.ID, c.UserID, email, c.PostID, c.Status)
			})
		if err != nil {
			t.Fatalf("ReviewWithEvent 失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("rows = %d，期望 1", rows)
		}
		if seen.ID != comment.ID || seen.PostID != post.ID || seen.UserID != author.ID {
			t.Fatalf("fn 收到的评论不对: %+v", seen)
		}
		if seen.Status != models.CommentStatusApproved {
			t.Fatalf("fn 收到的 status = %q，期望 approved", seen.Status)
		}
		if seenEmail != author.Email {
			t.Fatalf("fn 收到的 email = %q，期望 %q", seenEmail, author.Email)
		}

		var got models.Comment
		if err := conn.First(&got, comment.ID).Error; err != nil {
			t.Fatalf("查询评论失败: %v", err)
		}
		if got.Status != models.CommentStatusApproved {
			t.Fatalf("评论 status = %q，期望 approved", got.Status)
		}

		wantEventID := "comment_moderation:" + strconv.FormatUint(uint64(comment.ID), 10) + ":approved"
		delivery := findDeliveryByEventID(t, conn, wantEventID)
		if delivery.UserID != author.ID {
			t.Fatalf("delivery.user_id = %d，期望 %d", delivery.UserID, author.ID)
		}
		if delivery.RecipientEmail != author.Email {
			t.Fatalf("recipient_email = %q，期望 %q", delivery.RecipientEmail, author.Email)
		}
		if !strings.Contains(string(delivery.TemplateData), strconv.FormatUint(uint64(post.ID), 10)) {
			t.Fatalf("template_data 缺少 post_id: %s", delivery.TemplateData)
		}
		outbox := listOutbox(t, conn, testNotificationMailTopic)
		if len(outbox) != 1 {
			t.Fatalf("outbox 行数 = %d，期望 1", len(outbox))
		}
		assertOutboxPayloadOnlyDeliveryID(t, outbox[0], delivery.ID, author.Email, "待审核内容")
	})

	t.Run("重复审核不重复登记", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := repository.NewCommentRepository(conn)
		author := createUser(t, conn, "bob")
		post := createPost(t, conn, author.ID, "文章")
		comment := createComment(t, conn, author.ID, post.ID, "内容", models.CommentStatusPending)

		if _, err := repo.ReviewWithEvent(ctx, comment.ID, models.CommentStatusPending, models.CommentStatusApproved,
			func(c models.Comment, email string) repository.NotificationEvent {
				return repository.NewCommentModerationEvent(c.ID, c.UserID, email, c.PostID, c.Status)
			}); err != nil {
			t.Fatalf("第一次审核失败: %v", err)
		}

		called := false
		rows, err := repo.ReviewWithEvent(ctx, comment.ID, models.CommentStatusPending, models.CommentStatusRejected,
			func(models.Comment, string) repository.NotificationEvent {
				called = true
				return repository.NotificationEvent{}
			})
		if err != nil {
			t.Fatalf("重复审核不应返回错误: %v", err)
		}
		if rows != 0 {
			t.Fatalf("rows = %d，期望 0", rows)
		}
		if called {
			t.Fatal("未命中时 fn 不应执行")
		}
		if n := countDeliveries(t, conn); n != 1 {
			t.Fatalf("投递行数 = %d，期望 1", n)
		}
	})

	t.Run("评论不存在不登记", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := repository.NewCommentRepository(conn)
		called := false

		rows, err := repo.ReviewWithEvent(ctx, 999999, models.CommentStatusPending, models.CommentStatusApproved,
			func(models.Comment, string) repository.NotificationEvent {
				called = true
				return repository.NotificationEvent{}
			})
		if err != nil {
			t.Fatalf("未命中不应返回错误: %v", err)
		}
		if rows != 0 {
			t.Fatalf("rows = %d，期望 0", rows)
		}
		if called {
			t.Fatal("评论不存在时 fn 不应执行")
		}
		if n := countDeliveries(t, conn); n != 0 {
			t.Fatalf("投递行数 = %d，期望 0", n)
		}
	})
}
