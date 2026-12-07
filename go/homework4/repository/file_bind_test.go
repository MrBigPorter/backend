package repository_test

import (
	"context"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

// 本文件是头像绑定的验收测试，实现需要提供：
//
//	AttachAvatar(ctx context.Context, fileID, userID uint) (int64, error)
//	DetachAvatar(ctx context.Context, fileID, userID uint) (int64, error)
//
// 约定：
//   - AttachAvatar 只更新本人、purpose=avatar、status=ready、未删除的行；
//     返回 1 表示绑定（重复绑定也算成功），0 表示不满足条件。
//   - DetachAvatar 清空 attached_at；返回 1 表示确实解绑，0 表示本来就没绑定或不是本人的。

func withFilePurpose(purpose string) fileOption {
	return func(f *models.File) { f.Purpose = purpose }
}

func TestFileRepositoryAttachAvatar(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	owner := createUser(t, conn, "bind-avatar-owner")
	other := createUser(t, conn, "bind-avatar-other")

	newAvatar := func(status string) *models.File {
		return mustCreateFile(t, conn, owner.ID,
			withFilePurpose(models.FilePurposeAvatar),
			withFileStatus(status))
	}

	t.Run("绑定成功", func(t *testing.T) {
		file := newAvatar(models.FileStatusReady)

		rows, err := repo.AttachAvatar(context.Background(), file.ID, owner.ID)
		if err != nil {
			t.Fatalf("绑定失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("rows = %d, 期望 1", rows)
		}
		if got := mustFindFile(t, conn, file.ID); got.AttachedAt == nil {
			t.Fatal("attached_at 仍为 NULL")
		}
	})

	t.Run("重复绑定幂等", func(t *testing.T) {
		file := newAvatar(models.FileStatusReady)

		for i := 0; i < 2; i++ {
			rows, err := repo.AttachAvatar(context.Background(), file.ID, owner.ID)
			if err != nil || rows != 1 {
				t.Fatalf("第 %d 次绑定 rows=%d err=%v, 期望 1/nil", i+1, rows, err)
			}
		}
	})

	t.Run("非本人不能绑定", func(t *testing.T) {
		file := newAvatar(models.FileStatusReady)

		rows, err := repo.AttachAvatar(context.Background(), file.ID, other.ID)
		if err != nil || rows != 0 {
			t.Fatalf("rows=%d err=%v, 期望 0/nil", rows, err)
		}
	})

	t.Run("非头像不能绑定", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID, withFileStatus(models.FileStatusReady))

		rows, err := repo.AttachAvatar(context.Background(), file.ID, owner.ID)
		if err != nil || rows != 0 {
			t.Fatalf("rows=%d err=%v, 期望 0/nil", rows, err)
		}
	})

	t.Run("未 ready 不能绑定", func(t *testing.T) {
		file := newAvatar(models.FileStatusPending)

		rows, err := repo.AttachAvatar(context.Background(), file.ID, owner.ID)
		if err != nil || rows != 0 {
			t.Fatalf("rows=%d err=%v, 期望 0/nil", rows, err)
		}
	})

	t.Run("已删除不能绑定", func(t *testing.T) {
		file := newAvatar(models.FileStatusReady)
		if err := repo.DeleteFile(context.Background(), file.ID, owner.ID); err != nil {
			t.Fatalf("准备已删除文件失败: %v", err)
		}

		rows, err := repo.AttachAvatar(context.Background(), file.ID, owner.ID)
		if err != nil || rows != 0 {
			t.Fatalf("rows=%d err=%v, 期望 0/nil", rows, err)
		}
	})
}

func TestFileRepositoryDetachAvatar(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)

	owner := createUser(t, conn, "detach-avatar-owner")
	other := createUser(t, conn, "detach-avatar-other")

	newBoundAvatar := func() *models.File {
		file := mustCreateFile(t, conn, owner.ID,
			withFilePurpose(models.FilePurposeAvatar),
			withFileStatus(models.FileStatusReady))
		if rows, err := repo.AttachAvatar(context.Background(), file.ID, owner.ID); err != nil || rows != 1 {
			t.Fatalf("准备绑定失败: rows=%d err=%v", rows, err)
		}
		return file
	}

	t.Run("解绑成功", func(t *testing.T) {
		file := newBoundAvatar()

		rows, err := repo.DetachAvatar(context.Background(), file.ID, owner.ID)
		if err != nil {
			t.Fatalf("解绑失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("rows = %d, 期望 1", rows)
		}
		if got := mustFindFile(t, conn, file.ID); got.AttachedAt != nil {
			t.Fatal("解绑后 attached_at 应为 NULL")
		}
	})

	t.Run("解绑未绑定返回 0 行", func(t *testing.T) {
		file := mustCreateFile(t, conn, owner.ID,
			withFilePurpose(models.FilePurposeAvatar),
			withFileStatus(models.FileStatusReady))

		rows, err := repo.DetachAvatar(context.Background(), file.ID, owner.ID)
		if err != nil || rows != 0 {
			t.Fatalf("rows=%d err=%v, 期望 0/nil", rows, err)
		}
	})

	t.Run("他人不能解绑", func(t *testing.T) {
		file := newBoundAvatar()

		rows, err := repo.DetachAvatar(context.Background(), file.ID, other.ID)
		if err != nil || rows != 0 {
			t.Fatalf("rows=%d err=%v, 期望 0/nil", rows, err)
		}
		if got := mustFindFileInDB(t, conn, file.ID); got.AttachedAt == nil {
			t.Fatal("他人解绑不应清空 attached_at")
		}
	})

	t.Run("解绑后可以删除", func(t *testing.T) {
		file := newBoundAvatar()

		if err := repo.DeleteFile(context.Background(), file.ID, owner.ID); err == nil {
			t.Fatal("绑定期间删除应失败")
		}
		if _, err := repo.DetachAvatar(context.Background(), file.ID, owner.ID); err != nil {
			t.Fatalf("解绑失败: %v", err)
		}
		if err := repo.DeleteFile(context.Background(), file.ID, owner.ID); err != nil {
			t.Fatalf("解绑后删除失败: %v", err)
		}
	})
}

// mustFindFileInDB 与 mustFindFile 相同，单独命名让测试意图更清楚。
func mustFindFileInDB(t *testing.T, conn *gorm.DB, id uint) *models.File {
	t.Helper()
	return mustFindFile(t, conn, id)
}
