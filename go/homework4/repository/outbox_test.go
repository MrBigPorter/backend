package repository_test

// 本文件是 repository/outbox.go 的验收测试，实现需要提供：
//
//	type OutboxRepository interface {
//	    ProcessPending(ctx context.Context, batch int, publish OutboxPublisher) (int, error)
//	}
//
//	func NewOutboxRepository(db *gorm.DB) OutboxRepository

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

// mustCreateOutbox 直接写 outbox 表造数据。
func mustCreateOutbox(t *testing.T, conn *gorm.DB, topic, key string, availableAt time.Time) *models.Outbox {
	t.Helper()

	row := &models.Outbox{
		Topic:        topic,
		PartitionKey: key,
		Payload:      []byte(`{"job_id":1}`),
		AvailableAt:  availableAt,
	}
	if err := conn.Create(row).Error; err != nil {
		t.Fatalf("创建 outbox 失败: %v", err)
	}
	return row
}

// 证明：只领到点的行、按 id 顺序发布、成功后写 published_at 且不累加 attempts。
func TestOutboxRepositoryProcessPendingPublishesDueRows(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)
	ctx := context.Background()

	due1 := mustCreateOutbox(t, conn, "video.transcode.jobs", "41", time.Now().Add(-time.Minute))
	due2 := mustCreateOutbox(t, conn, "video.transcode.jobs", "42", time.Now().Add(-time.Second))
	future := mustCreateOutbox(t, conn, "video.transcode.jobs", "43", time.Now().Add(time.Hour))

	var published []models.Outbox
	claimed, err := repo.ProcessPending(ctx, 10, func(_ context.Context, row models.Outbox) error {
		published = append(published, row)
		return nil
	})
	if err != nil {
		t.Fatalf("ProcessPending 失败: %v", err)
	}
	if claimed != 2 {
		t.Fatalf("claimed=%d，想要 2", claimed)
	}
	if len(published) != 2 || published[0].ID != due1.ID || published[1].ID != due2.ID {
		t.Fatalf("发布的顺序/内容不对: %+v", published)
	}
	if published[0].PartitionKey != "41" {
		t.Fatalf("发布方拿到的 key=%q，想要 41", published[0].PartitionKey)
	}

	for _, id := range []uint{due1.ID, due2.ID} {
		var got models.Outbox
		if err := conn.First(&got, id).Error; err != nil {
			t.Fatalf("读取 outbox %d 失败: %v", id, err)
		}
		if got.PublishedAt == nil {
			t.Fatalf("outbox %d 未标记 published_at", id)
		}
		if got.Attempts != 0 {
			t.Fatalf("成功发布不应累加 attempts，得到 %d", got.Attempts)
		}
	}

	var got models.Outbox
	if err := conn.First(&got, future.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.PublishedAt != nil {
		t.Fatal("未到 available_at 的行不应被发布")
	}
}

// 证明：发布失败时行保持未发布，attempts+1 并记录 last_error；下次成功后可发布。
func TestOutboxRepositoryProcessPendingRecordsFailure(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)
	ctx := context.Background()

	row := mustCreateOutbox(t, conn, "video.transcode.jobs", "41", time.Now().Add(-time.Minute))

	boom := errors.New("kafka down")
	claimed, err := repo.ProcessPending(ctx, 10, func(context.Context, models.Outbox) error {
		return boom
	})
	if err != nil {
		t.Fatalf("ProcessPending 失败: %v", err)
	}
	if claimed != 1 {
		t.Fatalf("claimed=%d，想要 1", claimed)
	}

	var got models.Outbox
	if err := conn.First(&got, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.PublishedAt != nil {
		t.Fatal("发布失败的行不应标记 published_at")
	}
	if got.Attempts != 1 {
		t.Fatalf("attempts=%d，想要 1", got.Attempts)
	}
	if got.LastError == nil || !strings.Contains(*got.LastError, "kafka down") {
		t.Fatalf("last_error=%v，想要包含 kafka down", got.LastError)
	}

	// 下一轮发布成功：published_at 写入，attempts 不再增长。
	claimed, err = repo.ProcessPending(ctx, 10, func(context.Context, models.Outbox) error {
		return nil
	})
	if err != nil || claimed != 1 {
		t.Fatalf("第二次 ProcessPending: claimed=%d err=%v", claimed, err)
	}
	if err := conn.First(&got, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.PublishedAt == nil {
		t.Fatal("重试成功后应标记 published_at")
	}
	if got.Attempts != 1 {
		t.Fatalf("成功后 attempts 不应变化，得到 %d", got.Attempts)
	}
}

// 证明：已发布的行不会再被领取。
func TestOutboxRepositoryProcessPendingSkipsPublished(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)
	ctx := context.Background()

	row := mustCreateOutbox(t, conn, "video.transcode.jobs", "41", time.Now().Add(-time.Minute))
	if err := conn.Model(&models.Outbox{}).Where("id = ?", row.ID).
		Update("published_at", time.Now()).Error; err != nil {
		t.Fatalf("预置 published_at 失败: %v", err)
	}

	called := 0
	claimed, err := repo.ProcessPending(ctx, 10, func(context.Context, models.Outbox) error {
		called++
		return nil
	})
	if err != nil {
		t.Fatalf("ProcessPending 失败: %v", err)
	}
	if claimed != 0 || called != 0 {
		t.Fatalf("已发布的行被领取：claimed=%d called=%d", claimed, called)
	}
}

// 证明：非法 batch 直接报错，不去碰数据库。
func TestOutboxRepositoryProcessPendingRejectsZeroBatch(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)

	if _, err := repo.ProcessPending(context.Background(), 0, nil); err == nil {
		t.Fatal("batch=0 应返回错误")
	}
}

// 9.7：领取顺序必须按 available_at 再按 id，而不是只看 id。
// 这样 ORDER BY available_at, id 才能直接走 idx_outbox_pending
// （WHERE published_at IS NULL），不必扫描并过滤大量已发布行。
func TestOutboxRepositoryProcessPendingOrdersByAvailableAt(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)
	ctx := context.Background()

	// id 顺序与 available_at 顺序刻意相反：
	//   id=1 key=a 到点最晚（-1s），id=2 key=b 最早（-10s），id=3 key=c 居中（-5s）。
	mustCreateOutbox(t, conn, "video.transcode.jobs", "a", time.Now().Add(-time.Second))
	mustCreateOutbox(t, conn, "video.transcode.jobs", "b", time.Now().Add(-10*time.Second))
	mustCreateOutbox(t, conn, "video.transcode.jobs", "c", time.Now().Add(-5*time.Second))

	var order []string
	claimed, err := repo.ProcessPending(ctx, 10, func(_ context.Context, row models.Outbox) error {
		order = append(order, row.PartitionKey)
		return nil
	})
	if err != nil {
		t.Fatalf("ProcessPending 失败: %v", err)
	}
	if claimed != 3 {
		t.Fatalf("claimed=%d，想要 3", claimed)
	}

	want := []string{"b", "c", "a"}
	if len(order) != len(want) {
		t.Fatalf("发布顺序 = %v，想要 %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("发布顺序 = %v，想要 %v", order, want)
		}
	}
}
