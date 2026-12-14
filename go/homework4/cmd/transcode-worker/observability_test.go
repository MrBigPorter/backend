package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/internal/workerobs"
	"blog/models"
	"blog/pkg/kafka"
	"blog/pkg/kafka/kafkatest"
)

func scrapeTranscodeMetrics(t *testing.T, m *workerobs.Metrics) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d，期望 200", rec.Code)
	}
	return rec.Body.String()
}

func mustContainTranscodeMetric(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q\n%s", want, text)
		}
	}
}

func successMedia() *fakeMedia {
	return &fakeMedia{info: videoInfo{
		Duration:   90 * time.Second,
		Width:      1920,
		Height:     1080,
		VideoCodec: "vp9",
		AudioCodec: "opus",
	}}
}

func TestTranscodeWorkerObservabilityOutcomes(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testClaimed(nil)}
		fake := kafkatest.New()
		w := newTestWorker(t, repo, newFakeStore(), successMedia(), fake)
		w.obs = m
		runOnce(t, w, fake, jobMessageBytes(t, 42))

		text := scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_processed_total{outcome="success"} 1`,
			`worker_processed_total{outcome="retry"} 0`,
			`worker_inflight 0`,
			`worker_processing_duration_seconds_count 1`,
			`worker_loop_errors_total{stage="process"} 0`,
		)
		for _, forbidden := range []string{
			"worker_id=", "job_id=", "file_id=", "hls", "files/7/42", "example.com", "token=", "password=",
		} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("指标不应包含 %q:\n%s", forbidden, text)
			}
		}
	})

	t.Run("duplicate", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: nil}
		fake := kafkatest.New()
		w := newTestWorker(t, repo, newFakeStore(), successMedia(), fake)
		w.obs = m
		runOnce(t, w, fake, jobMessageBytes(t, 42))

		text := scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_processed_total{outcome="duplicate"} 1`,
			`worker_inflight 0`,
		)
	})

	t.Run("skipped", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{}
		fake := kafkatest.New()
		w := newTestWorker(t, repo, newFakeStore(), successMedia(), fake)
		w.obs = m
		runOnce(t, w, fake, []byte("not-json"))

		text := scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_processed_total{outcome="skipped"} 1`,
			`worker_loop_errors_total{stage="parse"} 1`,
			`worker_inflight 0`,
			`worker_processing_duration_seconds_count 1`,
		)
	})

	t.Run("retry", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testClaimed(nil)}
		media := successMedia()
		media.transcodeErr = errors.New("ffmpeg 失败")
		fake := kafkatest.New()
		w := newTestWorker(t, repo, newFakeStore(), media, fake)
		w.obs = m
		runOnce(t, w, fake, jobMessageBytes(t, 42))

		text := scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_processed_total{outcome="retry"} 1`,
			`worker_loop_errors_total{stage="process"} 1`,
			`worker_inflight 0`,
		)
	})

	t.Run("dlq", func(t *testing.T) {
		m := workerobs.New(nil)
		retried := false
		repo := &fakeRepo{claim: testClaimed(nil), failRetried: &retried}
		media := successMedia()
		media.transcodeErr = errors.New("ffmpeg 失败")
		fake := kafkatest.New()
		w := newTestWorker(t, repo, newFakeStore(), media, fake)
		w.obs = m
		runOnce(t, w, fake, jobMessageBytes(t, 42))

		text := scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_processed_total{outcome="dlq"} 1`,
			`worker_processed_total{outcome="retry"} 0`,
			`worker_inflight 0`,
		)
	})

	t.Run("failed", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testClaimed(func(f *models.File) {
			f.Purpose = models.FilePurposeAvatar
			f.ContentType = "image/png"
		})}
		fake := kafkatest.New()
		w := newTestWorker(t, repo, newFakeStore(), successMedia(), fake)
		w.obs = m
		runOnce(t, w, fake, jobMessageBytes(t, 42))

		text := scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_processed_total{outcome="failed"} 1`,
			`worker_loop_errors_total{stage="process"} 1`,
			`worker_inflight 0`,
		)
	})
}

func TestTranscodeWorkerLoopErrorsAndStructuredLogs(t *testing.T) {
	t.Run("mark errors", func(t *testing.T) {
		m := workerobs.New(nil)
		media := successMedia()
		readyRepo := &fakeRepo{claim: testClaimed(nil), markErr: errors.New("mark boom")}
		w := newTestWorker(t, readyRepo, newFakeStore(), media, kafkatest.New())
		w.obs = m
		if err := w.process(context.Background(), testClaimed(nil)); err == nil {
			t.Fatal("MarkReady 失败应返回错误")
		}
		text := scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_loop_errors_total{stage="mark"} 1`,
			`worker_processed_total{outcome="success"} 0`,
		)

		failRepo := &fakeRepo{claim: testClaimed(nil), failErr: errors.New("fail boom")}
		media2 := successMedia()
		media2.transcodeErr = errors.New("ffmpeg 失败")
		w2 := newTestWorker(t, failRepo, newFakeStore(), media2, kafkatest.New())
		w2.obs = m
		if err := w2.process(context.Background(), testClaimed(nil)); err == nil {
			t.Fatal("FailJob 写回失败应返回错误")
		}
		text = scrapeTranscodeMetrics(t, m)
		mustContainTranscodeMetric(t, text,
			`worker_loop_errors_total{stage="mark"} 2`,
		)
	})

	t.Run("structured success logs", func(t *testing.T) {
		m := workerobs.New(nil)
		var buf bytes.Buffer
		repo := &fakeRepo{claim: testClaimed(nil)}
		fake := kafkatest.New()
		w := newTestWorker(t, repo, newFakeStore(), successMedia(), fake)
		w.log = slog.New(slog.NewJSONHandler(&buf, nil))
		w.obs = m
		runOnce(t, w, fake, jobMessageBytes(t, 42))

		logs := buf.String()
		for _, want := range []string{
			`"msg":"转码完成"`,
			`"event":"transcode_ready"`,
			`"outcome":"success"`,
			`"worker_id":"worker-test"`,
			`"job_id":9`,
			`"file_id":42`,
			`"attempt":1`,
		} {
			if !strings.Contains(logs, want) {
				t.Fatalf("日志缺少 %q:\n%s", want, logs)
			}
		}
	})
}

func TestTranscodeWorkerConcurrentInflightZero(t *testing.T) {
	m := workerobs.New(nil)
	repo := &fakeRepo{claim: testClaimed(nil)}
	w := newTestWorker(t, repo, newFakeStore(), successMedia(), kafkatest.New())
	w.obs = m
	w.log = slog.New(slog.NewTextHandler(io.Discard, nil))

	const n = 12
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := kafka.Record{
				Topic:  "video.transcode.jobs",
				Value:  []byte(`{"job_id":9,"file_id":42,"attempt":1}`),
				Offset: int64(i),
			}
			if err := w.handle(context.Background(), rec); err != nil {
				t.Errorf("handle: %v", err)
			}
		}()
	}
	wg.Wait()

	text := scrapeTranscodeMetrics(t, m)
	mustContainTranscodeMetric(t, text,
		`worker_processed_total{outcome="success"} 12`,
		`worker_inflight 0`,
		`worker_processing_duration_seconds_count 12`,
	)
}
