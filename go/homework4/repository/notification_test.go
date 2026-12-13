package repository_test

// 本文件是 repository/notification.go 的验收测试（tasks 2.2、2.5）。
// 实现需要提供：
//
//	type NotificationRepository interface {
//	    Claim(ctx context.Context, deliveryID uint, workerID string) (*models.NotificationDelivery, error)
//	    MarkSent(ctx context.Context, deliveryID uint, workerID string) error
//	    Fail(ctx context.Context, deliveryID uint, workerID, reason string, retryable bool, backoff time.Duration) (bool, error)
//	    RecoverStale(ctx context.Context, staleAfter time.Duration, limit int) (NotificationStaleResult, error)
//	    DeleteTerminalBefore(ctx context.Context, cutoff time.Time, batch int) (int, error)
//	}
//
//	func NewNotificationRepository(db *gorm.DB, mailTopic, dlqTopic string) NotificationRepository
//
// models.NotificationDelivery 字段：
//	ID, EventID, EventType, UserID, RecipientEmail, TemplateData []byte,
//	Status, Attempts, MaxAttempts, NextRunAt, LockedAt, WorkerID, LastError, SentAt,
//	CreatedAt, UpdatedAt

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

const (
	testNotificationMailTopic = "notification.email"
	testNotificationDLQTopic  = "notification.email.dlq"
)

func newNotificationRepo(conn *gorm.DB) repository.NotificationRepository {
	return repository.NewNotificationRepository(conn, testNotificationMailTopic, testNotificationDLQTopic)
}

// mustCreateDelivery 直接写投递表造数据。
func mustCreateDelivery(t *testing.T, conn *gorm.DB, userID uint, eventID, status string, attempts, maxAttempts int, nextRunAt time.Time) *models.NotificationDelivery {
	t.Helper()

	row := &models.NotificationDelivery{
		EventID:        eventID,
		EventType:      models.NotificationEventRegisterWelcome,
		UserID:         userID,
		RecipientEmail: "alice@example.com",
		TemplateData:   []byte(`{"nickname":"alice"}`),
		Status:         status,
		Attempts:       attempts,
		MaxAttempts:    maxAttempts,
		NextRunAt:      nextRunAt,
	}
	if err := conn.Create(row).Error; err != nil {
		t.Fatalf("创建投递失败: %v", err)
	}
	return row
}

func mustFindDelivery(t *testing.T, conn *gorm.DB, id uint) models.NotificationDelivery {
	t.Helper()

	var row models.NotificationDelivery
	if err := conn.First(&row, id).Error; err != nil {
		t.Fatalf("查询投递 %d 失败: %v", id, err)
	}
	return row
}

func countDeliveries(t *testing.T, conn *gorm.DB) int64 {
	t.Helper()

	var n int64
	if err := conn.Model(&models.NotificationDelivery{}).Count(&n).Error; err != nil {
		t.Fatalf("统计投递失败: %v", err)
	}
	return n
}

func listOutbox(t *testing.T, conn *gorm.DB, topic string) []models.Outbox {
	t.Helper()

	var rows []models.Outbox
	if err := conn.Where("topic = ?", topic).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("查询 outbox 失败: %v", err)
	}
	return rows
}

// 证明：领取是条件 UPDATE，命中才 attempts+1 并写锁；重复/未到点/耗尽都返回 nil。
func TestNotificationRepositoryClaim(t *testing.T) {
	ctx := context.Background()

	t.Run("成功领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "alice")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:1",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))

		claimed, err := repo.Claim(ctx, row.ID, "mail-worker-1")
		if err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}
		if claimed == nil {
			t.Fatal("应领取到投递")
		}
		if claimed.Status != models.NotificationStatusProcessing {
			t.Fatalf("status = %q，期望 processing", claimed.Status)
		}
		if claimed.Attempts != 1 {
			t.Fatalf("attempts = %d，期望 1（领取即 +1）", claimed.Attempts)
		}

		got := mustFindDelivery(t, conn, row.ID)
		if got.WorkerID == nil || *got.WorkerID != "mail-worker-1" {
			t.Fatalf("worker_id = %v，期望 mail-worker-1", got.WorkerID)
		}
		if got.LockedAt == nil {
			t.Fatal("locked_at 应被写入")
		}
	})

	t.Run("重复消息不重复领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "bob")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:2",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))

		if _, err := repo.Claim(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("首次领取失败: %v", err)
		}
		claimed, err := repo.Claim(ctx, row.ID, "mail-worker-2")
		if err != nil {
			t.Fatalf("重复领取返回错误: %v", err)
		}
		if claimed != nil {
			t.Fatal("processing 的投递不应被再次领取")
		}
	})

	t.Run("退避时间未到不领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "carol")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:3",
			models.NotificationStatusPending, 0, 4, time.Now().Add(10*time.Minute))

		claimed, err := repo.Claim(ctx, row.ID, "mail-worker-1")
		if err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}
		if claimed != nil {
			t.Fatal("next_run_at 未到的投递不应被领取")
		}
	})

	t.Run("次数耗尽不领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "dave")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:4",
			models.NotificationStatusPending, 4, 4, time.Now().Add(-time.Second))

		claimed, err := repo.Claim(ctx, row.ID, "mail-worker-1")
		if err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}
		if claimed != nil {
			t.Fatal("attempts 已达 max_attempts 的投递不应被领取")
		}
	})

	t.Run("参数非法报错", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)

		if _, err := repo.Claim(ctx, 0, "mail-worker-1"); err == nil {
			t.Fatal("deliveryID=0 应报错")
		}
		if _, err := repo.Claim(ctx, 1, "  "); err == nil {
			t.Fatal("workerID 为空应报错")
		}
	})
}

// 证明：MarkSent 只在「仍由本 worker 持有且处于 processing」时生效。
func TestNotificationRepositoryMarkSent(t *testing.T) {
	ctx := context.Background()

	t.Run("成功标记", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "alice")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:1",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))
		if _, err := repo.Claim(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}

		if err := repo.MarkSent(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("MarkSent 失败: %v", err)
		}

		got := mustFindDelivery(t, conn, row.ID)
		if got.Status != models.NotificationStatusSent {
			t.Fatalf("status = %q，期望 sent", got.Status)
		}
		if got.SentAt == nil {
			t.Fatal("sent_at 应被写入")
		}
		if got.WorkerID != nil || got.LockedAt != nil {
			t.Fatalf("终态应清锁: worker_id=%v locked_at=%v", got.WorkerID, got.LockedAt)
		}
	})

	t.Run("非本 worker 不生效", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "bob")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:2",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))
		if _, err := repo.Claim(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}

		if err := repo.MarkSent(ctx, row.ID, "mail-worker-2"); err == nil {
			t.Fatal("非持有者 MarkSent 应报错")
		}
		if got := mustFindDelivery(t, conn, row.ID); got.Status != models.NotificationStatusProcessing {
			t.Fatalf("status = %q，期望保持 processing", got.Status)
		}
	})

	t.Run("非 processing 不生效", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "carol")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:3",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))

		if err := repo.MarkSent(ctx, row.ID, "mail-worker-1"); err == nil {
			t.Fatal("pending 状态 MarkSent 应报错")
		}
	})
}

// 证明：可重试失败回 pending 并写延迟 outbox；耗尽/不可重试进 failed + DLQ。
func TestNotificationRepositoryFail(t *testing.T) {
	ctx := context.Background()

	t.Run("可重试回队列", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "alice")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:1",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))
		if _, err := repo.Claim(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}

		before := time.Now()
		retried, err := repo.Fail(ctx, row.ID, "mail-worker-1", "smtp timeout: 30s", true, 5*time.Minute)
		if err != nil {
			t.Fatalf("Fail 失败: %v", err)
		}
		if !retried {
			t.Fatal("未耗尽次数时应安排重试")
		}

		got := mustFindDelivery(t, conn, row.ID)
		if got.Status != models.NotificationStatusPending {
			t.Fatalf("status = %q，期望 pending", got.Status)
		}
		if got.WorkerID != nil || got.LockedAt != nil {
			t.Fatal("回队列应清锁")
		}
		if got.Attempts != 1 {
			t.Fatalf("attempts = %d，期望保持 1", got.Attempts)
		}
		wantNext := before.Add(5 * time.Minute)
		if d := got.NextRunAt.Sub(wantNext); d < -2*time.Second || d > 2*time.Second {
			t.Fatalf("next_run_at = %v，期望约 %v", got.NextRunAt, wantNext)
		}
		if got.LastError == nil || !strings.Contains(*got.LastError, "smtp timeout") {
			t.Fatalf("last_error = %v，期望包含失败原因", got.LastError)
		}

		rows := listOutbox(t, conn, testNotificationMailTopic)
		if len(rows) != 1 {
			t.Fatalf("mail outbox 行数 = %d，期望 1", len(rows))
		}
		if d := rows[0].AvailableAt.Sub(got.NextRunAt); d < -time.Second || d > time.Second {
			t.Fatalf("outbox available_at = %v，应等于 next_run_at %v", rows[0].AvailableAt, got.NextRunAt)
		}
		if want := strconv.FormatUint(uint64(user.ID), 10); rows[0].PartitionKey != want {
			t.Fatalf("partition_key = %q，期望用户 ID %q", rows[0].PartitionKey, want)
		}
	})

	t.Run("次数耗尽进 DLQ", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "bob")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:2",
			models.NotificationStatusPending, 3, 4, time.Now().Add(-time.Second))
		if _, err := repo.Claim(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}

		retried, err := repo.Fail(ctx, row.ID, "mail-worker-1", "smtp timeout: 30s", true, time.Minute)
		if err != nil {
			t.Fatalf("Fail 失败: %v", err)
		}
		if retried {
			t.Fatal("次数耗尽不应再重试")
		}

		got := mustFindDelivery(t, conn, row.ID)
		if got.Status != models.NotificationStatusFailed {
			t.Fatalf("status = %q，期望 failed", got.Status)
		}
		if len(listOutbox(t, conn, testNotificationMailTopic)) != 0 {
			t.Fatal("终态不应再写 mail topic")
		}
		dlq := listOutbox(t, conn, testNotificationDLQTopic)
		if len(dlq) != 1 {
			t.Fatalf("DLQ 行数 = %d，期望 1", len(dlq))
		}
		if want := strconv.FormatUint(uint64(user.ID), 10); dlq[0].PartitionKey != want {
			t.Fatalf("DLQ partition_key = %q，期望用户 ID %q", dlq[0].PartitionKey, want)
		}
	})

	t.Run("不可重试直接 DLQ", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "carol")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:3",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))
		if _, err := repo.Claim(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}

		retried, err := repo.Fail(ctx, row.ID, "mail-worker-1", "template not found", false, time.Minute)
		if err != nil {
			t.Fatalf("Fail 失败: %v", err)
		}
		if retried {
			t.Fatal("不可重试错误不应安排重试")
		}
		if got := mustFindDelivery(t, conn, row.ID); got.Status != models.NotificationStatusFailed {
			t.Fatalf("status = %q，期望 failed", got.Status)
		}
		if len(listOutbox(t, conn, testNotificationDLQTopic)) != 1 {
			t.Fatal("不可重试错误应写一条 DLQ")
		}
	})

	t.Run("非本 worker 不改行", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newNotificationRepo(conn)
		user := createUser(t, conn, "dave")
		row := mustCreateDelivery(t, conn, user.ID, "register_welcome:4",
			models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Second))
		if _, err := repo.Claim(ctx, row.ID, "mail-worker-1"); err != nil {
			t.Fatalf("Claim 失败: %v", err)
		}

		retried, err := repo.Fail(ctx, row.ID, "mail-worker-2", "smtp timeout", true, time.Minute)
		if err != nil {
			t.Fatalf("Fail 失败: %v", err)
		}
		if retried {
			t.Fatal("非持有者不应安排重试")
		}
		if got := mustFindDelivery(t, conn, row.ID); got.Status != models.NotificationStatusProcessing {
			t.Fatalf("status = %q，期望保持 processing", got.Status)
		}
	})
}

// 证明：stale 回收只处理超时 processing；未耗尽回 pending 并补 outbox，耗尽进 failed + DLQ。
func TestNotificationRepositoryRecoverStale(t *testing.T) {
	ctx := context.Background()
	_, conn := newTestEnv(t)
	repo := newNotificationRepo(conn)

	user := createUser(t, conn, "alice")
	requeue := mustCreateDelivery(t, conn, user.ID, "register_welcome:1",
		models.NotificationStatusProcessing, 1, 4, time.Now().Add(-time.Minute))
	exhausted := mustCreateDelivery(t, conn, user.ID, "register_welcome:2",
		models.NotificationStatusProcessing, 4, 4, time.Now().Add(-time.Minute))
	recent := mustCreateDelivery(t, conn, user.ID, "register_welcome:3",
		models.NotificationStatusProcessing, 1, 4, time.Now().Add(-time.Minute))
	pending := mustCreateDelivery(t, conn, user.ID, "register_welcome:4",
		models.NotificationStatusPending, 0, 4, time.Now().Add(-time.Minute))

	old := time.Now().Add(-2 * time.Hour)
	for _, id := range []uint{requeue.ID, exhausted.ID} {
		if err := conn.Model(&models.NotificationDelivery{}).Where("id = ?", id).
			Updates(map[string]any{"locked_at": old, "worker_id": "dead-worker"}).Error; err != nil {
			t.Fatalf("构造 stale 行失败: %v", err)
		}
	}
	if err := conn.Model(&models.NotificationDelivery{}).Where("id = ?", recent.ID).
		Updates(map[string]any{"locked_at": time.Now(), "worker_id": "alive-worker"}).Error; err != nil {
		t.Fatalf("构造新鲜行失败: %v", err)
	}

	result, err := repo.RecoverStale(ctx, time.Hour, 10)
	if err != nil {
		t.Fatalf("RecoverStale 失败: %v", err)
	}
	if result.Requeued != 1 || result.Failed != 1 {
		t.Fatalf("result = %+v，期望 Requeued=1 Failed=1", result)
	}

	got := mustFindDelivery(t, conn, requeue.ID)
	if got.Status != models.NotificationStatusPending {
		t.Fatalf("requeue status = %q，期望 pending", got.Status)
	}
	if got.WorkerID != nil || got.LockedAt != nil {
		t.Fatal("回收应清锁")
	}
	if got.Attempts != 1 {
		t.Fatalf("attempts = %d，回收不应改次数", got.Attempts)
	}
	if len(listOutbox(t, conn, testNotificationMailTopic)) != 1 {
		t.Fatal("回收后应补一条 mail outbox")
	}

	if got := mustFindDelivery(t, conn, exhausted.ID); got.Status != models.NotificationStatusFailed {
		t.Fatalf("exhausted status = %q，期望 failed", got.Status)
	}
	if len(listOutbox(t, conn, testNotificationDLQTopic)) != 1 {
		t.Fatal("次数耗尽应写一条 DLQ")
	}

	if got := mustFindDelivery(t, conn, recent.ID); got.Status != models.NotificationStatusProcessing {
		t.Fatalf("新鲜行 status = %q，不应被回收", got.Status)
	}
	if got := mustFindDelivery(t, conn, pending.ID); got.Status != models.NotificationStatusPending {
		t.Fatalf("pending 行 status = %q，不应被回收", got.Status)
	}

	if _, err := repo.RecoverStale(ctx, 0, 10); err == nil {
		t.Fatal("staleAfter<=0 应报错")
	}
	if _, err := repo.RecoverStale(ctx, time.Hour, 0); err == nil {
		t.Fatal("limit<=0 应报错")
	}
}

// 证明：只删过期的 sent/failed，pending/processing 与未过期终态保留，且遵守 batch。
func TestNotificationRepositoryDeleteTerminalBefore(t *testing.T) {
	ctx := context.Background()
	_, conn := newTestEnv(t)
	repo := newNotificationRepo(conn)

	user := createUser(t, conn, "alice")
	oldSent := mustCreateDelivery(t, conn, user.ID, "register_welcome:1",
		models.NotificationStatusSent, 1, 4, time.Now())
	oldFailed := mustCreateDelivery(t, conn, user.ID, "register_welcome:2",
		models.NotificationStatusFailed, 4, 4, time.Now())
	oldPending := mustCreateDelivery(t, conn, user.ID, "register_welcome:3",
		models.NotificationStatusPending, 0, 4, time.Now())
	freshSent := mustCreateDelivery(t, conn, user.ID, "register_welcome:4",
		models.NotificationStatusSent, 1, 4, time.Now())

	oldTime := time.Now().Add(-60 * 24 * time.Hour)
	for _, id := range []uint{oldSent.ID, oldFailed.ID, oldPending.ID} {
		if err := conn.Model(&models.NotificationDelivery{}).Where("id = ?", id).
			Update("updated_at", oldTime).Error; err != nil {
			t.Fatalf("调整 updated_at 失败: %v", err)
		}
	}

	deleted, err := repo.DeleteTerminalBefore(ctx, time.Now().Add(-30*24*time.Hour), 1)
	if err != nil {
		t.Fatalf("DeleteTerminalBefore 失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("第一批删除 %d 行，期望 1（batch 限制）", deleted)
	}

	deleted, err = repo.DeleteTerminalBefore(ctx, time.Now().Add(-30*24*time.Hour), 10)
	if err != nil {
		t.Fatalf("DeleteTerminalBefore 失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("第二批删除 %d 行，期望 1（剩下另一条过期终态）", deleted)
	}

	if err := conn.First(&models.NotificationDelivery{}, oldPending.ID).Error; err != nil {
		t.Fatal("pending 行不应被删除")
	}
	if err := conn.First(&models.NotificationDelivery{}, freshSent.ID).Error; err != nil {
		t.Fatal("未过期 sent 行不应被删除")
	}
	if n := countDeliveries(t, conn); n != 2 {
		t.Fatalf("剩余投递 %d 行，期望 2", n)
	}

	if _, err := repo.DeleteTerminalBefore(ctx, time.Now(), 0); err == nil {
		t.Fatal("batch<=0 应报错")
	}
}

// 事件构造函数：event_id 格式、模板数据最小化、登录事件每次唯一。
func TestNotificationEventConstructors(t *testing.T) {
	t.Run("注册欢迎", func(t *testing.T) {
		ev := repository.NewRegisterWelcomeEvent(42, "alice@example.com", "Alice")
		if ev.EventID != "register_welcome:42" {
			t.Fatalf("EventID = %q", ev.EventID)
		}
		if ev.EventType != models.NotificationEventRegisterWelcome {
			t.Fatalf("EventType = %q", ev.EventType)
		}
		if ev.UserID != 42 || ev.RecipientEmail != "alice@example.com" {
			t.Fatalf("用户/邮箱不对: %+v", ev)
		}
		if got, _ := ev.TemplateData["nickname"].(string); got != "Alice" {
			t.Fatalf("TemplateData[nickname] = %v", ev.TemplateData["nickname"])
		}
	})

	t.Run("注册验证", func(t *testing.T) {
		ev := repository.NewRegisterVerifyEvent(42, "alice@example.com")
		if ev.EventID != "register_verify:42" {
			t.Fatalf("EventID = %q", ev.EventID)
		}
		if ev.EventType != models.NotificationEventRegisterVerify {
			t.Fatalf("EventType = %q", ev.EventType)
		}
		if ev.UserID != 42 || ev.RecipientEmail != "alice@example.com" {
			t.Fatalf("用户/邮箱不对: %+v", ev)
		}
		if len(ev.TemplateData) != 0 {
			t.Fatalf("TemplateData 应为空（token 发送时才生成），实际 %+v", ev.TemplateData)
		}
	})

	t.Run("重发验证每次唯一", func(t *testing.T) {
		a := repository.NewRegisterVerifyResendEvent(42, "alice@example.com")
		b := repository.NewRegisterVerifyResendEvent(42, "alice@example.com")
		for _, ev := range []repository.NotificationEvent{a, b} {
			if !strings.HasPrefix(ev.EventID, "register_verify:42:") {
				t.Fatalf("EventID = %q，前缀不对", ev.EventID)
			}
			if ev.EventType != models.NotificationEventRegisterVerify {
				t.Fatalf("EventType = %q", ev.EventType)
			}
			if ev.UserID != 42 || ev.RecipientEmail != "alice@example.com" {
				t.Fatalf("用户/邮箱不对: %+v", ev)
			}
			if len(ev.TemplateData) != 0 {
				t.Fatalf("TemplateData 应为空（token 发送时才生成），实际 %+v", ev.TemplateData)
			}
		}
		if a.EventID == b.EventID {
			t.Fatal("两次重发应生成不同 event_id")
		}
	})

	t.Run("登录提醒每次唯一", func(t *testing.T) {
		a := repository.NewLoginAlertEvent(42, "alice@example.com")
		b := repository.NewLoginAlertEvent(42, "alice@example.com")
		if !strings.HasPrefix(a.EventID, "login_alert:42:") {
			t.Fatalf("EventID = %q，缺少前缀", a.EventID)
		}
		if a.EventID == b.EventID {
			t.Fatal("两次登录应生成不同 event_id")
		}
		for _, forbidden := range []string{"ip", "ua", "user_agent"} {
			if _, ok := a.TemplateData[forbidden]; ok {
				t.Fatalf("登录模板不应包含 %q", forbidden)
			}
		}
	})

	t.Run("改密通知", func(t *testing.T) {
		ev := repository.NewPasswordChangedEvent(42, "alice@example.com", 7)
		if ev.EventID != "password_changed:42:7" {
			t.Fatalf("EventID = %q", ev.EventID)
		}
		if ev.EventType != models.NotificationEventPasswordChanged {
			t.Fatalf("EventType = %q", ev.EventType)
		}
	})

	t.Run("评论审核结果", func(t *testing.T) {
		ev := repository.NewCommentModerationEvent(9, 5, "bob@example.com", 11, models.CommentStatusApproved)
		if ev.EventID != "comment_moderation:9:approved" {
			t.Fatalf("EventID = %q", ev.EventID)
		}
		if ev.EventType != models.NotificationEventCommentModeration {
			t.Fatalf("EventType = %q", ev.EventType)
		}
		if ev.UserID != 5 || ev.RecipientEmail != "bob@example.com" {
			t.Fatalf("用户/邮箱不对: %+v", ev)
		}
		if got := fmt.Sprint(ev.TemplateData["post_id"]); got != "11" {
			t.Fatalf("TemplateData[post_id] = %v，期望 11", ev.TemplateData["post_id"])
		}
		if got := fmt.Sprint(ev.TemplateData["status"]); got != models.CommentStatusApproved {
			t.Fatalf("TemplateData[status] = %v", ev.TemplateData["status"])
		}
		if _, ok := ev.TemplateData["content"]; ok {
			t.Fatal("审核模板不应包含评论正文")
		}
	})
}
