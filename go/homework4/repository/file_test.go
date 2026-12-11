package repository_test

// 本文件是 repository/file.go 的验收测试，实现需要提供：
//
//	type FileRepository interface {
//	    CreatePending(ctx context.Context, file *models.File) error
//	    FindByIDAndUser(ctx context.Context, id, userID uint) (*models.File, error)
//	    FindTranscodeByFileID(ctx context.Context, id, userID uint) (*models.VideoTranscode, error)
//	    CompleteIfPending(ctx context.Context, id, userID uint, updates map[string]any) (int64, error)
//	    DeleteIfUnused(ctx context.Context, id, userID uint) (int64, error)
//	    SumQuotaBytes(ctx context.Context, userID uint) (int64, error)
//	    CountPending(ctx context.Context, userID uint) (int64, error)
//	    ClaimExpiredPending(ctx context.Context, now time.Time, limit int) ([]models.File, error)
//	    WithTx(tx *gorm.DB) FileRepository
//	    CreateOutbox(ctx context.Context, outbox *models.Outbox) error
//	    CreatePendingWithinQuota(ctx context.Context, file *models.File, maxPending, maxQuotaBytes int64) error
//	}
//
//	func NewFileRepository(db *gorm.DB) FileRepository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

var fileKeySeq atomic.Int64

type fileOption func(*models.File)

func withFileStatus(status string) fileOption {
	return func(f *models.File) { f.Status = status }
}

func withFileExpiresAt(at time.Time) fileOption {
	return func(f *models.File) { f.ExpiresAt = &at }
}

func withFileSize(size int64) fileOption {
	return func(f *models.File) { f.SizeBytes = size }
}

func withFilePurpose(purpose string) fileOption {
	return func(f *models.File) { f.Purpose = purpose }
}

// mustCreateFile 直接写 files 表造数据；expires_at 默认 24 小时后。
func mustCreateFile(t *testing.T, conn *gorm.DB, userID uint, opts ...fileOption) *models.File {
	t.Helper()

	n := fileKeySeq.Add(1)
	expiresAt := time.Now().Add(24 * time.Hour)
	file := &models.File{
		UserID:       userID,
		Purpose:      models.FilePurposeAttachment,
		Status:       models.FileStatusPending,
		IncomingKey:  fmt.Sprintf("incoming/%d/%d", userID, n),
		FinalBucket:  "blog-private",
		FinalKey:     fmt.Sprintf("files/%d/%d", userID, n),
		OriginalName: "demo.mp4",
		ContentType:  "video/mp4",
		SizeBytes:    1024,
		ExpiresAt:    &expiresAt,
	}
	for _, opt := range opts {
		opt(file)
	}
	if err := conn.Create(file).Error; err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	return file
}

func mustCreateTranscode(t *testing.T, conn *gorm.DB, fileID uint, status string) *models.VideoTranscode {
	t.Helper()

	job := &models.VideoTranscode{
		FileID:      fileID,
		Status:      status,
		MaxAttempts: 3,
		// 比当前时间早 1 分钟：ClaimJob 用数据库的 now() 判断 next_run_at <= now()，
		// 应用进程和 Postgres 的时钟有几毫秒偏差，用 time.Now() 会偶发「还没到点」。
		NextRunAt: time.Now().Add(-time.Minute),
	}
	if err := conn.Create(job).Error; err != nil {
		t.Fatalf("创建转码任务失败: %v", err)
	}
	return job
}

func mustFindFile(t *testing.T, conn *gorm.DB, id uint) *models.File {
	t.Helper()

	var file models.File
	if err := conn.Unscoped().First(&file, id).Error; err != nil {
		t.Fatalf("读取文件 %d 失败: %v", id, err)
	}
	return &file
}

func TestFileRepositoryCreatePendingAndFind(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	owner := createUser(t, conn, "file-owner")
	other := createUser(t, conn, "file-other")
	// PostgreSQL timestamptz 只存到微秒；Linux 上 time.Now() 带纳秒，
	// 不截断会让读回值与写入值不 Equal（macOS 时钟精度恰好掩盖了这个问题）。
	expiresAt := time.Now().Add(12 * time.Hour).Truncate(time.Microsecond)

	file := &models.File{
		UserID:       owner.ID,
		Purpose:      models.FilePurposeAvatar,
		IncomingKey:  "incoming/owner/1",
		FinalBucket:  "blog-public",
		FinalKey:     "avatars/owner/1",
		OriginalName: "me.png",
		ContentType:  "image/png",
		SizeBytes:    2048,
		ExpiresAt:    &expiresAt,
	}
	if err := repo.CreatePending(context.Background(), file); err != nil {
		t.Fatalf("CreatePending 失败: %v", err)
	}
	if file.ID == 0 {
		t.Fatal("CreatePending 后没有回填 ID")
	}

	got, err := repo.FindByIDAndUser(context.Background(), file.ID, owner.ID)
	if err != nil {
		t.Fatalf("本人查询失败: %v", err)
	}
	if got.Status != models.FileStatusPending {
		t.Fatalf("status = %q, 期望 pending（应使用数据库默认值）", got.Status)
	}
	if got.SizeBytes != 2048 || got.OriginalName != "me.png" {
		t.Fatalf("读回字段不符: %+v", got)
	}
	if got.ExpiresAt == nil || !got.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("expires_at = %v, 期望 %v", got.ExpiresAt, expiresAt)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("created_at 没有被数据库填充")
	}

	if _, err := repo.FindByIDAndUser(context.Background(), file.ID, other.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("他人查询 err = %v, 期望 ErrNotFound", err)
	}
	if _, err := repo.FindByIDAndUser(context.Background(), 999999, owner.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("不存在 err = %v, 期望 ErrNotFound", err)
	}
}

func TestFileRepositoryCompleteIfPending(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	owner := createUser(t, conn, "complete-owner")
	other := createUser(t, conn, "complete-other")
	file := mustCreateFile(t, conn, owner.ID)

	completedAt := time.Now().Truncate(time.Microsecond)
	updates := map[string]any{
		"status":       models.FileStatusReady,
		"size_bytes":   int64(4096),
		"completed_at": completedAt,
		"expires_at":   nil,
		"etag":         "etag-complete",
	}

	rows, err := repo.CompleteIfPending(context.Background(), file.ID, other.ID, updates)
	if err != nil {
		t.Fatalf("他人 complete 失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("他人 complete rows = %d, 期望 0", rows)
	}

	rows, err = repo.CompleteIfPending(context.Background(), file.ID, owner.ID, updates)
	if err != nil {
		t.Fatalf("本人 complete 失败: %v", err)
	}
	if rows != 1 {
		t.Fatalf("本人 complete rows = %d, 期望 1", rows)
	}

	got, err := repo.FindByIDAndUser(context.Background(), file.ID, owner.ID)
	if err != nil {
		t.Fatalf("完成后查询失败: %v", err)
	}
	if got.Status != models.FileStatusReady {
		t.Fatalf("status = %q, 期望 ready", got.Status)
	}
	if got.SizeBytes != 4096 {
		t.Fatalf("size_bytes = %d, 期望 4096", got.SizeBytes)
	}
	if got.CompletedAt == nil || !got.CompletedAt.Equal(completedAt) {
		t.Fatalf("completed_at = %v, 期望 %v", got.CompletedAt, completedAt)
	}
	if got.ExpiresAt != nil {
		t.Fatalf("expires_at = %v, 期望 NULL", got.ExpiresAt)
	}
	if got.ETag == nil || *got.ETag != "etag-complete" {
		t.Fatalf("etag = %v", got.ETag)
	}

	// 重复 complete 不产生第二次状态变更。
	rows, err = repo.CompleteIfPending(context.Background(), file.ID, owner.ID, updates)
	if err != nil {
		t.Fatalf("重复 complete 失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("重复 complete rows = %d, 期望 0", rows)
	}

	rejected := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusRejected))
	rows, err = repo.CompleteIfPending(context.Background(), rejected.ID, owner.ID, updates)
	if err != nil {
		t.Fatalf("rejected complete 失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("rejected complete rows = %d, 期望 0", rows)
	}
}

func TestFileRepositoryCompleteIfPendingConcurrent(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	owner := createUser(t, conn, "concurrent-owner")
	file := mustCreateFile(t, conn, owner.ID)

	const goroutines = 20
	results := make(chan int64, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			rows, err := repo.CompleteIfPending(context.Background(), file.ID, owner.ID, map[string]any{
				"status":       models.FileStatusReady,
				"completed_at": time.Now(),
				"expires_at":   nil,
			})
			if err != nil {
				// 用 -1 把错误带出 goroutine，主线程统一失败。
				t.Errorf("并发 complete 失败: %v", err)
				results <- -1
				return
			}
			results <- rows
		}()
	}
	wg.Wait()
	close(results)

	var total int64
	var failures int
	for rows := range results {
		if rows < 0 {
			failures++
			continue
		}
		total += rows
	}
	if failures > 0 {
		t.Fatalf("%d 个 goroutine 返回错误", failures)
	}
	if total != 1 {
		t.Fatalf("并发 complete 共影响 %d 行, 期望恰好 1 行", total)
	}

	got, err := repo.FindByIDAndUser(context.Background(), file.ID, owner.ID)
	if err != nil {
		t.Fatalf("查询最终状态失败: %v", err)
	}
	if got.Status != models.FileStatusReady {
		t.Fatalf("最终 status = %q, 期望 ready", got.Status)
	}
}

func TestFileRepositoryDeleteIfUnused(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	owner := createUser(t, conn, "delete-owner")
	other := createUser(t, conn, "delete-other")

	t.Run("pending 未绑定可删", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID)

		rows, err := repo.DeleteIfUnused(context.Background(), file.ID, other.ID)
		if err != nil {
			t.Fatalf("他人删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("他人删除 rows = %d, 期望 0", rows)
		}

		rows, err = repo.DeleteIfUnused(context.Background(), file.ID, owner.ID)
		if err != nil {
			t.Fatalf("本人删除失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("本人删除 rows = %d, 期望 1", rows)
		}

		if _, err := repo.FindByIDAndUser(context.Background(), file.ID, owner.ID); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("删除后 err = %v, 期望 ErrNotFound", err)
		}
		row := mustFindFile(t, conn, file.ID)
		if row.Status != models.FileStatusDeleted {
			t.Fatalf("删除后 status = %q, 期望 deleted", row.Status)
		}
		if !row.DeletedAt.Valid {
			t.Fatal("删除后 deleted_at 仍为 NULL")
		}

		rows, err = repo.DeleteIfUnused(context.Background(), file.ID, owner.ID)
		if err != nil {
			t.Fatalf("重复删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("重复删除 rows = %d, 期望 0", rows)
		}
	})

	t.Run("已绑定不可删", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
		now := time.Now()
		if err := conn.Model(&models.File{}).Where("id = ?", file.ID).Update("attached_at", now).Error; err != nil {
			t.Fatalf("设置 attached_at 失败: %v", err)
		}

		rows, err := repo.DeleteIfUnused(context.Background(), file.ID, owner.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("已绑定删除 rows = %d, 期望 0", rows)
		}
		if got, err := repo.FindByIDAndUser(context.Background(), file.ID, owner.ID); err != nil || got.Status != models.FileStatusReady {
			t.Fatalf("已绑定文件不应被删除: file=%+v err=%v", got, err)
		}
	})

	for _, status := range []string{models.TranscodeStatusQueued, models.TranscodeStatusProcessing} {
		t.Run("转码中不可删 "+status, func(t *testing.T) {
			file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
			mustCreateTranscode(t, conn, file.ID, status)

			rows, err := repo.DeleteIfUnused(context.Background(), file.ID, owner.ID)
			if err != nil {
				t.Fatalf("删除失败: %v", err)
			}
			if rows != 0 {
				t.Fatalf("转码中删除 rows = %d, 期望 0", rows)
			}
			if _, err := repo.FindByIDAndUser(context.Background(), file.ID, owner.ID); err != nil {
				t.Fatalf("转码中文件不应被删除: %v", err)
			}
		})
	}

	t.Run("转码已结束可删", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusReady)

		rows, err := repo.DeleteIfUnused(context.Background(), file.ID, owner.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("转码结束删除 rows = %d, 期望 1", rows)
		}
	})

	// 3.7：只允许删除 pending / ready 两种正常状态。
	// rejected 是 janitor 标出的终态，用户删除入口不能把它再改一遍。
	t.Run("rejected 不可删", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusRejected))

		rows, err := repo.DeleteIfUnused(context.Background(), file.ID, owner.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("rejected 删除 rows = %d, 期望 0", rows)
		}
		if got, err := repo.FindByIDAndUser(context.Background(), file.ID, owner.ID); err != nil || got.Status != models.FileStatusRejected {
			t.Fatalf("rejected 文件不应被删除: file=%+v err=%v", got, err)
		}
	})
}

func TestFileRepositoryQuotaAndPendingCount(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	alice := createUser(t, conn, "quota-alice")
	bob := createUser(t, conn, "quota-bob")

	mustCreateFile(t, conn, alice.ID, withFileSize(100))
	mustCreateFile(t, conn, alice.ID, withFileSize(200))
	mustCreateFile(t, conn, alice.ID, withFileSize(300), withFileStatus(models.FileStatusReady))
	mustCreateFile(t, conn, alice.ID, withFileSize(400), withFileStatus(models.FileStatusRejected))
	deleted := mustCreateFile(t, conn, alice.ID, withFileSize(500), withFileStatus(models.FileStatusReady))
	attached := mustCreateFile(t, conn, alice.ID, withFileSize(600), withFileStatus(models.FileStatusReady))
	if err := conn.Model(&models.File{}).Where("id = ?", deleted.ID).Updates(map[string]any{
		"status":     models.FileStatusDeleted,
		"deleted_at": time.Now(),
	}).Error; err != nil {
		t.Fatalf("标记删除失败: %v", err)
	}
	if err := conn.Model(&models.File{}).Where("id = ?", attached.ID).Update("attached_at", time.Now()).Error; err != nil {
		t.Fatalf("设置 attached_at 失败: %v", err)
	}
	mustCreateFile(t, conn, bob.ID, withFileSize(700))

	got, err := repo.SumQuotaBytes(context.Background(), alice.ID)
	if err != nil {
		t.Fatalf("SumQuotaBytes 失败: %v", err)
	}
	// pending 100 + pending 200 + ready 300 + ready 600；rejected 与 deleted 不计。
	if got != 1200 {
		t.Fatalf("alice 配额 = %d, 期望 1200", got)
	}

	got, err = repo.SumQuotaBytes(context.Background(), bob.ID)
	if err != nil {
		t.Fatalf("SumQuotaBytes 失败: %v", err)
	}
	if got != 700 {
		t.Fatalf("bob 配额 = %d, 期望 700", got)
	}

	count, err := repo.CountPending(context.Background(), alice.ID)
	if err != nil {
		t.Fatalf("CountPending 失败: %v", err)
	}
	if count != 2 {
		t.Fatalf("alice pending 数 = %d, 期望 2", count)
	}

	count, err = repo.CountPending(context.Background(), bob.ID)
	if err != nil {
		t.Fatalf("CountPending 失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("bob pending 数 = %d, 期望 1", count)
	}
}

func TestFileRepositoryClaimExpiredPending(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	alice := createUser(t, conn, "claim-alice")
	bob := createUser(t, conn, "claim-bob")
	now := time.Now()

	old := mustCreateFile(t, conn, alice.ID, withFileExpiresAt(now.Add(-2*time.Minute)))
	recent := mustCreateFile(t, conn, alice.ID, withFileExpiresAt(now.Add(-1*time.Minute)))
	mustCreateFile(t, conn, alice.ID, withFileExpiresAt(now.Add(time.Hour)))
	mustCreateFile(t, conn, alice.ID, withFileExpiresAt(now.Add(-time.Minute)), withFileStatus(models.FileStatusReady))
	mustCreateFile(t, conn, alice.ID, withFileExpiresAt(now.Add(-time.Minute)), withFileStatus(models.FileStatusRejected))
	bobExpired := mustCreateFile(t, conn, bob.ID, withFileExpiresAt(now.Add(-time.Minute)))

	// 3.8：领取在同一个事务里完成查询与标记，返回的行已经不能再次领取。
	first, err := repo.ClaimExpiredPending(context.Background(), now, 2)
	if err != nil {
		t.Fatalf("ClaimExpiredPending 失败: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("limit=2 领取 %d 条, 期望 2 条: %+v", len(first), first)
	}
	if first[0].ID != old.ID || first[1].ID != recent.ID {
		t.Fatalf("领取顺序 = [%d %d], 期望 [%d %d]（按 expires_at,id）",
			first[0].ID, first[1].ID, old.ID, recent.ID)
	}
	for _, f := range first {
		row := mustFindFile(t, conn, f.ID)
		if row.Status != models.FileStatusRejected {
			t.Fatalf("文件 %d 领取后 status = %q, 期望 rejected", f.ID, row.Status)
		}
		if row.ExpiresAt != nil {
			t.Fatalf("文件 %d 领取后 expires_at = %v, 期望 NULL", f.ID, row.ExpiresAt)
		}
	}

	// 已标记的行不能再被任何实例领走。
	second, err := repo.ClaimExpiredPending(context.Background(), now, 10)
	if err != nil {
		t.Fatalf("第二次 ClaimExpiredPending 失败: %v", err)
	}
	if len(second) != 1 || second[0].ID != bobExpired.ID {
		t.Fatalf("第二次领取 = %+v, 期望只剩 bob 的 %d", second, bobExpired.ID)
	}

	third, err := repo.ClaimExpiredPending(context.Background(), now, 10)
	if err != nil {
		t.Fatalf("第三次 ClaimExpiredPending 失败: %v", err)
	}
	if len(third) != 0 {
		t.Fatalf("第三次领取 %d 条, 期望 0 条: %+v", len(third), third)
	}
}

// 3.8：两个实例同时领取，同一行只能被其中一个拿到。
func TestFileRepositoryClaimExpiredPendingConcurrent(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	alice := createUser(t, conn, "claim-concurrent-alice")
	expired := time.Now().Add(-time.Minute)

	const total = 20
	expected := map[uint]bool{}
	for i := 0; i < total; i++ {
		f := mustCreateFile(t, conn, alice.ID, withFileExpiresAt(expired))
		expected[f.ID] = true
	}

	claimed := map[uint]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for round := 0; round < total; round++ {
				files, err := repo.ClaimExpiredPending(context.Background(), time.Now(), 5)
				if err != nil {
					t.Errorf("ClaimExpiredPending: %v", err)
					return
				}
				if len(files) == 0 {
					return
				}
				mu.Lock()
				for _, f := range files {
					claimed[f.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(claimed) != total {
		t.Fatalf("领取到 %d 条, 期望 %d 条", len(claimed), total)
	}
	for id := range expected {
		if claimed[id] != 1 {
			t.Fatalf("文件 %d 被领取 %d 次, 期望 1 次", id, claimed[id])
		}
		row := mustFindFile(t, conn, id)
		if row.Status != models.FileStatusRejected {
			t.Fatalf("文件 %d status = %q, 期望 rejected", id, row.Status)
		}
	}
}

// 1 万条过期行下只取固定 batch：内存占用是 O(limit)，不是 O(表大小)。
func TestFileRepositoryClaimExpiredPendingTenThousand(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	alice := createUser(t, conn, "claim-10k-alice")
	expired := time.Now().Add(-time.Minute)

	const total = 10000
	files := make([]models.File, 0, total)
	for i := 0; i < total; i++ {
		n := fileKeySeq.Add(1)
		files = append(files, models.File{
			UserID:       alice.ID,
			Purpose:      models.FilePurposeAttachment,
			Status:       models.FileStatusPending,
			IncomingKey:  fmt.Sprintf("incoming/%d/%d", alice.ID, n),
			FinalBucket:  "blog-private",
			FinalKey:     fmt.Sprintf("files/%d/%d", alice.ID, n),
			OriginalName: "demo.mp4",
			ContentType:  "video/mp4",
			SizeBytes:    1024,
			ExpiresAt:    &expired,
		})
	}
	if err := conn.CreateInBatches(files, 500).Error; err != nil {
		t.Fatalf("批量造 1 万条失败: %v", err)
	}

	claimed, err := repo.ClaimExpiredPending(context.Background(), time.Now(), 100)
	if err != nil {
		t.Fatalf("ClaimExpiredPending 失败: %v", err)
	}
	if len(claimed) != 100 {
		t.Fatalf("领取 %d 条, 期望固定 batch 100 条", len(claimed))
	}
	// 同一 expires_at 下按 id 递增推进，避免每轮重复取同一批。
	for i := 1; i < len(claimed); i++ {
		if claimed[i].ID <= claimed[i-1].ID {
			t.Fatalf("第 %d 条 id=%d 未递增（前一条 %d）", i, claimed[i].ID, claimed[i-1].ID)
		}
	}
}

func TestFileRepositoryRejectIfPending(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	alice := createUser(t, conn, "reject-alice")
	expired := time.Now().Add(-time.Minute)
	pending := mustCreateFile(t, conn, alice.ID, withFileExpiresAt(expired))
	ready := mustCreateFile(t, conn, alice.ID, withFileExpiresAt(expired), withFileStatus(models.FileStatusReady))

	// pending 行：条件更新命中 1 行，status 变 rejected、expires_at 清空。
	rows, err := repo.RejectIfPending(context.Background(), pending.ID)
	if err != nil {
		t.Fatalf("RejectIfPending 失败: %v", err)
	}
	if rows != 1 {
		t.Fatalf("RejectIfPending 命中 %d 行, 期望 1 行", rows)
	}

	var got models.File
	if err := conn.First(&got, pending.ID).Error; err != nil {
		t.Fatalf("读取文件失败: %v", err)
	}
	if got.Status != models.FileStatusRejected {
		t.Fatalf("status = %q, 期望 rejected", got.Status)
	}
	if got.ExpiresAt != nil {
		t.Fatalf("expires_at = %v, 期望 NULL", got.ExpiresAt)
	}

	// 已 ready 的行不会被误改，返回 0 行。
	rows, err = repo.RejectIfPending(context.Background(), ready.ID)
	if err != nil {
		t.Fatalf("RejectIfPending(ready) 失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("RejectIfPending(ready) 命中 %d 行, 期望 0 行", rows)
	}
	got = models.File{}
	if err := conn.First(&got, ready.ID).Error; err != nil {
		t.Fatalf("读取文件失败: %v", err)
	}
	if got.Status != models.FileStatusReady {
		t.Fatalf("ready 行被改成 %q", got.Status)
	}
}

func TestFileRepositoryCreateOutbox(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	availableAt := time.Now().Add(-time.Second)
	outbox := &models.Outbox{
		Topic:        "video.transcode.jobs",
		PartitionKey: "42",
		Payload:      []byte(`{"job_id":1,"file_id":42,"attempt":1}`),
		AvailableAt:  availableAt,
	}
	if err := repo.CreateOutbox(context.Background(), outbox); err != nil {
		t.Fatalf("CreateOutbox 失败: %v", err)
	}
	if outbox.ID == 0 {
		t.Fatal("CreateOutbox 后没有回填 ID")
	}

	var got models.Outbox
	if err := conn.First(&got, outbox.ID).Error; err != nil {
		t.Fatalf("读取 outbox 失败: %v", err)
	}
	if got.Topic != "video.transcode.jobs" || got.PartitionKey != "42" {
		t.Fatalf("topic/key = %q/%q", got.Topic, got.PartitionKey)
	}
	if got.PublishedAt != nil {
		t.Fatalf("published_at = %v, 期望 NULL", got.PublishedAt)
	}
	if got.Attempts != 0 {
		t.Fatalf("attempts = %d, 期望 0", got.Attempts)
	}
	if diff := got.AvailableAt.Sub(availableAt); diff < -time.Second || diff > time.Second {
		t.Fatalf("available_at = %v, 期望接近 %v", got.AvailableAt, availableAt)
	}

	var payload map[string]any
	if err := json.Unmarshal(got.Payload, &payload); err != nil {
		t.Fatalf("payload 不是合法 JSON: %v (%s)", err, got.Payload)
	}
	if payload["file_id"] != float64(42) {
		t.Fatalf("payload.file_id = %v, 期望 42", payload["file_id"])
	}

	t.Run("WithTx 回滚后不落库", func(t *testing.T) {
		tx := conn.Begin()
		if tx.Error != nil {
			t.Fatalf("开启事务失败: %v", tx.Error)
		}
		txRepo := repo.WithTx(tx)
		if err := txRepo.CreateOutbox(context.Background(), &models.Outbox{
			Topic:        "video.transcode.jobs",
			PartitionKey: "rollback",
			Payload:      []byte(`{"job_id":2}`),
			AvailableAt:  time.Now(),
		}); err != nil {
			tx.Rollback()
			t.Fatalf("事务内 CreateOutbox 失败: %v", err)
		}
		if err := tx.Rollback().Error; err != nil {
			t.Fatalf("回滚失败: %v", err)
		}

		var count int64
		if err := conn.Model(&models.Outbox{}).Where("partition_key = ?", "rollback").Count(&count).Error; err != nil {
			t.Fatalf("统计 outbox 失败: %v", err)
		}
		if count != 0 {
			t.Fatalf("回滚后仍有 %d 条 outbox", count)
		}
	})
}

func videoUpdates() map[string]any {
	return map[string]any{
		"status":     models.FileStatusReady,
		"size_bytes": int64(2048),
		"expires_at": nil,
	}
}

func videoJob() *models.VideoTranscode {
	return &models.VideoTranscode{
		Status:      models.TranscodeStatusQueued,
		MaxAttempts: 3,
		NextRunAt:   time.Now(),
	}
}

func videoOutbox(fileID uint, payload []byte) *models.Outbox {
	return &models.Outbox{
		Topic:        "video.transcode.jobs",
		PartitionKey: fmt.Sprintf("%d", fileID),
		Payload:      payload,
		AvailableAt:  time.Now(),
	}
}

// TestFileRepositoryCompleteVideoIfPending 验证三张表在同一个事务里落库。
func TestFileRepositoryCompleteVideoIfPending(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)
	owner := createUser(t, conn, "video-owner")
	file := mustCreateFile(t, conn, owner.ID)

	job := videoJob()
	outbox := videoOutbox(file.ID, []byte(`{"file_id":1,"attempt":1}`))
	rows, err := repo.CompleteVideoIfPending(context.Background(), file.ID, owner.ID,
		videoUpdates(), job, outbox)
	if err != nil {
		t.Fatalf("CompleteVideoIfPending 失败: %v", err)
	}
	if rows != 1 {
		t.Fatalf("rows = %d，期望 1", rows)
	}
	if job.ID == 0 {
		t.Fatal("job.ID 未回填")
	}

	got := mustFindFile(t, conn, file.ID)
	if got.Status != models.FileStatusReady {
		t.Fatalf("files.status = %q，期望 ready", got.Status)
	}

	var jobRow models.VideoTranscode
	if err := conn.Where("file_id = ?", file.ID).First(&jobRow).Error; err != nil {
		t.Fatalf("读取转码工单失败: %v", err)
	}
	if jobRow.Status != models.TranscodeStatusQueued {
		t.Fatalf("工单 status = %q，期望 queued", jobRow.Status)
	}
	if jobRow.Attempts != 0 || jobRow.MaxAttempts != 3 {
		t.Fatalf("attempts/max = %d/%d，期望 0/3", jobRow.Attempts, jobRow.MaxAttempts)
	}

	var ob models.Outbox
	if err := conn.First(&ob, outbox.ID).Error; err != nil {
		t.Fatalf("读取 outbox 失败: %v", err)
	}
	if ob.PublishedAt != nil {
		t.Fatalf("published_at = %v，期望 NULL", ob.PublishedAt)
	}
	if ob.PartitionKey != fmt.Sprintf("%d", file.ID) {
		t.Fatalf("partition_key = %q", ob.PartitionKey)
	}
}

// TestFileRepositoryCompleteVideoRollback outbox 插入失败时 files 和工单都要回滚。
func TestFileRepositoryCompleteVideoRollback(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)
	owner := createUser(t, conn, "video-rollback")
	file := mustCreateFile(t, conn, owner.ID)

	// jsonb 列收到非法 JSON 会报错，用来注入事务失败。
	outbox := videoOutbox(file.ID, []byte(`not-json`))
	rows, err := repo.CompleteVideoIfPending(context.Background(), file.ID, owner.ID,
		videoUpdates(), videoJob(), outbox)
	if err == nil {
		t.Fatal("期望 outbox 插入失败")
	}
	if rows != 0 {
		t.Fatalf("rows = %d，期望 0", rows)
	}

	got := mustFindFile(t, conn, file.ID)
	if got.Status != models.FileStatusPending {
		t.Fatalf("files.status = %q，期望回滚为 pending", got.Status)
	}

	var jobCount int64
	if err := conn.Model(&models.VideoTranscode{}).Where("file_id = ?", file.ID).Count(&jobCount).Error; err != nil {
		t.Fatalf("统计工单失败: %v", err)
	}
	if jobCount != 0 {
		t.Fatalf("回滚后仍有 %d 条工单", jobCount)
	}

	var outboxCount int64
	if err := conn.Model(&models.Outbox{}).Where("partition_key = ?", fmt.Sprintf("%d", file.ID)).Count(&outboxCount).Error; err != nil {
		t.Fatalf("统计 outbox 失败: %v", err)
	}
	if outboxCount != 0 {
		t.Fatalf("回滚后仍有 %d 条 outbox", outboxCount)
	}
}

// TestFileRepositoryCompleteVideoRaceLost 状态已变时 0 行，不写工单和 outbox。
func TestFileRepositoryCompleteVideoRaceLost(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)
	owner := createUser(t, conn, "video-race")
	file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))

	rows, err := repo.CompleteVideoIfPending(context.Background(), file.ID, owner.ID,
		videoUpdates(), videoJob(), videoOutbox(file.ID, []byte(`{"file_id":1}`)))
	if err != nil {
		t.Fatalf("CompleteVideoIfPending 失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("rows = %d，期望 0", rows)
	}

	var jobCount, outboxCount int64
	if err := conn.Model(&models.VideoTranscode{}).Where("file_id = ?", file.ID).Count(&jobCount).Error; err != nil {
		t.Fatalf("统计工单失败: %v", err)
	}
	if err := conn.Model(&models.Outbox{}).Where("partition_key = ?", fmt.Sprintf("%d", file.ID)).Count(&outboxCount).Error; err != nil {
		t.Fatalf("统计 outbox 失败: %v", err)
	}
	if jobCount != 0 || outboxCount != 0 {
		t.Fatalf("0 行时不应写工单/outbox，实际 %d/%d", jobCount, outboxCount)
	}
}

// TestFileRepositoryFindTranscodeByFileID 验证按 file_id + user_id 单行查询与哨兵。
func TestFileRepositoryFindTranscodeByFileID(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)
	owner := createUser(t, conn, "transcode-reader")
	other := createUser(t, conn, "transcode-other")
	file := mustCreateFile(t, conn, owner.ID)
	mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusProcessing)

	job, err := repo.FindTranscodeByFileID(context.Background(), file.ID, owner.ID)
	if err != nil {
		t.Fatalf("查询工单失败: %v", err)
	}
	if job.FileID != file.ID || job.Status != models.TranscodeStatusProcessing {
		t.Fatalf("工单 = file_id %d status %q", job.FileID, job.Status)
	}

	// 工单存在，但调用者不是文件主人 → 同样 ErrNotFound，不泄露存在性。
	if _, err := repo.FindTranscodeByFileID(context.Background(), file.ID, other.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("他人查询错误 = %v，期望 ErrNotFound", err)
	}

	// 主人查询一个没有工单的文件 → ErrNotFound。
	if _, err := repo.FindTranscodeByFileID(context.Background(), file.ID+1000, owner.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("无工单错误 = %v，期望 ErrNotFound", err)
	}
}
