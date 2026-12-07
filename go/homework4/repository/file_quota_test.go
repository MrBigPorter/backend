package repository_test

// 3.6 验收：配额检查与 pending 写入必须在同一个事务里完成。
//
// 需要 repository.FileRepository 新增：
//
//	// CreatePendingWithinQuota 在事务内先锁住用户行（SELECT ... FOR UPDATE），
//	// 再统计 pending 数量与 pending+ready 的已用字节；都低于上限时插入
//	// 一条 pending 记录（回填 ID），否则返回 ErrQuotaExceeded 且不写任何行。
//	CreatePendingWithinQuota(ctx context.Context, file *models.File, maxPending, maxQuotaBytes int64) error
//
// 并在 repository 包定义哨兵错误：
//
//	ErrQuotaExceeded = errors.New("repository: quota exceeded")
//
// 运行：
//
//	TEST_DATABASE_URL=... go test -race ./repository \
//	  -run 'TestFileRepository(CreatePendingWithinQuota|PresignQuotaConcurrent)'

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/repository"
)

// quotaFile 造一条待插入的 pending 记录；key 带序号避免唯一约束冲突。
func quotaFile(userID uint, size int64, n int) *models.File {
	expiresAt := time.Now().Add(time.Hour)
	return &models.File{
		UserID:       userID,
		Purpose:      models.FilePurposeAttachment,
		IncomingKey:  fmt.Sprintf("incoming/%d/%d", userID, n),
		FinalBucket:  "blog-private",
		FinalKey:     fmt.Sprintf("files/%d/%d", userID, n),
		OriginalName: "demo.mp4",
		ContentType:  "video/mp4",
		SizeBytes:    size,
		ExpiresAt:    &expiresAt,
	}
}

// TestFileRepositoryCreatePendingWithinQuota 验证基本语义：
// 未超限落库、数量上限、字节配额（恰好等于上限放行，超过 1 字节拒绝）。
func TestFileRepositoryCreatePendingWithinQuota(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)
	ctx := context.Background()

	t.Run("数量上限", func(t *testing.T) {
		user := createUser(t, conn, "within-quota-count")

		first := quotaFile(user.ID, 100, 1)
		if err := repo.CreatePendingWithinQuota(ctx, first, 2, 1000); err != nil {
			t.Fatalf("第 1 条应通过: %v", err)
		}
		if first.ID == 0 {
			t.Fatal("通过后没有回填 ID")
		}
		if first.Status != models.FileStatusPending {
			t.Fatalf("status = %q，期望 pending", first.Status)
		}

		second := quotaFile(user.ID, 100, 2)
		if err := repo.CreatePendingWithinQuota(ctx, second, 2, 1000); err != nil {
			t.Fatalf("第 2 条应通过: %v", err)
		}

		third := quotaFile(user.ID, 100, 3)
		if err := repo.CreatePendingWithinQuota(ctx, third, 2, 1000); !errors.Is(err, repository.ErrQuotaExceeded) {
			t.Fatalf("第 3 条 err = %v，期望 ErrQuotaExceeded", err)
		}
		if third.ID != 0 {
			t.Fatalf("被拒绝的记录不应落库/回填 ID，实际 ID = %d", third.ID)
		}

		count, err := repo.CountPending(ctx, user.ID)
		if err != nil {
			t.Fatalf("CountPending 失败: %v", err)
		}
		if count != 2 {
			t.Fatalf("pending 数 = %d，期望 2", count)
		}
	})

	t.Run("字节配额含边界", func(t *testing.T) {
		user := createUser(t, conn, "within-quota-bytes")

		// maxQuota = 150：100 + 50 恰好等于上限，应放行。
		if err := repo.CreatePendingWithinQuota(ctx, quotaFile(user.ID, 100, 1), 10, 150); err != nil {
			t.Fatalf("100 字节应通过: %v", err)
		}
		if err := repo.CreatePendingWithinQuota(ctx, quotaFile(user.ID, 50, 2), 10, 150); err != nil {
			t.Fatalf("恰好到上限应通过: %v", err)
		}
		// 再加 1 字节就超过上限。
		if err := repo.CreatePendingWithinQuota(ctx, quotaFile(user.ID, 1, 3), 10, 150); !errors.Is(err, repository.ErrQuotaExceeded) {
			t.Fatalf("超过上限 err = %v，期望 ErrQuotaExceeded", err)
		}

		sum, err := repo.SumQuotaBytes(ctx, user.ID)
		if err != nil {
			t.Fatalf("SumQuotaBytes 失败: %v", err)
		}
		if sum != 150 {
			t.Fatalf("已用配额 = %d，期望 150", sum)
		}
	})
}

// TestFileRepositoryPresignQuotaConcurrent 让 50 个 goroutine 同时做
// “检查配额 + 写 pending”，断言成功次数恰好等于上限，且库里没有多写。
//
// 没有事务 + 行锁时，这些 goroutine 会同时读到旧计数并全部插入，
// 最终 pending 数与字节数都突破上限——这是 3.6 要堵的洞。
func TestFileRepositoryPresignQuotaConcurrent(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewFileRepository(conn)
	ctx := context.Background()

	const (
		rounds = 50
		size   = int64(1 << 20) // 每条 1 MiB
	)

	run := func(t *testing.T, userID uint, maxPending, maxQuota int64, want int) {
		t.Helper()

		start := make(chan struct{})
		errs := make(chan error, rounds)
		var wg sync.WaitGroup
		wg.Add(rounds)
		for i := 0; i < rounds; i++ {
			go func(i int) {
				defer wg.Done()
				<-start
				errs <- repo.CreatePendingWithinQuota(ctx, quotaFile(userID, size, i+1), maxPending, maxQuota)
			}(i)
		}
		close(start)
		wg.Wait()
		close(errs)

		var ok, rejected, unexpected int
		for err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, repository.ErrQuotaExceeded):
				rejected++
			default:
				unexpected++
				t.Errorf("非预期错误: %v", err)
			}
		}
		if unexpected > 0 {
			return
		}
		if ok != want {
			t.Fatalf("成功 %d 次，期望恰好 %d 次（被拒 %d 次）", ok, want, rejected)
		}
		if rejected != rounds-want {
			t.Fatalf("被拒 %d 次，期望 %d 次", rejected, rounds-want)
		}

		count, err := repo.CountPending(ctx, userID)
		if err != nil {
			t.Fatalf("CountPending 失败: %v", err)
		}
		if count != int64(want) {
			t.Fatalf("最终 pending 数 = %d，期望 %d（上限 %d）", count, want, maxPending)
		}
		if count > maxPending {
			t.Fatalf("pending 数 %d 突破上限 %d", count, maxPending)
		}

		sum, err := repo.SumQuotaBytes(ctx, userID)
		if err != nil {
			t.Fatalf("SumQuotaBytes 失败: %v", err)
		}
		if sum != int64(want)*size {
			t.Fatalf("最终已用配额 = %d，期望 %d", sum, int64(want)*size)
		}
		if sum > maxQuota {
			t.Fatalf("已用配额 %d 突破上限 %d", sum, maxQuota)
		}
	}

	t.Run("pending 数量上限", func(t *testing.T) {
		user := createUser(t, conn, "quota-race-pending")
		// 字节配额足够大，只让数量上限生效。
		run(t, user.ID, 5, int64(rounds)*size, 5)
	})

	t.Run("总配额上限", func(t *testing.T) {
		user := createUser(t, conn, "quota-race-bytes")
		// 数量上限足够大，只让 3 MiB 字节配额生效。
		run(t, user.ID, rounds, 3*size, 3)
	})
}
