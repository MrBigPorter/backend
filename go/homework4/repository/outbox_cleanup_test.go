package repository_test

// 本文件是 tasks 9.4 的验收测试：已发布的 outbox 保留 7 天后分批删除。
// 实现需要提供：
//
//	DeletePublishedBefore(ctx context.Context, cutoff time.Time, batch int) (int, error)
//
// 返回本批实际删除的行数；未发布的行（published_at IS NULL）永远不动。

import (
	"context"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

// mustMarkOutboxPublished 把一行标成在指定时间发布。
func mustMarkOutboxPublished(t *testing.T, conn *gorm.DB, id uint, at time.Time) {
	t.Helper()

	if err := conn.Model(&models.Outbox{}).Where("id = ?", id).
		Update("published_at", at).Error; err != nil {
		t.Fatalf("标记 outbox %d 发布时间失败: %v", id, err)
	}
}

func mustFindOutbox(t *testing.T, conn *gorm.DB, id uint) *models.Outbox {
	t.Helper()

	var row models.Outbox
	if err := conn.First(&row, id).Error; err != nil {
		t.Fatalf("读取 outbox %d 失败: %v", id, err)
	}
	return &row
}

// 正例/生命周期：只删「已发布且早于 cutoff」的行。
func TestOutboxRepositoryDeletePublishedBefore(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)
	ctx := context.Background()

	// 三条边界行：过期已发布、最近已发布、过期但未发布。
	oldPublished := mustCreateOutbox(t, conn, "video.transcode.jobs", "41", time.Now().Add(-8*24*time.Hour))
	freshPublished := mustCreateOutbox(t, conn, "video.transcode.jobs", "42", time.Now().Add(-8*24*time.Hour))
	oldUnpublished := mustCreateOutbox(t, conn, "video.transcode.jobs", "43", time.Now().Add(-8*24*time.Hour))

	mustMarkOutboxPublished(t, conn, oldPublished.ID, time.Now().Add(-8*24*time.Hour))
	mustMarkOutboxPublished(t, conn, freshPublished.ID, time.Now().Add(-24*time.Hour))

	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	deleted, err := repo.DeletePublishedBefore(ctx, cutoff, 10)
	if err != nil {
		t.Fatalf("DeletePublishedBefore 失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted=%d，想要 1", deleted)
	}

	// 过期已发布的行应消失；用 Unscoped 也查不到（物理删除）。
	var gone models.Outbox
	if err := conn.Unscoped().First(&gone, oldPublished.ID).Error; err == nil {
		t.Fatal("过期已发布的行应被删除")
	}

	// 最近发布的行保留。
	if got := mustFindOutbox(t, conn, freshPublished.ID); got.PublishedAt == nil {
		t.Fatal("最近发布的行应保留且 published_at 不变")
	}

	// 未发布的行无论多老都必须保留。
	if got := mustFindOutbox(t, conn, oldUnpublished.ID); got.PublishedAt != nil {
		t.Fatal("未发布的行不应被误标")
	}
}

// 数据量：一次最多删 batch 条，剩下的下次继续。
func TestOutboxRepositoryDeletePublishedBeforeRespectsBatch(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)
	ctx := context.Background()

	old := time.Now().Add(-8 * 24 * time.Hour)
	first := mustCreateOutbox(t, conn, "video.transcode.jobs", "41", old)
	second := mustCreateOutbox(t, conn, "video.transcode.jobs", "42", old)
	mustMarkOutboxPublished(t, conn, first.ID, old)
	mustMarkOutboxPublished(t, conn, second.ID, old)

	cutoff := time.Now().Add(-7 * 24 * time.Hour)

	deleted, err := repo.DeletePublishedBefore(ctx, cutoff, 1)
	if err != nil {
		t.Fatalf("DeletePublishedBefore 失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("第一轮 deleted=%d，想要 1", deleted)
	}

	var remaining int64
	if err := conn.Model(&models.Outbox{}).Count(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("第一轮后剩 %d 行，想要 1 行", remaining)
	}

	// 下一轮删掉最后一条。
	deleted, err = repo.DeletePublishedBefore(ctx, cutoff, 1)
	if err != nil {
		t.Fatalf("第二轮 DeletePublishedBefore 失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("第二轮 deleted=%d，想要 1", deleted)
	}
}

// 正例：没有过期行时返回 0，不报错。
func TestOutboxRepositoryDeletePublishedBeforeNoRows(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)

	deleted, err := repo.DeletePublishedBefore(context.Background(), time.Now().Add(-7*24*time.Hour), 10)
	if err != nil {
		t.Fatalf("DeletePublishedBefore 失败: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("deleted=%d，想要 0", deleted)
	}
}

// 反例：非法参数直接报错，不去碰数据库。
// cutoff 为零值等于「删掉所有已发布行」，必须拒绝。
func TestOutboxRepositoryDeletePublishedBeforeRejectsBadArgs(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)

	if _, err := repo.DeletePublishedBefore(context.Background(), time.Time{}, 10); err == nil {
		t.Fatal("cutoff 为零值应报错")
	}
	if _, err := repo.DeletePublishedBefore(context.Background(), time.Now(), 0); err == nil {
		t.Fatal("batch=0 应报错")
	}
}

// 9.7：分批清理必须按 published_at 再按 id 取最老的一批，
// 这样 ORDER BY published_at, id 才能走 idx_outbox_published 的部分索引。
func TestOutboxRepositoryDeletePublishedBeforeDeletesOldestFirst(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewOutboxRepository(conn)
	ctx := context.Background()

	// id 小的反而发布得更晚：id=1 发布于 8 天前，id=2 发布于 30 天前。
	recent := mustCreateOutbox(t, conn, "video.transcode.jobs", "41", time.Now().Add(-8*24*time.Hour))
	oldest := mustCreateOutbox(t, conn, "video.transcode.jobs", "42", time.Now().Add(-30*24*time.Hour))
	mustMarkOutboxPublished(t, conn, recent.ID, time.Now().Add(-8*24*time.Hour))
	mustMarkOutboxPublished(t, conn, oldest.ID, time.Now().Add(-30*24*time.Hour))

	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	deleted, err := repo.DeletePublishedBefore(ctx, cutoff, 1)
	if err != nil {
		t.Fatalf("DeletePublishedBefore 失败: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted=%d，想要 1", deleted)
	}

	// 发布更早的 id=2 应先被删；id=1 留给下一批。
	var count int64
	if err := conn.Model(&models.Outbox{}).Where("id = ?", oldest.ID).Count(&count).Error; err != nil {
		t.Fatalf("查询 oldest 失败: %v", err)
	}
	if count != 0 {
		t.Fatalf("应删除 published_at 更早的行 %d，实际还在", oldest.ID)
	}
	if err := conn.Model(&models.Outbox{}).Where("id = ?", recent.ID).Count(&count).Error; err != nil {
		t.Fatalf("查询 recent 失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("published_at 较新的行 %d 不应在本批被删", recent.ID)
	}
}
