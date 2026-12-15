package app

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"blog/service"
)

// fakeLikeRepo 记录 BatchIncrementLikeCount 收到的批次，不需要真实数据库。
type fakeLikeRepo struct {
	batches chan map[uint]int64
}

func (r *fakeLikeRepo) Add(ctx context.Context, userID, postID uint) (bool, error) {
	return true, nil
}

func (r *fakeLikeRepo) PublishedLikeCount(ctx context.Context, postID uint) (int64, error) {
	return 0, nil
}

func (r *fakeLikeRepo) BatchIncrementLikeCount(ctx context.Context, deltas map[uint]int64) error {
	// 复制一份再发给测试，避免与调用方共享 map。
	cp := make(map[uint]int64, len(deltas))
	for id, delta := range deltas {
		cp[id] = delta
	}
	r.batches <- cp
	return nil
}

func TestRunLikeFlushTicksAndStops(t *testing.T) {
	repo := &fakeLikeRepo{batches: make(chan map[uint]int64, 4)}
	svc := service.NewLikeService(repo)

	if _, err := svc.Like(context.Background(), 1, 42); err != nil {
		t.Fatalf("准备点赞增量失败: %v", err)
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		defer close(done)
		runLikeFlush(stop, svc, 5*time.Millisecond, time.Second, 500, log)
	}()

	select {
	case batch := <-repo.batches:
		if got := batch[42]; got != 1 {
			t.Fatalf("批次中文章 42 的增量 = %d, 期望 1（批次: %v）", got, batch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待后台点赞 flush 触发超时")
	}

	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("close(stop) 后 runLikeFlush 未退出")
	}

	// 周期 flush 已消费全部增量，再取应为空。
	n, err := svc.FlushLikes(context.Background(), 500)
	if err != nil {
		t.Fatalf("收尾 FlushLikes 失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("周期 flush 后仍有待落库增量: %d", n)
	}
}
