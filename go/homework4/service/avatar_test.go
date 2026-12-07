package service

import (
	"context"
	"errors"
	"testing"

	"blog/models"
	"blog/repository"
)

// 第 6 组（6.4）头像绑定契约（测试先写）
//
// service.FileService 需要：
//   BindAvatar(ctx, userID, fileID uint) (string, error)
//   UnbindAvatar(ctx, userID, fileID uint) error
//
// 规则：
//   - 文件不存在/非本人 → repository.ErrNotFound
//   - purpose 不是 avatar 或 status 不是 ready → ErrInvalidStatus
//   - 绑定成功返回公开 URL（PublicBaseURL + "/" + FinalKey）
//   - 重复绑定、解绑未绑定都幂等
//   - repository 新增：
//       AttachAvatar(ctx, fileID, userID uint) (int64, error)
//       DetachAvatar(ctx, fileID, userID uint) (int64, error)

func seedAvatar(t *testing.T, repo *fakeFileRepo, userID uint, status string) *models.File {
	t.Helper()
	file := models.File{
		ID:          42,
		UserID:      userID,
		Purpose:     models.FilePurposeAvatar,
		Status:      status,
		FinalBucket: "public",
		FinalKey:    "avatars/7/42",
	}
	repo.seed(file)
	return &file
}

func TestFileServiceBindAvatar(t *testing.T) {
	t.Run("绑定成功返回公开 URL", func(t *testing.T) {
		repo := newFakeFileRepo()
		seedAvatar(t, repo, 7, models.FileStatusReady)
		repo.attachRows = 1
		opts := testFileOptions()
		opts.PublicBaseURL = "https://cdn.example.com"
		svc := newFileService(repo, &fakeStore{}, opts)

		url, err := svc.BindAvatar(context.Background(), 7, 42)
		if err != nil {
			t.Fatalf("BindAvatar() 失败: %v", err)
		}
		if url != "https://cdn.example.com/avatars/7/42" {
			t.Fatalf("url = %q", url)
		}
		if repo.attachCalls != 1 {
			t.Fatalf("AttachAvatar 调用 %d 次，期望 1", repo.attachCalls)
		}
	})

	t.Run("重复绑定幂等", func(t *testing.T) {
		repo := newFakeFileRepo()
		seedAvatar(t, repo, 7, models.FileStatusReady)
		repo.attachRows = 1
		opts := testFileOptions()
		opts.PublicBaseURL = "https://cdn.example.com"
		svc := newFileService(repo, &fakeStore{}, opts)

		for i := 0; i < 2; i++ {
			if _, err := svc.BindAvatar(context.Background(), 7, 42); err != nil {
				t.Fatalf("第 %d 次绑定失败: %v", i+1, err)
			}
		}
	})

	t.Run("文件不存在或非本人", func(t *testing.T) {
		repo := newFakeFileRepo()
		seedAvatar(t, repo, 7, models.FileStatusReady)
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		_, err := svc.BindAvatar(context.Background(), 8, 42)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
		if repo.attachCalls != 0 {
			t.Fatalf("不应调用 AttachAvatar，实际 %d 次", repo.attachCalls)
		}
	})

	t.Run("非头像文件拒绝", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.seed(models.File{
			ID: 42, UserID: 7, Purpose: models.FilePurposeAttachment,
			Status: models.FileStatusReady, FinalKey: "files/7/42",
		})
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		_, err := svc.BindAvatar(context.Background(), 7, 42)
		if !errors.Is(err, ErrInvalidStatus) {
			t.Fatalf("err = %v, 期望 ErrInvalidStatus", err)
		}
		if repo.attachCalls != 0 {
			t.Fatalf("不应调用 AttachAvatar，实际 %d 次", repo.attachCalls)
		}
	})

	t.Run("未 ready 拒绝", func(t *testing.T) {
		repo := newFakeFileRepo()
		seedAvatar(t, repo, 7, models.FileStatusPending)
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		_, err := svc.BindAvatar(context.Background(), 7, 42)
		if !errors.Is(err, ErrInvalidStatus) {
			t.Fatalf("err = %v, 期望 ErrInvalidStatus", err)
		}
	})

	t.Run("条件更新 0 行返回 ErrInvalidStatus", func(t *testing.T) {
		repo := newFakeFileRepo()
		seedAvatar(t, repo, 7, models.FileStatusReady)
		repo.attachRows = 0
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		_, err := svc.BindAvatar(context.Background(), 7, 42)
		if !errors.Is(err, ErrInvalidStatus) {
			t.Fatalf("err = %v, 期望 ErrInvalidStatus", err)
		}
	})
}

func TestFileServiceUnbindAvatar(t *testing.T) {
	t.Run("解绑成功", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.detachRows = 1
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		if err := svc.UnbindAvatar(context.Background(), 7, 42); err != nil {
			t.Fatalf("UnbindAvatar() 失败: %v", err)
		}
		if repo.detachCalls != 1 {
			t.Fatalf("DetachAvatar 调用 %d 次，期望 1", repo.detachCalls)
		}
	})

	t.Run("未绑定也幂等成功", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.detachRows = 0
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		if err := svc.UnbindAvatar(context.Background(), 7, 42); err != nil {
			t.Fatalf("未绑定解绑失败: %v", err)
		}
	})

	t.Run("数据库错误上抛", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.detachErr = errors.New("db down")
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		if err := svc.UnbindAvatar(context.Background(), 7, 42); err == nil {
			t.Fatal("期望返回错误")
		}
	})
}
