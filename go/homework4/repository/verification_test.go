package repository_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

func newVerificationRepo(t *testing.T) (repository.VerificationRepository, *gorm.DB) {
	t.Helper()
	_, conn := newTestEnv(t)
	return repository.NewVerificationRepository(conn), conn
}

// tokenUsed 读 token 的 used_at 是否已填，用来断言“已作废/已消费”。
func tokenUsed(t *testing.T, conn *gorm.DB, hash string) bool {
	t.Helper()
	var row struct {
		UsedAt *time.Time
	}
	if err := conn.Raw(`SELECT used_at FROM email_verification_tokens WHERE token_hash = ?`, hash).Scan(&row).Error; err != nil {
		t.Fatalf("查询 token 状态失败: %v", err)
	}
	return row.UsedAt != nil
}

func TestVerificationCreateTokenFirstTime(t *testing.T) {
	repo, conn := newVerificationRepo(t)
	user := createUser(t, conn, "vt_first")

	expires := time.Now().Add(24 * time.Hour)
	if err := repo.CreateToken(user.ID, "hash-first", expires); err != nil {
		t.Fatalf("首次签发失败: %v", err)
	}

	var count int64
	if err := conn.Model(&models.EmailVerificationToken{}).
		Where("user_id = ? AND used_at IS NULL", user.ID).Count(&count).Error; err != nil {
		t.Fatalf("统计未使用 token 失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("未使用 token 数 = %d，期望 1", count)
	}
}

func TestVerificationCreateTokenInvalidatesOld(t *testing.T) {
	repo, conn := newVerificationRepo(t)
	user := createUser(t, conn, "vt_rotate")

	if err := repo.CreateToken(user.ID, "hash-old", time.Now().Add(24*time.Hour)); err != nil {
		t.Fatalf("第一次签发失败: %v", err)
	}
	if err := repo.CreateToken(user.ID, "hash-new", time.Now().Add(24*time.Hour)); err != nil {
		t.Fatalf("第二次签发失败: %v", err)
	}

	used := tokenUsed(t, conn, "hash-old")
	if !used {
		t.Fatal("旧 token 未被作废，仍可用于验证")
	}

	var count int64
	if err := conn.Model(&models.EmailVerificationToken{}).
		Where("user_id = ? AND used_at IS NULL", user.ID).Count(&count).Error; err != nil {
		t.Fatalf("统计未使用 token 失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("未使用 token 数 = %d，期望 1（只留最新的）", count)
	}
}

func TestVerificationCreateTokenPartialUniqueIndex(t *testing.T) {
	repo, conn := newVerificationRepo(t)
	user := createUser(t, conn, "vt_unique")

	if err := repo.CreateToken(user.ID, "hash-a", time.Now().Add(24*time.Hour)); err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	// 绕过 repository 直接插第二条未使用 token，应被部分唯一索引拒绝。
	err := conn.Create(&models.EmailVerificationToken{
		UserID:    user.ID,
		TokenHash: "hash-b",
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}).Error
	if err == nil {
		t.Fatal("同一用户第二条未使用 token 未被唯一索引拒绝")
	}
}

func TestVerificationConsumeToken(t *testing.T) {
	repo, conn := newVerificationRepo(t)
	user := createUser(t, conn, "vt_consume")

	validHash := "hash-valid"
	if err := repo.CreateToken(user.ID, validHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("签发失败: %v", err)
	}

	t.Run("有效 token", func(t *testing.T) {
		got, ok, err := repo.ConsumeToken(validHash)
		if err != nil {
			t.Fatalf("消费失败: %v", err)
		}
		if !ok || got != user.ID {
			t.Fatalf("ok=%v userID=%d，期望 true/%d", ok, got, user.ID)
		}

		used := tokenUsed(t, conn, validHash)
		if !used {
			t.Fatal("token 未被标记为已使用")
		}

		var verified *time.Time
		if err := conn.Raw(`SELECT email_verified_at FROM users WHERE id = ?`, user.ID).Scan(&verified).Error; err != nil {
			t.Fatalf("查询用户验证状态失败: %v", err)
		}
		if verified == nil {
			t.Fatal("用户未被标记为已验证")
		}
	})

	t.Run("重复消费", func(t *testing.T) {
		_, ok, err := repo.ConsumeToken(validHash)
		if err != nil {
			t.Fatalf("重复消费不应报错: %v", err)
		}
		if ok {
			t.Fatal("同一 token 被消费了两次")
		}
	})

	t.Run("过期 token", func(t *testing.T) {
		if err := repo.CreateToken(user.ID, "hash-expired", time.Now().Add(-time.Minute)); err != nil {
			t.Fatalf("签发过期 token 失败: %v", err)
		}
		_, ok, err := repo.ConsumeToken("hash-expired")
		if err != nil {
			t.Fatalf("过期消费不应报错: %v", err)
		}
		if ok {
			t.Fatal("过期 token 被成功消费")
		}
	})

	t.Run("不存在的 token", func(t *testing.T) {
		_, ok, err := repo.ConsumeToken("hash-missing")
		if err != nil {
			t.Fatalf("不存在的 token 不应报错: %v", err)
		}
		if ok {
			t.Fatal("不存在的 token 返回了成功")
		}
	})
}

func TestVerificationConsumeTokenConcurrent(t *testing.T) {
	repo, conn := newVerificationRepo(t)
	user := createUser(t, conn, "vt_concurrent")

	const workers = 10
	for round := 0; round < 10; round++ {
		hash := fmt.Sprintf("hash-concurrent-%d", round)
		if err := repo.CreateToken(user.ID, hash, time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("签发失败: %v", err)
		}

		var successes int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, ok, err := repo.ConsumeToken(hash)
				if err != nil {
					t.Errorf("并发消费失败: %v", err)
					return
				}
				if ok {
					atomic.AddInt32(&successes, 1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := atomic.LoadInt32(&successes); got != 1 {
			t.Fatalf("第 %d 轮成功消费 %d 次，期望恰好 1 次", round, got)
		}
	}
}

func TestVerificationFindLatestTokenByUser(t *testing.T) {
	repo, conn := newVerificationRepo(t)
	user := createUser(t, conn, "vt_latest")

	if _, ok, err := repo.FindLatestTokenByUser(user.ID); err != nil || ok {
		t.Fatalf("没有 token 时应返回 ok=false，got ok=%v err=%v", ok, err)
	}

	// 故意让旧 token 更晚创建，确认返回的是 created_at 最大的那条。
	// PostgreSQL timestamptz 只保留微秒，先截断再写入，保证跨平台精确比较。
	oldCreated := time.Now().Add(-2 * time.Hour).Truncate(time.Microsecond)
	old := models.EmailVerificationToken{
		UserID:    user.ID,
		TokenHash: "hash-latest-old",
		ExpiresAt: time.Now().Add(time.Hour),
		CreatedAt: oldCreated,
	}
	if err := conn.Create(&old).Error; err != nil {
		t.Fatalf("插入旧 token 失败: %v", err)
	}
	// 先标记已使用，否则第二条未使用 token 会被部分唯一索引拒绝。
	if err := conn.Model(&models.EmailVerificationToken{}).
		Where("token_hash = ?", "hash-latest-old").
		Update("used_at", time.Now().Add(-2*time.Hour)).Error; err != nil {
		t.Fatalf("标记旧 token 已使用失败: %v", err)
	}
	newerCreated := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	newer := models.EmailVerificationToken{
		UserID:    user.ID,
		TokenHash: "hash-latest-new",
		ExpiresAt: time.Now().Add(time.Hour),
		CreatedAt: newerCreated,
	}
	if err := conn.Create(&newer).Error; err != nil {
		t.Fatalf("插入新 token 失败: %v", err)
	}
	// 让最新的那条已使用，冷却仍然应该按它判断。
	if err := conn.Model(&models.EmailVerificationToken{}).
		Where("token_hash = ?", "hash-latest-new").
		Update("used_at", time.Now()).Error; err != nil {
		t.Fatalf("标记已使用失败: %v", err)
	}

	got, ok, err := repo.FindLatestTokenByUser(user.ID)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if !ok {
		t.Fatal("应返回最近签发时间")
	}
	if !got.Equal(newerCreated) {
		t.Fatalf("返回时间 = %v，期望 %v", got, newerCreated)
	}
}
