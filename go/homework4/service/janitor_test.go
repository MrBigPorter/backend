package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"blog/models"
)

func newTestJanitor(repo *fakeFileRepo, store *fakeStore, batch int) *FileJanitor {
	return NewFileJanitor(repo, store, "private-bucket", slog.New(slog.NewTextHandler(io.Discard, nil)), batch)
}

// seedFile 直接往 fake 仓库里放一行，测试不经过 service 的创建流程。
func seedFile(repo *fakeFileRepo, id uint, status string, expiresAt *time.Time) {
	repo.stored[id] = models.File{
		ID:          id,
		UserID:      1,
		Status:      status,
		IncomingKey: fmt.Sprintf("incoming/1/%d", id),
		ExpiresAt:   expiresAt,
	}
}

func TestNewFileJanitorDefaultBatch(t *testing.T) {
	j := NewFileJanitor(newFakeFileRepo(), &fakeStore{}, "b", slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	if j.batch != 100 {
		t.Fatalf("batch = %d, want 100", j.batch)
	}
}

func TestFileJanitorRunOnceCleansExpiredPending(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	repo := newFakeFileRepo()
	seedFile(repo, 1, models.FileStatusPending, &past)
	seedFile(repo, 2, models.FileStatusPending, &future)
	seedFile(repo, 3, models.FileStatusReady, &past)

	store := &fakeStore{}
	j := newTestJanitor(repo, store, 100)

	cleaned, err := j.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if cleaned != 1 {
		t.Fatalf("cleaned = %d, want 1", cleaned)
	}

	// 只删过期 pending 的暂存对象，且用配置的桶。
	if len(store.deleteCalls) != 1 {
		t.Fatalf("delete calls = %v, want 1", store.deleteCalls)
	}
	if got := store.deleteCalls[0]; got.bucket != "private-bucket" || got.key != "incoming/1/1" {
		t.Fatalf("delete call = %+v, want private-bucket/incoming/1/1", got)
	}

	if f := repo.stored[1]; f.Status != models.FileStatusRejected || f.ExpiresAt != nil {
		t.Fatalf("file 1 = %+v, want rejected with nil expires_at", f)
	}
	if f := repo.stored[2]; f.Status != models.FileStatusPending {
		t.Fatalf("file 2 status = %q, want pending", f.Status)
	}
	if f := repo.stored[3]; f.Status != models.FileStatusReady {
		t.Fatalf("file 3 status = %q, want ready", f.Status)
	}
	if repo.claimLimit != 100 {
		t.Fatalf("claim limit = %d, want 100", repo.claimLimit)
	}
}

func TestFileJanitorRunOnceRespectsBatchLimit(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)

	repo := newFakeFileRepo()
	seedFile(repo, 1, models.FileStatusPending, &past)
	seedFile(repo, 2, models.FileStatusPending, &past)
	seedFile(repo, 3, models.FileStatusPending, &past)

	store := &fakeStore{}
	j := newTestJanitor(repo, store, 2)

	cleaned, err := j.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if cleaned != 2 {
		t.Fatalf("cleaned = %d, want 2", cleaned)
	}
	if repo.claimLimit != 2 {
		t.Fatalf("claim limit = %d, want 2", repo.claimLimit)
	}
	if len(store.deleteCalls) != 2 {
		t.Fatalf("delete calls = %d, want 2", len(store.deleteCalls))
	}
	if f := repo.stored[3]; f.Status != models.FileStatusPending {
		t.Fatalf("file 3 status = %q, want still pending", f.Status)
	}
}

func TestFileJanitorDeleteFailureStillRejects(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)

	repo := newFakeFileRepo()
	seedFile(repo, 1, models.FileStatusPending, &past)

	store := &fakeStore{deleteErr: errors.New("r2 down")}
	j := newTestJanitor(repo, store, 100)

	cleaned, err := j.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	// 删对象失败只告警：行照样标 rejected，避免每轮卡在同一批。
	if cleaned != 1 {
		t.Fatalf("cleaned = %d, want 1", cleaned)
	}
	if f := repo.stored[1]; f.Status != models.FileStatusRejected {
		t.Fatalf("status = %q, want rejected", f.Status)
	}
}

func TestFileJanitorClaimFailureReturnsError(t *testing.T) {
	repo := newFakeFileRepo()
	repo.claimErr = errors.New("db down")
	store := &fakeStore{}
	j := newTestJanitor(repo, store, 100)

	cleaned, err := j.RunOnce(context.Background(), time.Now())
	if err == nil {
		t.Fatal("RunOnce error = nil, want claim error")
	}
	if cleaned != 0 {
		t.Fatalf("cleaned = %d, want 0", cleaned)
	}
	if len(store.deleteCalls) != 0 {
		t.Fatalf("delete calls = %d, want 0", len(store.deleteCalls))
	}
}

func TestFileJanitorRejectFailureDoesNotCount(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)

	repo := newFakeFileRepo()
	seedFile(repo, 1, models.FileStatusPending, &past)
	seedFile(repo, 2, models.FileStatusPending, &past)
	repo.updateErr = errors.New("update failed")

	store := &fakeStore{}
	j := newTestJanitor(repo, store, 100)

	cleaned, err := j.RunOnce(context.Background(), now)
	if err == nil {
		t.Fatal("RunOnce error = nil, want claim/mark error")
	}
	// 3.8：标记在领取事务里；事务失败整批不返回，也不删任何对象。
	if cleaned != 0 {
		t.Fatalf("cleaned = %d, want 0", cleaned)
	}
	if len(store.deleteCalls) != 0 {
		t.Fatalf("delete calls = %d, want 0", len(store.deleteCalls))
	}
}
