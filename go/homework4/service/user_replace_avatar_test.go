package service

// 本文件验收迭代 4 任务 4.5：换头像后清理旧头像。
// 语义：BindAvatar / UpdateProfile 换到新文件后，旧文件的 attached_at 已由事务清空，
// 服务层再 best-effort 软删旧文件记录并删除公共桶对象；失败只 warn（日志带 file_id），
// 不影响本次换头像的结果。重新绑定同一个文件不算换头像，不能把自己删掉。

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"blog/models"
	"blog/repository"
)

// newReplaceEnv 在标准测试环境上换一个可记录删除调用的 store，并接一个
// 把 warn 日志写进 buffer 的 logger，供断言“清理失败确实告了警”。
func newReplaceEnv(t *testing.T) (*authTestEnv, *fakeStore, *bytes.Buffer) {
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
	buf := &bytes.Buffer{}
	env.userSvc.WithLogger(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{
		Level: slog.LevelWarn,
	})))
	return env, store, buf
}

func TestReplaceAvatarService(t *testing.T) {
	env, store, logBuf := newReplaceEnv(t)
	ctx := context.Background()

	t.Run("换头像后旧文件与旧对象被清理", func(t *testing.T) {
		alice := registerTestUser(t, env, "alice")
		oldFile := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, alice.ID, oldFile.ID); err != nil {
			t.Fatalf("准备旧头像失败: %v", err)
		}
		store.deleteCalls = nil

		newFile := mustCreateAvatarFile(t, env.db, alice.ID, nil)
		got, err := env.userSvc.BindAvatar(ctx, alice.ID, newFile.ID)
		if err != nil {
			t.Fatalf("换头像失败: %v", err)
		}
		wantURL := testAvatarBaseURL + "/" + newFile.FinalKey
		if got == nil || got.AvatarURL == nil || *got.AvatarURL != wantURL {
			t.Fatalf("换头像后资料不对: %+v", got)
		}
		assertAvatarUnchanged(t, env.db, alice.ID, &newFile.ID, &wantURL)

		oldRow := mustReadFileRow(t, env.db, oldFile.ID)
		if !oldRow.DeletedAt.Valid || oldRow.Status != models.FileStatusDeleted {
			t.Fatalf("旧文件未软删: status=%s deleted_at=%v", oldRow.Status, oldRow.DeletedAt)
		}
		if oldRow.AttachedAt != nil {
			t.Fatal("旧文件的 attached_at 应被清空")
		}
		if len(store.deleteCalls) != 1 {
			t.Fatalf("对象删除调用 %d 次，期望 1 次: %+v", len(store.deleteCalls), store.deleteCalls)
		}
		call := store.deleteCalls[0]
		if call.bucket != testAvatarBucket || call.key != oldFile.FinalKey {
			t.Fatalf("删除对象 = %s/%s，期望 %s/%s", call.bucket, call.key, testAvatarBucket, oldFile.FinalKey)
		}
	})

	t.Run("重复绑定同一文件不删除自己", func(t *testing.T) {
		bob := registerTestUser(t, env, "bob")
		file := mustCreateAvatarFile(t, env.db, bob.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, bob.ID, file.ID); err != nil {
			t.Fatalf("首次绑定失败: %v", err)
		}
		store.deleteCalls = nil

		if _, err := env.userSvc.BindAvatar(ctx, bob.ID, file.ID); err != nil {
			t.Fatalf("重复绑定失败: %v", err)
		}
		row := mustReadFileRow(t, env.db, file.ID)
		if row.DeletedAt.Valid || row.AttachedAt == nil {
			t.Fatalf("重复绑定后文件不该被清理: deleted_at=%v attached_at=%v", row.DeletedAt, row.AttachedAt)
		}
		if len(store.deleteCalls) != 0 {
			t.Fatalf("重复绑定同一文件不应删对象: %+v", store.deleteCalls)
		}
	})

	t.Run("旧对象删除失败仍换头像成功并记 warn", func(t *testing.T) {
		carol := registerTestUser(t, env, "carol")
		oldFile := mustCreateAvatarFile(t, env.db, carol.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, carol.ID, oldFile.ID); err != nil {
			t.Fatalf("准备旧头像失败: %v", err)
		}

		store.deleteErr = errors.New("r2 down")
		t.Cleanup(func() { store.deleteErr = nil })
		logBuf.Reset()

		newFile := mustCreateAvatarFile(t, env.db, carol.ID, nil)
		got, err := env.userSvc.BindAvatar(ctx, carol.ID, newFile.ID)
		if err != nil {
			t.Fatalf("对象删除失败不应让换头像失败: %v", err)
		}
		if got == nil || got.AvatarURL == nil || !strings.HasSuffix(*got.AvatarURL, newFile.FinalKey) {
			t.Fatalf("换头像后资料不对: %+v", got)
		}
		if row := mustReadFileRow(t, env.db, oldFile.ID); !row.DeletedAt.Valid {
			t.Fatal("旧文件记录仍应被软删")
		}

		line := logBuf.String()
		if !strings.Contains(line, "level=WARN") || !strings.Contains(line, "file_id") {
			t.Fatalf("清理失败应记一条带 file_id 的 warn，实际: %q", line)
		}
	})

	t.Run("UpdateProfile 换头像同样清理旧文件", func(t *testing.T) {
		dave := registerTestUser(t, env, "dave")
		oldFile := mustCreateAvatarFile(t, env.db, dave.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, dave.ID, oldFile.ID); err != nil {
			t.Fatalf("准备旧头像失败: %v", err)
		}
		store.deleteCalls = nil

		newFile := mustCreateAvatarFile(t, env.db, dave.ID, nil)
		if _, err := env.userSvc.UpdateProfile(ctx, dave.ID, nil, &newFile.ID); err != nil {
			t.Fatalf("UpdateProfile 换头像失败: %v", err)
		}
		if row := mustReadFileRow(t, env.db, oldFile.ID); !row.DeletedAt.Valid {
			t.Fatal("UpdateProfile 换头像后旧文件应被软删")
		}
		if len(store.deleteCalls) != 1 || store.deleteCalls[0].key != oldFile.FinalKey {
			t.Fatalf("对象删除 = %+v，期望只删 %s", store.deleteCalls, oldFile.FinalKey)
		}
	})

	t.Run("只改昵称不碰头像与对象存储", func(t *testing.T) {
		erin := registerTestUser(t, env, "erin")
		file := mustCreateAvatarFile(t, env.db, erin.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, erin.ID, file.ID); err != nil {
			t.Fatalf("准备头像失败: %v", err)
		}
		store.deleteCalls = nil

		nick := "新昵称"
		if _, err := env.userSvc.UpdateProfile(ctx, erin.ID, &nick, nil); err != nil {
			t.Fatalf("只改昵称失败: %v", err)
		}
		if row := mustReadFileRow(t, env.db, file.ID); row.DeletedAt.Valid {
			t.Fatal("只改昵称不应删除头像文件")
		}
		if len(store.deleteCalls) != 0 {
			t.Fatalf("只改昵称不应删对象: %+v", store.deleteCalls)
		}
	})

	t.Run("旧文件行已物理删除时换头像仍成功", func(t *testing.T) {
		frank := registerTestUser(t, env, "frank")
		oldFile := mustCreateAvatarFile(t, env.db, frank.ID, nil)
		if _, err := env.userSvc.BindAvatar(ctx, frank.ID, oldFile.ID); err != nil {
			t.Fatalf("准备旧头像失败: %v", err)
		}
		// 外键 ON DELETE SET NULL 会把 users.avatar_file_id 清掉，
		// 服务层看到 oldFileID == nil 就该跳过清理直接换新头像。
		if err := env.db.Unscoped().Delete(&models.File{}, oldFile.ID).Error; err != nil {
			t.Fatalf("硬删旧文件失败: %v", err)
		}

		newFile := mustCreateAvatarFile(t, env.db, frank.ID, nil)
		got, err := env.userSvc.BindAvatar(ctx, frank.ID, newFile.ID)
		if err != nil {
			t.Fatalf("旧文件行已丢失时换头像应成功: %v", err)
		}
		if got == nil || got.AvatarURL == nil || !strings.HasSuffix(*got.AvatarURL, newFile.FinalKey) {
			t.Fatalf("换头像后资料不对: %+v", got)
		}
	})
}
