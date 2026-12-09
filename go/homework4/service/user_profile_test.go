package service

// 本文件验收迭代 4 第 3 组的 service 方法：
// 资料读取、昵称修改、改密，以及并发改密时的条件更新。

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"blog/models"
	"blog/repository"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func mustReadUser(t *testing.T, conn *gorm.DB, id uint) models.User {
	t.Helper()

	var user models.User
	if err := conn.First(&user, "id = ?", id).Error; err != nil {
		t.Fatalf("读取用户 %d 失败: %v", id, err)
	}
	return user
}

func registerTestUser(t *testing.T, env *authTestEnv, username string) *models.User {
	t.Helper()

	user, err := env.Register(context.Background(), username, username+"@example.com", "oldpass")
	if err != nil {
		t.Fatalf("注册 %s 失败: %v", username, err)
	}
	return user
}

func TestFindProfileByIDService(t *testing.T) {
	env := newTestAuthService(t)
	user := registerTestUser(t, env, "alice")
	ctx := context.Background()

	got, err := env.FindProfileByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("查询资料失败: %v", err)
	}
	if got.ID != user.ID {
		t.Fatalf("id = %d, 期望 %d", got.ID, user.ID)
	}
	if got.Username != "alice" || got.Nickname != "alice" {
		t.Fatalf("用户名/昵称不对: %+v", got)
	}
	if got.Email != "alice@example.com" {
		t.Fatalf("email = %q", got.Email)
	}
	if got.Role != models.RoleUser {
		t.Fatalf("role = %q, 期望 %q", got.Role, models.RoleUser)
	}
	if got.AvatarURL != nil {
		t.Fatalf("新用户头像应为 nil, got %q", *got.AvatarURL)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("created_at/updated_at 不应为零值: %+v", got)
	}

	if _, err := env.FindProfileByID(ctx, 999999); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("不存在的用户应返回 ErrNotFound, got %v", err)
	}
}

func TestUpdateNicknameService(t *testing.T) {
	env := newTestAuthService(t)
	user := registerTestUser(t, env, "alice")
	ctx := context.Background()
	before := mustReadUser(t, env.db, user.ID)

	t.Run("合法昵称会 trim 并只更新 nickname", func(t *testing.T) {
		got, err := env.UpdateNickname(ctx, user.ID, "  爱丽丝  ")
		if err != nil {
			t.Fatalf("更新昵称失败: %v", err)
		}
		if got.Nickname != "爱丽丝" {
			t.Fatalf("nickname = %q, 期望 %q", got.Nickname, "爱丽丝")
		}

		after := mustReadUser(t, env.db, user.ID)
		if after.Nickname != "爱丽丝" {
			t.Fatalf("库里的 nickname = %q", after.Nickname)
		}
		// 只改昵称：其他列必须保持原样。
		if after.Username != before.Username ||
			after.Email != before.Email ||
			after.Password != before.Password ||
			after.Role != before.Role {
			t.Fatalf("只应更新 nickname，实际行: %+v", after)
		}
	})

	t.Run("非法昵称返回 ErrInvalidInput 且不落库", func(t *testing.T) {
		invalid := []struct {
			name  string
			value string
		}{
			{"空字符串", ""},
			{"全空格", "   "},
			{"51 个汉字", strings.Repeat("阿", 51)},
			{"换行", "a\nb"},
			{"NUL", "a\x00b"},
			{"制表符", "a\tb"},
		}

		for _, tc := range invalid {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := env.UpdateNickname(ctx, user.ID, tc.value); !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("err = %v, 期望 ErrInvalidInput", err)
				}
			})
		}

		if after := mustReadUser(t, env.db, user.ID); after.Nickname != "爱丽丝" {
			t.Fatalf("非法输入不应改库, nickname = %q", after.Nickname)
		}
	})

	t.Run("50 个汉字合法", func(t *testing.T) {
		want := strings.Repeat("阿", 50)
		got, err := env.UpdateNickname(ctx, user.ID, want)
		if err != nil {
			t.Fatalf("50 个汉字应合法: %v", err)
		}
		if got.Nickname != want {
			t.Fatalf("nickname 长度 = %d, 期望 50 个 rune", len([]rune(got.Nickname)))
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		_, err := env.UpdateNickname(ctx, 999999, "ghost")
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

func TestChangePasswordService(t *testing.T) {
	t.Run("成功修改并让旧 token 失效", func(t *testing.T) {
		env := newTestAuthService(t)
		user := registerTestUser(t, env, "alice")
		ctx := context.Background()

		if err := env.ChangePassword(ctx, user.ID, "oldpass", "newpass"); err != nil {
			t.Fatalf("改密失败: %v", err)
		}

		stored := mustReadUser(t, env.db, user.ID)
		if stored.Password == user.Password {
			t.Fatal("密码哈希没有变化")
		}
		if err := bcrypt.CompareHashAndPassword([]byte(stored.Password), []byte("newpass")); err != nil {
			t.Fatalf("新密码校验失败: %v", err)
		}
		if stored.TokenVersion != 1 {
			t.Fatalf("token_version = %d, 期望 1", stored.TokenVersion)
		}
		if stored.PasswordUpdatedAt == nil {
			t.Fatal("password_updated_at 应被写入")
		}
	})

	t.Run("旧密码错误时不改库", func(t *testing.T) {
		env := newTestAuthService(t)
		user := registerTestUser(t, env, "alice")
		ctx := context.Background()
		before := mustReadUser(t, env.db, user.ID)

		err := env.ChangePassword(ctx, user.ID, "wrongpass", "newpass")
		if !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("err = %v, 期望 ErrWrongPassword", err)
		}

		after := mustReadUser(t, env.db, user.ID)
		if after.Password != before.Password || after.TokenVersion != before.TokenVersion {
			t.Fatalf("旧密码错误不应改行: before=%+v after=%+v", before, after)
		}
	})

	t.Run("参数非法时不改库", func(t *testing.T) {
		env := newTestAuthService(t)
		user := registerTestUser(t, env, "alice")
		ctx := context.Background()
		before := mustReadUser(t, env.db, user.ID)

		invalid := []struct {
			name        string
			oldPassword string
			newPassword string
		}{
			{"旧密码为空", "", "newpass"},
			{"新密码为空", "oldpass", ""},
			{"新密码 5 字节", "oldpass", "12345"},
			{"新密码 73 字节", "oldpass", strings.Repeat("a", 73)},
			{"新旧密码相同", "oldpass", "oldpass"},
		}

		for _, tc := range invalid {
			t.Run(tc.name, func(t *testing.T) {
				err := env.ChangePassword(ctx, user.ID, tc.oldPassword, tc.newPassword)
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("err = %v, 期望 ErrInvalidInput", err)
				}
			})
		}

		after := mustReadUser(t, env.db, user.ID)
		if after.Password != before.Password || after.TokenVersion != before.TokenVersion {
			t.Fatalf("非法参数不应改行: before=%+v after=%+v", before, after)
		}
	})

	t.Run("用户不存在按旧密码错误处理", func(t *testing.T) {
		env := newTestAuthService(t)

		err := env.ChangePassword(context.Background(), 999999, "oldpass", "newpass")
		if !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("err = %v, 期望 ErrWrongPassword", err)
		}
	})

	t.Run("50 轮并发改密只有一个成功", func(t *testing.T) {
		env := newTestAuthService(t)
		user := registerTestUser(t, env, "bob")
		ctx := context.Background()

		const goroutines = 50
		var success, wrong atomic.Int64
		var winner atomic.Int32
		winner.Store(-1)

		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < goroutines; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start

				err := env.ChangePassword(ctx, user.ID, "oldpass", fmt.Sprintf("newpass-%02d", i))
				switch {
				case err == nil:
					winner.Store(int32(i))
					success.Add(1)
				case errors.Is(err, ErrWrongPassword):
					wrong.Add(1)
				default:
					t.Errorf("并发改密返回意外错误: %v", err)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		if got := success.Load(); got != 1 {
			t.Fatalf("成功次数 = %d, 期望 1", got)
		}
		if got := wrong.Load(); got != goroutines-1 {
			t.Fatalf("失败次数 = %d, 期望 %d", got, goroutines-1)
		}

		stored := mustReadUser(t, env.db, user.ID)
		if stored.TokenVersion != 1 {
			t.Fatalf("token_version = %d, 期望 1", stored.TokenVersion)
		}
		want := fmt.Sprintf("newpass-%02d", winner.Load())
		if err := bcrypt.CompareHashAndPassword([]byte(stored.Password), []byte(want)); err != nil {
			t.Fatalf("最终密码不是成功请求写入的 %q: %v", want, err)
		}
	})
}
