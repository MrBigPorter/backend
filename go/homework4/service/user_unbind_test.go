package service

// 本文件验收迭代 4 任务 4.3：解绑头像。
// 语义：DELETE /users/me/avatar 先清 users 两列与 files.attached_at（同一事务），
// 事务提交后 best-effort 软删文件记录并删除公共桶对象。
// 没有头像时幂等成功；对象删除失败不影响已经完成的解绑。

import (
	"context"
	"errors"
	"testing"

	"blog/models"
	"blog/repository"
)

// newUnbindEnv 在标准测试环境上换一个可记录删除调用的 store，
// 供解绑用例断言“确实删了哪个桶里的哪个 key”。
func newUnbindEnv(t *testing.T) (*authTestEnv, *fakeStore) {
	t.Helper()

	env := newTestAuthService(t)
	store := &fakeStore{}
	env.userSvc = NewUserService(
		repository.NewUserRepository(env.db),
		repository.NewFileRepository(env.db),
		store,
		testAvatarBucket,
		testAvatarBaseURL,
	)
	return env, store
}

func TestDeleteAvatarService(t *testing.T) {
	env, store := newUnbindEnv(t)
	alice := registerTestUser(t, env, "alice")
	ctx := context.Background()

	t.Run("有头像解绑成功并清理文件与对象", func(t *testing.T) {
		file := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, alice.ID, file.ID); err != nil {
			t.Fatalf("准备头像失败: %v", err)
		}
		store.deleteCalls = nil

		got, err := env.userSvc.DeleteAvatar(ctx, alice.ID)
		if err != nil {
			t.Fatalf("解绑失败: %v", err)
		}
		if got == nil {
			t.Fatal("成功时不应返回 nil")
		}
		if got.AvatarURL != nil {
			t.Fatalf("响应里仍有头像: %q", *got.AvatarURL)
		}

		user := mustReadUser(t, env.db, alice.ID)
		if user.AvatarFileID != nil || user.AvatarURL != nil {
			t.Fatalf("users 两列未清空: avatar_file_id=%v avatar_url=%v", user.AvatarFileID, user.AvatarURL)
		}

		stored := mustReadFileRow(t, env.db, file.ID)
		if !stored.DeletedAt.Valid || stored.Status != models.FileStatusDeleted {
			t.Fatalf("文件未软删: status=%s deleted_at=%v", stored.Status, stored.DeletedAt)
		}
		if stored.AttachedAt != nil {
			t.Fatal("解绑后文件的 attached_at 应被清空")
		}

		if len(store.deleteCalls) != 1 {
			t.Fatalf("对象删除调用 %d 次，期望 1 次: %+v", len(store.deleteCalls), store.deleteCalls)
		}
		call := store.deleteCalls[0]
		if call.bucket != testAvatarBucket || call.key != file.FinalKey {
			t.Fatalf("删除对象 = %s/%s，期望 %s/%s", call.bucket, call.key, testAvatarBucket, file.FinalKey)
		}
	})

	t.Run("没有头像幂等成功且不碰对象存储", func(t *testing.T) {
		bob := registerTestUser(t, env, "bob")
		store.deleteCalls = nil

		for i := 0; i < 2; i++ {
			got, err := env.userSvc.DeleteAvatar(ctx, bob.ID)
			if err != nil {
				t.Fatalf("第 %d 次解绑失败: %v", i+1, err)
			}
			if got == nil || got.AvatarURL != nil {
				t.Fatalf("第 %d 次响应不对: %+v", i+1, got)
			}
		}
		if len(store.deleteCalls) != 0 {
			t.Fatalf("没有头像时不应删除对象: %+v", store.deleteCalls)
		}
	})

	t.Run("对象删除失败不影响解绑结果", func(t *testing.T) {
		carol := registerTestUser(t, env, "carol")
		file := mustCreateAvatarFile(t, env.db, carol.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, carol.ID, file.ID); err != nil {
			t.Fatalf("准备头像失败: %v", err)
		}

		store.deleteErr = errors.New("r2 down")
		t.Cleanup(func() { store.deleteErr = nil })

		got, err := env.userSvc.DeleteAvatar(ctx, carol.ID)
		if err != nil {
			t.Fatalf("对象删除失败不应让解绑失败: %v", err)
		}
		if got == nil || got.AvatarURL != nil {
			t.Fatalf("响应不对: %+v", got)
		}
		if user := mustReadUser(t, env.db, carol.ID); user.AvatarFileID != nil {
			t.Fatal("users 两列应已清空")
		}
		if stored := mustReadFileRow(t, env.db, file.ID); !stored.DeletedAt.Valid {
			t.Fatal("文件记录应已软删")
		}
	})

	t.Run("文件记录已丢失仍算解绑成功", func(t *testing.T) {
		dave := registerTestUser(t, env, "dave")
		file := mustCreateAvatarFile(t, env.db, dave.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, dave.ID, file.ID); err != nil {
			t.Fatalf("准备头像失败: %v", err)
		}
		// 模拟文件行被别处硬删：解绑时 FindByIDAndUser 查不到，
		// 不能因此把用户已经清空的头像改回错误响应。
		if err := env.db.Unscoped().Delete(&models.File{}, file.ID).Error; err != nil {
			t.Fatalf("硬删文件失败: %v", err)
		}

		got, err := env.userSvc.DeleteAvatar(ctx, dave.ID)
		if err != nil {
			t.Fatalf("文件已丢失时解绑应成功: %v", err)
		}
		if got == nil || got.AvatarURL != nil {
			t.Fatalf("响应不对: %+v", got)
		}
		if user := mustReadUser(t, env.db, dave.ID); user.AvatarFileID != nil {
			t.Fatal("users 两列应已清空")
		}
	})

	t.Run("用户不存在返回 ErrNotFound", func(t *testing.T) {
		got, err := env.userSvc.DeleteAvatar(ctx, 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v，期望 ErrNotFound", err)
		}
		if got != nil {
			t.Fatalf("失败时不应返回资料: %+v", got)
		}
	})
}
