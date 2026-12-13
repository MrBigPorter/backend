package service

// 本文件验收 tasks 6.3–6.6：重发验证邮件的凭据、冷却与事件登记。
// 重发只在 service 层登记投递，token 由 mail-worker 发送时现签；
// 6.6 的「旧 token 失效」通过直接调用 CreateToken 模拟 worker。

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/cache"
	"blog/repository"
)

// countResendDeliveries 只统计重发产生的投递。
// 注册那封的 event_id 是 register_verify:<uid>，没有 UUID 后缀；
// 这里用带冒号的 LIKE 前缀把它排除。
func countResendDeliveries(t *testing.T, env *authTestEnv, userID uint) int64 {
	t.Helper()

	var n int64
	prefix := fmt.Sprintf("register_verify:%d:", userID)
	if err := env.db.Model(&models.NotificationDelivery{}).
		Where("user_id = ? AND event_id LIKE ?", userID, prefix+"%").
		Count(&n).Error; err != nil {
		t.Fatalf("统计重发投递失败: %v", err)
	}
	return n
}

// backdateLatestToken 把该用户 token 的 created_at 往前推，制造冷却外的状态。
func backdateLatestToken(t *testing.T, env *authTestEnv, userID uint, age time.Duration) {
	t.Helper()

	if err := env.db.Exec(
		"UPDATE email_verification_tokens SET created_at = now() - make_interval(secs => ?) WHERE user_id = ?",
		age.Seconds(), userID,
	).Error; err != nil {
		t.Fatalf("调整 token created_at 失败: %v", err)
	}
}

// 未验证用户凭正确凭据重发：200 语义（nil）+ 一条新的 register_verify 投递。
func TestResendVerificationSuccess(t *testing.T) {
	env := newTestAuthService(t)
	ctx := context.Background()
	user := mustUnverifiedUser(t, env, "alice")

	if err := env.RegisterVerifyResend(ctx, user.Email, "123456"); err != nil {
		t.Fatalf("重发失败: %v", err)
	}

	var deliveries []models.NotificationDelivery
	prefix := fmt.Sprintf("register_verify:%d:", user.ID)
	if err := env.db.Where("user_id = ? AND event_id LIKE ?", user.ID, prefix+"%").
		Order("id").Find(&deliveries).Error; err != nil {
		t.Fatalf("查询重发投递失败: %v", err)
	}
	if len(deliveries) != 1 {
		t.Fatalf("重发投递数 = %d，期望 1", len(deliveries))
	}
	got := deliveries[0]
	if got.EventType != models.NotificationEventRegisterVerify {
		t.Fatalf("event_type = %q，期望 register_verify", got.EventType)
	}
	if got.RecipientEmail != user.Email {
		t.Fatalf("recipient_email = %q，期望 %q", got.RecipientEmail, user.Email)
	}
	if got.Status != models.NotificationStatusPending {
		t.Fatalf("status = %q，期望 pending", got.Status)
	}
	assertOneMailOutbox(t, env.db, got.ID)
}

// 账号不存在、密码错误、空输入：统一凭据/输入错误，且不登记投递。
func TestResendVerificationRejectsBadInput(t *testing.T) {
	env := newTestAuthService(t)
	ctx := context.Background()
	user := mustUnverifiedUser(t, env, "alice")

	cases := []struct {
		name     string
		email    string
		password string
		want     error
	}{
		{"账号不存在", "ghost@example.com", "123456", ErrInvalidCredentials},
		{"密码错误", user.Email, "wrong-password", ErrInvalidCredentials},
		{"邮箱为空", "", "123456", ErrInvalidInput},
		{"密码为空", user.Email, "", ErrInvalidInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := env.RegisterVerifyResend(ctx, tc.email, tc.password)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v，期望 %v", err, tc.want)
			}
			if n := countResendDeliveries(t, env, user.ID); n != 0 {
				t.Fatalf("失败路径产生了 %d 条重发投递", n)
			}
		})
	}
}

// 已验证账号：与成功同样返回 nil，但不登记、不发信。
func TestResendVerificationVerifiedUserNoop(t *testing.T) {
	env := newTestAuthService(t)
	ctx := context.Background()
	user := mustUnverifiedUser(t, env, "alice")
	markEmailVerified(t, env, user.ID)

	if err := env.RegisterVerifyResend(ctx, user.Email, "123456"); err != nil {
		t.Fatalf("已验证账号重发应返回 nil: %v", err)
	}
	if n := countResendDeliveries(t, env, user.ID); n != 0 {
		t.Fatalf("已验证账号产生了 %d 条重发投递，期望 0", n)
	}
}

// 60 秒冷却：库内最近 token 不足 60 秒 -> ErrResendTooSoon；超过后放行。
func TestResendVerificationCooldown(t *testing.T) {
	env := newTestAuthService(t)
	ctx := context.Background()
	user := mustUnverifiedUser(t, env, "alice")

	// 刚签发：仍在冷却内。
	mustIssueVerifyToken(t, env, user.ID, time.Now().Add(time.Hour))
	err := env.RegisterVerifyResend(ctx, user.Email, "123456")
	if !errors.Is(err, ErrResendTooSoon) {
		t.Fatalf("冷却内 err = %v，期望 ErrResendTooSoon", err)
	}
	if n := countResendDeliveries(t, env, user.ID); n != 0 {
		t.Fatalf("冷却内产生了 %d 条重发投递", n)
	}

	// 把签发时间推到 2 分钟前：冷却已过，允许重发。
	backdateLatestToken(t, env, user.ID, 2*time.Minute)
	if err := env.RegisterVerifyResend(ctx, user.Email, "123456"); err != nil {
		t.Fatalf("冷却外重发失败: %v", err)
	}
	if n := countResendDeliveries(t, env, user.ID); n != 1 {
		t.Fatalf("冷却外重发投递数 = %d，期望 1", n)
	}
}

// 6.6：重发后 worker 发送时 CreateToken 会作废旧 token。
// 请求本身不签 token，所以这里直接模拟 worker 的签发动作。
func TestResendVerificationOldTokenInvalidAfterWorkerSend(t *testing.T) {
	env := newTestAuthService(t)
	ctx := context.Background()
	user := mustUnverifiedUser(t, env, "alice")

	oldPlain := mustIssueVerifyToken(t, env, user.ID, time.Now().Add(time.Hour))
	backdateLatestToken(t, env, user.ID, 2*time.Minute)

	if err := env.RegisterVerifyResend(ctx, user.Email, "123456"); err != nil {
		t.Fatalf("重发失败: %v", err)
	}

	// 模拟 mail-worker 发送：作废旧 token + 插入新 token。
	newPlain := mustIssueVerifyToken(t, env, user.ID, time.Now().Add(time.Hour))

	if err := env.VerifyEmail(ctx, oldPlain); !errors.Is(err, ErrInvalidVerificationToken) {
		t.Fatalf("旧 token err = %v，期望 ErrInvalidVerificationToken", err)
	}
	if err := env.VerifyEmail(ctx, newPlain); err != nil {
		t.Fatalf("新 token 验证失败: %v", err)
	}
}

// fakeCooldownStore 只实现 SetNX/Del，用来验证 Redis 第二层真的在挡并发。
type fakeCooldownStore struct {
	mu   sync.Mutex
	keys map[string]time.Time
}

func newFakeCooldownStore() *fakeCooldownStore {
	return &fakeCooldownStore{keys: make(map[string]time.Time)}
}

func (f *fakeCooldownStore) Get(context.Context, string) ([]byte, error) {
	return nil, cache.ErrMiss
}

func (f *fakeCooldownStore) Set(context.Context, string, []byte, time.Duration) error { return nil }

func (f *fakeCooldownStore) SetNX(_ context.Context, key string, _ []byte, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if exp, ok := f.keys[key]; ok && time.Now().Before(exp) {
		return false, nil
	}
	f.keys[key] = time.Now().Add(ttl)
	return true, nil
}

func (f *fakeCooldownStore) Del(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.keys, key)
	return nil
}

func (f *fakeCooldownStore) Close() error { return nil }

// 并发重发：两个请求同时通过库检查时，Redis 占位只放一个进去。
func TestResendVerificationConcurrentOnlyOneAllowed(t *testing.T) {
	env := newTestAuthService(t)
	user := mustUnverifiedUser(t, env, "alice")
	svc := NewAuthService(
		repository.NewUserRepository(env.db),
		"test-secret",
		repository.NewVerificationRepository(env.db),
		newFakeCooldownStore(),
	)

	const workers = 10
	var success, tooSoon int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			err := svc.RegisterVerifyResend(context.Background(), user.Email, "123456")
			switch {
			case err == nil:
				atomic.AddInt32(&success, 1)
			case errors.Is(err, ErrResendTooSoon):
				atomic.AddInt32(&tooSoon, 1)
			}
		}()
	}
	wg.Wait()

	if success != 1 {
		t.Fatalf("并发重发成功次数 = %d，期望 1", success)
	}
	if tooSoon != workers-1 {
		t.Fatalf("冷却拒绝次数 = %d，期望 %d", tooSoon, workers-1)
	}
	if n := countResendDeliveries(t, env, user.ID); n != 1 {
		t.Fatalf("并发重发投递数 = %d，期望 1", n)
	}
}
