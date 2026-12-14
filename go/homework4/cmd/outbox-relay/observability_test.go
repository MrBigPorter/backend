package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"blog/internal/workerobs"
	"blog/models"
	"blog/pkg/kafka/kafkatest"
	"blog/repository"
)

func scrapeRelayMetrics(t *testing.T, m *workerobs.Metrics) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d，期望 200", rec.Code)
	}
	return rec.Body.String()
}

func mustContainRelayMetric(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q\n%s", want, text)
		}
	}
}

// 正例 + 异常：发布成功 2 条、失败 1 条，失败行保持未发布待重试。
func TestRelayObservabilityPublishOutcomes(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	m := workerobs.New(nil)
	r := &relay{
		repo:       repository.NewOutboxRepository(conn),
		producer:   fake,
		log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		batch:      10,
		interval:   time.Second,
		staleAfter: time.Minute,
		obs:        m,
	}

	createOutboxRow(t, conn, "video.transcode.jobs", "41")
	createOutboxRow(t, conn, "video.transcode.jobs", "42")
	r.tick(context.Background())

	fake.FailProduce(errors.New("kafka down"))
	failed := createOutboxRow(t, conn, "video.transcode.jobs", "43")
	r.tick(context.Background())

	var after models.Outbox
	if err := conn.First(&after, failed.ID).Error; err != nil {
		t.Fatalf("查询失败 outbox 行: %v", err)
	}
	if after.PublishedAt != nil {
		t.Fatal("发布失败的行不应标记 published_at")
	}
	if after.Attempts != 1 {
		t.Fatalf("失败 attempts = %d，期望 1", after.Attempts)
	}

	text := scrapeRelayMetrics(t, m)
	mustContainRelayMetric(t, text,
		`worker_processed_total{outcome="success"} 2`,
		`worker_processed_total{outcome="retry"} 0`,
		`worker_loop_errors_total{stage="publish"} 1`,
		`worker_inflight 0`,
		`worker_processing_duration_seconds_count 3`,
	)
	for _, forbidden := range []string{
		"kafka down", "outbox_id=", "worker_id=", "payload", "file_id", "alice@example.com", "password=",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("指标不应包含 %q:\n%s", forbidden, text)
		}
	}
}

type fakeRelayTranscodeRepo struct {
	res   repository.StaleRecoveryResult
	err   error
	calls int
}

func (f *fakeRelayTranscodeRepo) RecoverStale(context.Context, time.Duration, int) (repository.StaleRecoveryResult, error) {
	f.calls++
	return f.res, f.err
}

func (f *fakeRelayTranscodeRepo) ClaimJob(context.Context, uint, string) (*repository.ClaimedJob, error) {
	return nil, nil
}

func (f *fakeRelayTranscodeRepo) MarkReady(context.Context, uint, string, repository.TranscodeResult) error {
	return nil
}

func (f *fakeRelayTranscodeRepo) FailJob(context.Context, uint, string, string, bool, time.Duration) (bool, error) {
	return false, nil
}

func TestRelayObservabilityStaleRecoveredAndErrors(t *testing.T) {
	m := workerobs.New(nil)
	tRepo := &fakeRelayTranscodeRepo{res: repository.StaleRecoveryResult{Requeued: 2, Failed: 1}}
	r := &relay{
		transcodes: tRepo,
		log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		staleAfter: time.Minute,
		obs:        m,
	}

	r.recover(context.Background())
	text := scrapeRelayMetrics(t, m)
	mustContainRelayMetric(t, text,
		`worker_stale_recovered_total{kind="transcode"} 3`,
		`worker_loop_errors_total{stage="recover"} 0`,
	)

	tRepo.err = errors.New("recover boom")
	r.recover(context.Background())
	text = scrapeRelayMetrics(t, m)
	mustContainRelayMetric(t, text,
		`worker_stale_recovered_total{kind="transcode"} 3`,
		`worker_loop_errors_total{stage="recover"} 1`,
	)

	fRepo := &fakeRelayOutboxRepo{
		processErr: errors.New("db boom"),
		deleteErr:  errors.New("cleanup boom"),
	}
	r.repo = fRepo
	r.tick(context.Background())
	r.cleanup(context.Background())

	text = scrapeRelayMetrics(t, m)
	mustContainRelayMetric(t, text,
		`worker_loop_errors_total{stage="db"} 1`,
		`worker_loop_errors_total{stage="cleanup"} 1`,
	)
	for _, forbidden := range []string{"db boom", "cleanup boom", "recover boom"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("指标不应包含错误文本 %q:\n%s", forbidden, text)
		}
	}
}

type fakeRelayOutboxRepo struct {
	processErr error
	deleteErr  error
}

func (f *fakeRelayOutboxRepo) ProcessPending(context.Context, int, repository.OutboxPublisher) (int, error) {
	return 0, f.processErr
}

func (f *fakeRelayOutboxRepo) DeletePublishedBefore(context.Context, time.Time, int) (int, error) {
	return 0, f.deleteErr
}
