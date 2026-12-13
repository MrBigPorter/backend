package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/token"
)

// mustIssueVerifyToken 直接通过仓库签发一个验证 token，返回明文。
// 明文平时只出现在邮件里，测试里由我们自己拿着去调 VerifyEmail。
func mustIssueVerifyToken(t *testing.T, env *authTestEnv, userID uint, expiresAt time.Time) string {
	t.Helper()

	plain, hash, err := token.New()
	if err != nil {
		t.Fatalf("生成 token 失败: %v", err)
	}
	if err := env.verifier.CreateToken(userID, hash, expiresAt); err != nil {
		t.Fatalf("保存 token 失败: %v", err)
	}
	return plain
}

// mustUnverifiedUser 注册一个未验证用户，返回用户行。
func mustUnverifiedUser(t *testing.T, env *authTestEnv, username string) *models.User {
	t.Helper()

	user, err := env.Register(context.Background(), username, username+"@example.com", "123456")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	return user
}

func mustFindUser(t *testing.T, env *authTestEnv, userID uint) models.User {
	t.Helper()

	var user models.User
	if err := env.db.First(&user, userID).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	return user
}

// 有效 token：验证成功，用户邮箱置为已验证，token 标记已使用。
func TestVerifyEmailSuccess(t *testing.T) {
	env := newTestAuthService(t)
	user := mustUnverifiedUser(t, env, "alice")
	plain := mustIssueVerifyToken(t, env, user.ID, time.Now().Add(24*time.Hour))

	if err := env.VerifyEmail(context.Background(), plain); err != nil {
		t.Fatalf("验证失败: %v", err)
	}

	got := mustFindUser(t, env, user.ID)
	if got.EmailVerifiedAt == nil {
		t.Fatal("验证成功后 email_verified_at 仍为空")
	}

	var row models.EmailVerificationToken
	if err := env.db.First(&row, "user_id = ?", user.ID).Error; err != nil {
		t.Fatalf("查询 token 失败: %v", err)
	}
	if row.UsedAt == nil {
		t.Fatal("验证成功后 token 未标记 used_at")
	}
}

// 缺失、乱码、过期：统一返回哨兵错误，且不留下任何半完成状态。
func TestVerifyEmailRejectsInvalidTokens(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, env *authTestEnv, user *models.User) string
	}{
		{
			name: "缺失",
			setup: func(t *testing.T, env *authTestEnv, user *models.User) string {
				return ""
			},
		},
		{
			name: "乱码",
			setup: func(t *testing.T, env *authTestEnv, user *models.User) string {
				return "not-a-real-token"
			},
		},
		{
			name: "已过期",
			setup: func(t *testing.T, env *authTestEnv, user *models.User) string {
				return mustIssueVerifyToken(t, env, user.ID, time.Now().Add(-time.Minute))
			},
		},
		{
			name: "不存在",
			setup: func(t *testing.T, env *authTestEnv, user *models.User) string {
				plain, _, err := token.New()
				if err != nil {
					t.Fatalf("生成 token 失败: %v", err)
				}
				return plain // 没有入库
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestAuthService(t)
			user := mustUnverifiedUser(t, env, "alice")
			plain := tc.setup(t, env, user)

			err := env.VerifyEmail(context.Background(), plain)
			if !errors.Is(err, ErrInvalidVerificationToken) {
				t.Fatalf("err = %v，期望 ErrInvalidVerificationToken", err)
			}

			got := mustFindUser(t, env, user.ID)
			if got.EmailVerifiedAt != nil {
				t.Fatal("验证失败不应改写 email_verified_at")
			}
			var row models.EmailVerificationToken
			queryErr := env.db.First(&row, "user_id = ?", user.ID).Error
			if queryErr == nil && row.UsedAt != nil {
				t.Fatal("验证失败不应消费 token")
			}
		})
	}
}

// 单次使用：同一个 token 第二次验证必须失败。
func TestVerifyEmailSingleUse(t *testing.T) {
	env := newTestAuthService(t)
	user := mustUnverifiedUser(t, env, "alice")
	plain := mustIssueVerifyToken(t, env, user.ID, time.Now().Add(24*time.Hour))

	if err := env.VerifyEmail(context.Background(), plain); err != nil {
		t.Fatalf("第一次验证失败: %v", err)
	}
	err := env.VerifyEmail(context.Background(), plain)
	if !errors.Is(err, ErrInvalidVerificationToken) {
		t.Fatalf("第二次验证 err = %v，期望 ErrInvalidVerificationToken", err)
	}
}

// 并发点同一个链接：条件 UPDATE 是仲裁者，只能有一个请求成功。
func TestVerifyEmailConcurrentOnlyOneSucceeds(t *testing.T) {
	env := newTestAuthService(t)
	user := mustUnverifiedUser(t, env, "alice")
	plain := mustIssueVerifyToken(t, env, user.ID, time.Now().Add(24*time.Hour))

	const workers = 20
	var success int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			err := env.VerifyEmail(context.Background(), plain)
			if err == nil {
				atomic.AddInt32(&success, 1)
			}
		}()
	}
	wg.Wait()

	if success != 1 {
		t.Fatalf("并发验证成功次数 = %d，期望 1", success)
	}
}
