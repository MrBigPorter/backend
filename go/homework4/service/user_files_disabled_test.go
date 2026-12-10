package service

// 8.1：文件服务关闭（upload_enabled=false）时的服务层行为。
// 绑定新头像依赖对象存储 → ErrFileServiceUnavailable（handler 映射 503）；
// 只改昵称、解绑头像不依赖对象存储 → 照常成功。

import (
	"context"
	"errors"
	"testing"

	"blog/pkg/storage"
	"blog/repository"
)

func newFilesDisabledUserService(env *authTestEnv) *UserService {
	return NewUserService(
		repository.NewUserRepository(env.db),
		repository.NewFileRepository(env.db),
		storage.Disabled{},
		testAvatarBucket,
		testAvatarBaseURL,
	).WithFileServiceEnabled(false)
}

func TestBindAvatarWhenFileServiceDisabled(t *testing.T) {
	env := newTestAuthService(t)
	alice := registerTestUser(t, env, "alice")
	file := mustCreateAvatarFile(t, env.db, alice.ID, nil)
	svc := newFilesDisabledUserService(env)

	if _, err := svc.BindAvatar(context.Background(), alice.ID, file.ID); !errors.Is(err, ErrFileServiceUnavailable) {
		t.Fatalf("BindAvatar err = %v，期望 ErrFileServiceUnavailable", err)
	}
	// 校验在事务之前失败：用户头像两列和文件 attached_at 都不能被写。
	assertAvatarUnchanged(t, env.db, alice.ID, nil, nil)
	if got := mustReadFileRow(t, env.db, file.ID); got.AttachedAt != nil {
		t.Fatalf("文件 attached_at = %v，期望仍为 NULL", got.AttachedAt)
	}
}

func TestUpdateProfileWhenFileServiceDisabled(t *testing.T) {
	env := newTestAuthService(t)
	alice := registerTestUser(t, env, "alice")
	file := mustCreateAvatarFile(t, env.db, alice.ID, nil)
	svc := newFilesDisabledUserService(env)
	ctx := context.Background()

	// 只改昵称：不依赖对象存储，照常成功。
	nickname := "小爱"
	profile, err := svc.UpdateProfile(ctx, alice.ID, &nickname, nil)
	if err != nil {
		t.Fatalf("只改昵称失败: %v", err)
	}
	if profile.Nickname != "小爱" {
		t.Fatalf("nickname = %q，期望 小爱", profile.Nickname)
	}

	// 昵称 + 头像：整体拒绝，昵称也不能被半截更新。
	nextNickname := "阿爱"
	if _, err := svc.UpdateProfile(ctx, alice.ID, &nextNickname, &file.ID); !errors.Is(err, ErrFileServiceUnavailable) {
		t.Fatalf("带头像改资料 err = %v，期望 ErrFileServiceUnavailable", err)
	}
	user := mustReadUser(t, env.db, alice.ID)
	if user.Nickname != "小爱" {
		t.Fatalf("失败后 nickname = %q，期望保持 小爱", user.Nickname)
	}
	assertAvatarUnchanged(t, env.db, alice.ID, nil, nil)

	// 解绑头像：即使当前没有头像也幂等成功。
	if _, err := svc.DeleteAvatar(ctx, alice.ID); err != nil {
		t.Fatalf("解绑头像失败: %v", err)
	}
}

func TestDeleteAvatarWhenFileServiceDisabled(t *testing.T) {
	env := newTestAuthService(t)
	alice := registerTestUser(t, env, "alice")
	file := mustCreateAvatarFile(t, env.db, alice.ID, nil)

	// 先用正常服务绑上头像，再用关闭文件服务的实例解绑：解绑只写库，必须可用。
	if _, err := env.userSvc.BindAvatar(context.Background(), alice.ID, file.ID); err != nil {
		t.Fatalf("前置绑定头像失败: %v", err)
	}
	svc := newFilesDisabledUserService(env)
	profile, err := svc.DeleteAvatar(context.Background(), alice.ID)
	if err != nil {
		t.Fatalf("关闭文件服务后解绑头像失败: %v", err)
	}
	if profile.AvatarURL != nil && *profile.AvatarURL != "" {
		t.Fatalf("解绑后 avatar_url = %q，期望空", *profile.AvatarURL)
	}
	assertAvatarUnchanged(t, env.db, alice.ID, nil, nil)
}
