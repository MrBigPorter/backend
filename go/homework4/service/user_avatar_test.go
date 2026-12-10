package service

// 本文件验收迭代 4 任务 4.1：用户层的头像绑定。
// 绑定入口在 service/user.go，签名约定：
//
//	func (s *AuthService) BindAvatar(ctx context.Context, userID, fileID uint) (*ProfileResult, error)
//
// 校验规则：文件必须属于本人、purpose=avatar、status=ready、未删除；
// 他人文件或不存在按 repository.ErrNotFound（handler 映射 404），
// 用途不对或状态不对按 ErrAvatarFileInvalid（handler 映射 400/40001）。
// 成功时返回八字段资料，users 两列与 files.attached_at 同事务写入。

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

// testAvatarBaseURL 是拼 avatar_url 的公开桶前缀，测试里显式固定。
const testAvatarBaseURL = "https://cdn.example.com"

// testAvatarBucket 是头像最终对象所在桶，必须和 mustCreateAvatarFile 写的 FinalBucket 一致。
const testAvatarBucket = "blog-public"

// avatarFileSeq 保证同一个测试库里的 incoming_key/final_key 唯一。
var avatarFileSeq atomic.Uint64

// mustCreateAvatarFile 直接写 files 表造一个头像文件；
// mutate 用来覆盖 purpose/status 等字段。
func mustCreateAvatarFile(t *testing.T, conn *gorm.DB, userID uint, mutate func(*models.File)) *models.File {
	t.Helper()

	n := avatarFileSeq.Add(1)
	file := &models.File{
		UserID:       userID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusReady,
		IncomingKey:  fmt.Sprintf("incoming/%d/%d", userID, n),
		FinalBucket:  "blog-public",
		FinalKey:     fmt.Sprintf("avatars/%d/%d.png", userID, n),
		OriginalName: "avatar.png",
		ContentType:  "image/png",
		SizeBytes:    1024,
	}
	if mutate != nil {
		mutate(file)
	}
	if err := conn.Create(file).Error; err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	return file
}

// mustReadFileRow 按 ID 读文件行；已软删的文件用 Unscoped 才看得到。
func mustReadFileRow(t *testing.T, conn *gorm.DB, id uint) *models.File {
	t.Helper()

	var file models.File
	if err := conn.Unscoped().First(&file, "id = ?", id).Error; err != nil {
		t.Fatalf("读取文件 %d 失败: %v", id, err)
	}
	return &file
}

// assertAvatarUnchanged 断言用户头像两列与给定值一致。
func assertAvatarUnchanged(t *testing.T, conn *gorm.DB, userID uint, wantFileID *uint, wantURL *string) {
	t.Helper()

	user := mustReadUser(t, conn, userID)
	switch {
	case wantFileID == nil:
		if user.AvatarFileID != nil {
			t.Fatalf("avatar_file_id = %v，期望 NULL", *user.AvatarFileID)
		}
	case user.AvatarFileID == nil:
		t.Fatalf("avatar_file_id = NULL，期望 %d", *wantFileID)
	case *user.AvatarFileID != *wantFileID:
		t.Fatalf("avatar_file_id = %d，期望 %d", *user.AvatarFileID, *wantFileID)
	}
	switch {
	case wantURL == nil:
		if user.AvatarURL != nil {
			t.Fatalf("avatar_url = %q，期望 NULL", *user.AvatarURL)
		}
	case user.AvatarURL == nil:
		t.Fatalf("avatar_url = NULL，期望 %q", *wantURL)
	case *user.AvatarURL != *wantURL:
		t.Fatalf("avatar_url = %q，期望 %q", *user.AvatarURL, *wantURL)
	}
}

func TestBindAvatarService(t *testing.T) {
	env := newTestAuthService(t)
	alice := registerTestUser(t, env, "alice")
	bob := registerTestUser(t, env, "bob")
	ctx := context.Background()

	t.Run("本人 ready 头像绑定成功并返回八字段", func(t *testing.T) {
		file := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		wantURL := testAvatarBaseURL + "/" + file.FinalKey

		got, err := env.userSvc.BindAvatar(ctx, alice.ID, file.ID)
		if err != nil {
			t.Fatalf("绑定失败: %v", err)
		}
		if got == nil {
			t.Fatal("成功时不应返回 nil")
		}
		if got.ID != alice.ID || got.Username != "alice" || got.Email != "alice@example.com" {
			t.Fatalf("资料字段不对: %+v", got)
		}
		if got.AvatarURL == nil || *got.AvatarURL != wantURL {
			t.Fatalf("avatar_url = %v，期望 %q", got.AvatarURL, wantURL)
		}

		assertAvatarUnchanged(t, env.db, alice.ID, &file.ID, &wantURL)

		stored := mustReadFileRow(t, env.db, file.ID)
		if stored.AttachedAt == nil {
			t.Fatal("绑定成功后 files.attached_at 应为非空")
		}
	})

	t.Run("重复绑定同一文件幂等", func(t *testing.T) {
		file := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		wantURL := testAvatarBaseURL + "/" + file.FinalKey

		for i := 0; i < 2; i++ {
			got, err := env.userSvc.BindAvatar(ctx, alice.ID, file.ID)
			if err != nil {
				t.Fatalf("第 %d 次绑定失败: %v", i+1, err)
			}
			if got.AvatarURL == nil || *got.AvatarURL != wantURL {
				t.Fatalf("第 %d 次 avatar_url = %v，期望 %q", i+1, got.AvatarURL, wantURL)
			}
		}

		assertAvatarUnchanged(t, env.db, alice.ID, &file.ID, &wantURL)
		if stored := mustReadFileRow(t, env.db, file.ID); stored.AttachedAt == nil {
			t.Fatal("重复绑定后 attached_at 仍应为非空")
		}
	})

	t.Run("非法文件全部拒绝且不改库", func(t *testing.T) {
		// 先让 alice 有一个合法头像，失败路径不能把它弄丢。
		bound := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		boundURL := testAvatarBaseURL + "/" + bound.FinalKey
		if _, err := env.userSvc.BindAvatar(ctx, alice.ID, bound.ID); err != nil {
			t.Fatalf("准备合法头像失败: %v", err)
		}

		bobFile := mustCreateAvatarFile(t, env.db, bob.ID, nil)
		attachment := mustCreateAvatarFile(t, env.db, alice.ID, func(f *models.File) {
			f.Purpose = models.FilePurposeAttachment
		})
		pending := mustCreateAvatarFile(t, env.db, alice.ID, func(f *models.File) {
			f.Status = models.FileStatusPending
		})
		rejected := mustCreateAvatarFile(t, env.db, alice.ID, func(f *models.File) {
			f.Status = models.FileStatusRejected
		})
		deleted := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		if err := env.db.Delete(deleted).Error; err != nil {
			t.Fatalf("软删除文件失败: %v", err)
		}

		cases := []struct {
			name     string
			fileID   uint
			want     error
			rowExist bool // 软删或不存在时读不到行，跳过 attached_at 断言
		}{
			{"他人文件", bobFile.ID, repository.ErrNotFound, true},
			{"attachment", attachment.ID, ErrAvatarFileInvalid, true},
			{"pending", pending.ID, ErrAvatarFileInvalid, true},
			{"rejected", rejected.ID, ErrAvatarFileInvalid, true},
			// 软删文件的 deleted_at 非空，按“不存在”处理（404）；规范允许 404 或 400。
			{"已软删", deleted.ID, repository.ErrNotFound, false},
			{"不存在", 999999, repository.ErrNotFound, false},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := env.userSvc.BindAvatar(ctx, alice.ID, tc.fileID)
				if !errors.Is(err, tc.want) {
					t.Fatalf("err = %v，期望 %v", err, tc.want)
				}
				if got != nil {
					t.Fatalf("失败时不应返回资料: %+v", got)
				}

				// 原来的合法头像必须原封不动。
				assertAvatarUnchanged(t, env.db, alice.ID, &bound.ID, &boundURL)
				if !tc.rowExist {
					return
				}
				if stored := mustReadFileRow(t, env.db, tc.fileID); stored.AttachedAt != nil {
					t.Fatalf("失败路径不应标记文件 %d 为已使用", tc.fileID)
				}
			})
		}
	})

	t.Run("换头像后旧文件的 attached_at 被清空", func(t *testing.T) {
		first := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, alice.ID, first.ID); err != nil {
			t.Fatalf("绑定第一个头像失败: %v", err)
		}

		second := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		secondURL := testAvatarBaseURL + "/" + second.FinalKey
		if _, err := env.userSvc.BindAvatar(ctx, alice.ID, second.ID); err != nil {
			t.Fatalf("换头像失败: %v", err)
		}

		assertAvatarUnchanged(t, env.db, alice.ID, &second.ID, &secondURL)
		if stored := mustReadFileRow(t, env.db, first.ID); stored.AttachedAt != nil {
			t.Fatal("旧文件的 attached_at 应被清空")
		}
		if stored := mustReadFileRow(t, env.db, second.ID); stored.AttachedAt == nil {
			t.Fatal("新文件的 attached_at 应为非空")
		}
	})
}
