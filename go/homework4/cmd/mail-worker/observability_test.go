package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"blog/internal/workerobs"
	"blog/models"
	"blog/pkg/kafka/kafkatest"
	"blog/pkg/mailer"
	"blog/pkg/mailer/mailertest"
	"blog/repository"
)

func scrapeMailMetrics(t *testing.T, m *workerobs.Metrics) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d，期望 200", rec.Code)
	}
	return rec.Body.String()
}

func mustContainMailMetric(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q\n%s", want, text)
		}
	}
}

func TestMailWorkerObservabilityOutcomes(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testDelivery()}
		fake := kafkatest.New()
		w, _ := newTestWorker(t, repo, mailertest.New(), fake)
		w.obs = m
		runOnce(t, w, fake, mailMessageBytes(t, 11))

		text := scrapeMailMetrics(t, m)
		mustContainMailMetric(t, text,
			`worker_processed_total{outcome="success"} 1`,
			`worker_inflight 0`,
			`worker_processing_duration_seconds_count 1`,
		)
		for _, forbidden := range []string{
			"alice@example.com", "delivery_id=", "event_id=", "worker_id=", "token=", "password=", "nickname",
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
		w, _ := newTestWorker(t, repo, mailertest.New(), fake)
		w.obs = m
		runOnce(t, w, fake, mailMessageBytes(t, 11))

		text := scrapeMailMetrics(t, m)
		mustContainMailMetric(t, text,
			`worker_processed_total{outcome="duplicate"} 1`,
			`worker_inflight 0`,
		)
	})

	t.Run("skipped", func(t *testing.T) {
		for name, value := range map[string][]byte{
			"malformed": []byte("not-json"),
			"missing":   []byte(`{"delivery_id":0}`),
		} {
			t.Run(name, func(t *testing.T) {
				m := workerobs.New(nil)
				repo := &fakeRepo{}
				fake := kafkatest.New()
				w, _ := newTestWorker(t, repo, mailertest.New(), fake)
				w.obs = m
				runOnce(t, w, fake, value)

				text := scrapeMailMetrics(t, m)
				mustContainMailMetric(t, text,
					`worker_processed_total{outcome="skipped"} 1`,
					`worker_loop_errors_total{stage="parse"} 1`,
					`worker_inflight 0`,
				)
			})
		}
	})

	t.Run("retry", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testDelivery(func(d *models.NotificationDelivery) {
			d.Attempts = 1
		})}
		fakeMailer := mailertest.New()
		fakeMailer.FailWith(errors.New("smtp 连接超时"))
		fake := kafkatest.New()
		w, _ := newTestWorker(t, repo, fakeMailer, fake)
		w.obs = m
		runOnce(t, w, fake, mailMessageBytes(t, 11))

		text := scrapeMailMetrics(t, m)
		mustContainMailMetric(t, text,
			`worker_processed_total{outcome="retry"} 1`,
			`worker_loop_errors_total{stage="send"} 1`,
			`worker_inflight 0`,
		)
	})

	t.Run("dlq", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testDelivery(func(d *models.NotificationDelivery) {
			d.Attempts = 4
			d.MaxAttempts = 4
		})}
		fakeMailer := mailertest.New()
		fakeMailer.FailWith(errors.New("smtp 连接超时"))
		fake := kafkatest.New()
		w, _ := newTestWorker(t, repo, fakeMailer, fake)
		w.obs = m
		runOnce(t, w, fake, mailMessageBytes(t, 11))

		text := scrapeMailMetrics(t, m)
		mustContainMailMetric(t, text,
			`worker_processed_total{outcome="dlq"} 1`,
			`worker_processed_total{outcome="retry"} 0`,
			`worker_inflight 0`,
		)
	})

	t.Run("failed", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testDelivery()}
		fakeMailer := mailertest.New()
		fakeMailer.FailWith(mailer.Permanent(errors.New("RCPT TO 550 拒绝")))
		fake := kafkatest.New()
		w, _ := newTestWorker(t, repo, fakeMailer, fake)
		w.obs = m
		runOnce(t, w, fake, mailMessageBytes(t, 11))

		text := scrapeMailMetrics(t, m)
		mustContainMailMetric(t, text,
			`worker_processed_total{outcome="failed"} 1`,
			`worker_inflight 0`,
		)
	})

	t.Run("render failed", func(t *testing.T) {
		m := workerobs.New(nil)
		repo := &fakeRepo{claim: testDelivery(func(d *models.NotificationDelivery) {
			d.EventType = "promo_blast"
		})}
		fake := kafkatest.New()
		w, _ := newTestWorker(t, repo, mailertest.New(), fake)
		w.obs = m
		runOnce(t, w, fake, mailMessageBytes(t, 11))

		text := scrapeMailMetrics(t, m)
		mustContainMailMetric(t, text,
			`worker_processed_total{outcome="failed"} 1`,
			`worker_loop_errors_total{stage="process"} 1`,
			`worker_inflight 0`,
		)
	})
}

func TestMailWorkerStructuredLogsAndRedaction(t *testing.T) {
	m := workerobs.New(nil)
	repo := &fakeRepo{claim: testDelivery()}
	fakeMailer := mailertest.New()
	fakeMailer.FailWith(errors.New(
		"smtp 550 alice@example.com token=secret-token-123 password=hunter2 Authorization: Bearer abc.def",
	))

	var buf bytes.Buffer
	w, _ := newTestWorker(t, repo, fakeMailer, kafkatest.New())
	w.log = slog.New(slog.NewJSONHandler(&buf, nil))
	w.obs = m

	if err := w.process(context.Background(), testDelivery()); err != nil {
		t.Fatalf("process 返回错误: %v", err)
	}

	logs := buf.String()
	for _, want := range []string{
		`"event":"mail_failed"`,
		`"outcome":"retry"`,
		`"worker_id":"worker-test"`,
		`"delivery_id":11`,
		`"attempt":1`,
		`a***@example.com`,
		`token=***`,
		`password=***`,
		`Bearer ***`,
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("日志缺少 %q:\n%s", want, logs)
		}
	}
	for _, secret := range []string{
		"alice@example.com", "secret-token-123", "hunter2", "abc.def",
		`"nickname"`, "alice",
	} {
		if strings.Contains(logs, secret) {
			t.Fatalf("日志不应包含 %q:\n%s", secret, logs)
		}
	}

	text := scrapeMailMetrics(t, m)
	for _, forbidden := range []string{
		"alice", "example.com", "secret-token", "hunter2", "abc.def", "worker_id=", "delivery_id=",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("指标不应包含 %q:\n%s", forbidden, text)
		}
	}
}

func TestSanitizeLogReason(t *testing.T) {
	cases := map[string]string{
		"发送失败 bob@example.com":                             "发送失败 b***@example.com",
		"token=abc123 password=pw Authorization: Bearer x": "token=*** password=*** Authorization: Bearer ***",
		"a@b.co alice@example.com":                         "a***@b.co a***@example.com",
	}
	for in, want := range cases {
		if got := sanitizeLogReason(in); got != want {
			t.Fatalf("sanitizeLogReason(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestMailJanitorObservability(t *testing.T) {
	m := workerobs.New(nil)
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))

	repo := &fakeRepo{staleResult: repository.NotificationStaleResult{Requeued: 2, Failed: 1}}
	recoverStaleOnce(context.Background(), repo, log, time.Minute, m)

	text := scrapeMailMetrics(t, m)
	mustContainMailMetric(t, text,
		`worker_stale_recovered_total{kind="delivery"} 3`,
		`worker_loop_errors_total{stage="recover"} 0`,
		`worker_loop_errors_total{stage="cleanup"} 0`,
	)
	for _, want := range []string{
		`"event":"stale_recovered"`,
		`"kind":"delivery"`,
		`"requeued":2`,
		`"failed":1`,
	} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("stale 回收日志缺少 %q:\n%s", want, buf.String())
		}
	}

	repo.staleErr = errors.New("stale boom")
	recoverStaleOnce(context.Background(), repo, log, time.Minute, m)
	text = scrapeMailMetrics(t, m)
	mustContainMailMetric(t, text,
		`worker_stale_recovered_total{kind="delivery"} 3`,
		`worker_loop_errors_total{stage="recover"} 1`,
	)
	if !strings.Contains(buf.String(), `"event":"stale_recover_failed"`) ||
		!strings.Contains(buf.String(), `"stage":"recover"`) {
		t.Fatalf("stale 回收失败日志缺字段:\n%s", buf.String())
	}

	repo.deleteErr = errors.New("cleanup boom")
	cleanupTerminal(context.Background(), repo, log, time.Hour, m)
	text = scrapeMailMetrics(t, m)
	mustContainMailMetric(t, text,
		`worker_loop_errors_total{stage="cleanup"} 1`,
	)
	if !strings.Contains(buf.String(), `"event":"cleanup_failed"`) ||
		!strings.Contains(buf.String(), `"stage":"cleanup"`) {
		t.Fatalf("清理失败日志缺字段:\n%s", buf.String())
	}

	for _, forbidden := range []string{"stale boom", "cleanup boom", "delivery_id=", "worker_id=", "alice"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("指标不应包含 %q:\n%s", forbidden, text)
		}
	}
}
