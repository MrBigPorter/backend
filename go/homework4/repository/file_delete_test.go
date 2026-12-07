package repository_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

// 本文件是 DeleteFile 的验收测试，实现需要提供：
//
//	// repository/errors.go
//	var ErrFileInUse = errors.New(...)
//
//	// FileRepository
//	DeleteFile(ctx context.Context, id, userID uint) error
//
// 约定：
//   - nil：删除成功；文件已删除时再删也返回 nil（幂等）
//   - ErrNotFound：不存在、非本人
//   - ErrFileInUse：attached_at 非空，或存在 queued/processing 转码
//   - 一个事务里：软删 files + 硬删 video_transcodes

func countTranscodes(t *testing.T, conn *gorm.DB, fileID uint) int64 {
	t.Helper()
	var n int64
	if err := conn.Model(&models.VideoTranscode{}).Where("file_id = ?", fileID).Count(&n).Error; err != nil {
		t.Fatalf("统计转码行失败: %v", err)
	}
	return n
}

func TestFileRepositoryDeleteFile(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	owner := createUser(t, conn, "delete-file-owner")
	other := createUser(t, conn, "delete-file-other")

	t.Run("成功删除附件", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))

		if err := repo.DeleteFile(context.Background(), file.ID, owner.ID); err != nil {
			t.Fatalf("删除失败: %v", err)
		}

		row := mustFindFile(t, conn, file.ID)
		if row.Status != models.FileStatusDeleted {
			t.Fatalf("status = %q, 期望 deleted", row.Status)
		}
		if !row.DeletedAt.Valid {
			t.Fatal("deleted_at 仍为 NULL")
		}
	})

	t.Run("成功删除视频并清转码行", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusReady)

		if err := repo.DeleteFile(context.Background(), file.ID, owner.ID); err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if n := countTranscodes(t, conn, file.ID); n != 0 {
			t.Fatalf("转码行 = %d, 期望 0", n)
		}
	})

	t.Run("他人删除返回 ErrNotFound", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))

		err := repo.DeleteFile(context.Background(), file.ID, other.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
		if row := mustFindFile(t, conn, file.ID); row.DeletedAt.Valid {
			t.Fatal("他人删除不应改动文件")
		}
	})

	t.Run("不存在返回 ErrNotFound", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
		if err := conn.Unscoped().Delete(&models.File{}, file.ID).Error; err != nil {
			t.Fatalf("硬删准备数据失败: %v", err)
		}

		err := repo.DeleteFile(context.Background(), file.ID, owner.ID)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("已绑定返回 ErrFileInUse", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
		if err := conn.Model(&models.File{}).Where("id = ?", file.ID).
			Update("attached_at", time.Now()).Error; err != nil {
			t.Fatalf("设置 attached_at 失败: %v", err)
		}

		err := repo.DeleteFile(context.Background(), file.ID, owner.ID)
		if !errors.Is(err, repository.ErrFileInUse) {
			t.Fatalf("err = %v, 期望 ErrFileInUse", err)
		}
		if row := mustFindFile(t, conn, file.ID); row.DeletedAt.Valid {
			t.Fatal("已绑定文件不应被删除")
		}
	})

	for _, status := range []string{models.TranscodeStatusQueued, models.TranscodeStatusProcessing} {
		t.Run("转码中返回 ErrFileInUse "+status, func(t *testing.T) {
			file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
			mustCreateTranscode(t, conn, file.ID, status)

			err := repo.DeleteFile(context.Background(), file.ID, owner.ID)
			if !errors.Is(err, repository.ErrFileInUse) {
				t.Fatalf("err = %v, 期望 ErrFileInUse", err)
			}
			if row := mustFindFile(t, conn, file.ID); row.DeletedAt.Valid {
				t.Fatal("转码中文件不应被删除")
			}
			if n := countTranscodes(t, conn, file.ID); n != 1 {
				t.Fatalf("转码行 = %d, 期望保留 1 行", n)
			}
		})
	}

	t.Run("重复删除幂等", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))

		if err := repo.DeleteFile(context.Background(), file.ID, owner.ID); err != nil {
			t.Fatalf("第一次删除失败: %v", err)
		}
		if err := repo.DeleteFile(context.Background(), file.ID, owner.ID); err != nil {
			t.Fatalf("重复删除 err = %v, 期望 nil", err)
		}
	})

	t.Run("并发删除只删一次", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusReady)

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = repo.DeleteFile(context.Background(), file.ID, owner.ID)
			}(i)
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("并发删除 %d err = %v, 期望 nil", i, err)
			}
		}
		if n := countTranscodes(t, conn, file.ID); n != 0 {
			t.Fatalf("转码行 = %d, 期望 0", n)
		}
	})
}
