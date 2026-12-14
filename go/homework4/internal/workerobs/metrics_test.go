package workerobs

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics 状态码 = %d", rec.Code)
	}
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatalf("读取指标失败: %v", err)
	}
	return string(body)
}

func TestMetricsStandardContract(t *testing.T) {
	m := New(func() sql.DBStats {
		return sql.DBStats{OpenConnections: 4, InUse: 2, Idle: 2, WaitCount: 3, WaitDuration: time.Second}
	})
	text := scrape(t, m)

	for _, outcome := range allOutcomes {
		want := fmt.Sprintf(`worker_processed_total{outcome=%q} 0`, outcome)
		if !strings.Contains(text, want) {
			t.Fatalf("缺少预置 outcome 序列 %q\n%s", want, text)
		}
	}
	for _, stage := range allStages {
		want := fmt.Sprintf(`worker_loop_errors_total{stage=%q} 0`, stage)
		if !strings.Contains(text, want) {
			t.Fatalf("缺少预置 stage 序列 %q", want)
		}
	}
	for _, kind := range allStaleKinds {
		want := fmt.Sprintf(`worker_stale_recovered_total{kind=%q} 0`, kind)
		if !strings.Contains(text, want) {
			t.Fatalf("缺少预置 stale kind 序列 %q", want)
		}
	}
	for _, want := range []string{
		"worker_processing_duration_seconds_bucket",
		`worker_processing_duration_seconds_bucket{le="1800"}`,
		"worker_inflight 0",
		"worker_heartbeat_timestamp_seconds 0",
		"db_pool_open_connections 4",
		"db_pool_in_use_connections 2",
		"db_pool_idle_connections 2",
		"db_pool_wait_count_total 3",
		"db_pool_wait_duration_seconds_total 1",
		"go_goroutines",
		"process_cpu_seconds_total",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q", want)
		}
	}
}

func TestMetricsEnumsAndAccessors(t *testing.T) {
	m := New(nil)
	m.RecordOutcome(OutcomeSuccess)
	m.RecordOutcome(OutcomeRetry)
	m.RecordOutcome("bogus-outcome")
	m.RecordLoopError(StagePublish)
	m.RecordLoopError("bogus-stage")
	m.AddStaleRecovered(StaleTranscode, 2)
	m.AddStaleRecovered("bogus-kind", 3)
	m.ObserveProcessing(0.25)
	m.SetHeartbeat(123)
	m.InflightDec() // 不应降到负数

	text := scrape(t, m)
	for _, want := range []string{
		`worker_processed_total{outcome="success"} 1`,
		`worker_processed_total{outcome="retry"} 1`,
		`worker_processed_total{outcome="dlq"} 0`,
		`worker_loop_errors_total{stage="publish"} 1`,
		`worker_stale_recovered_total{kind="transcode"} 2`,
		"worker_inflight 0",
		"worker_heartbeat_timestamp_seconds 123",
		"worker_processing_duration_seconds_count 1",
		`worker_processing_duration_seconds_bucket{le="0.25"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"bogus-outcome", "bogus-stage", "bogus-kind", "worker_id="} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("不应出现标签/值 %q\n%s", forbidden, text)
		}
	}
}

func TestMetricsConcurrentInflightAndCounts(t *testing.T) {
	m := New(nil)
	const workers = 40
	const perWorker = 25

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				m.InflightInc()
				if m.Inflight() <= 0 {
					t.Errorf("inflight 在业务执行期间应大于 0")
				}
				m.RecordOutcome(OutcomeSuccess)
				m.RecordLoopError(StageProcess)
				m.ObserveProcessing(0.01)
				m.InflightDec()
			}
		}()
	}
	wg.Wait()

	if got := m.Inflight(); got != 0 {
		t.Fatalf("并发结束后 inflight = %d，期望 0", got)
	}
	text := scrape(t, m)
	wantSuccess := fmt.Sprintf(`worker_processed_total{outcome="success"} %d`, workers*perWorker)
	wantErr := fmt.Sprintf(`worker_loop_errors_total{stage="process"} %d`, workers*perWorker)
	for _, want := range []string{wantSuccess, wantErr, "worker_inflight 0"} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q", want)
		}
	}
}

func TestMetricsLabelAllowlistAndNoSensitiveStrings(t *testing.T) {
	m := New(nil)
	m.RecordOutcome(OutcomeSuccess)
	m.RecordLoopError(StageSend)
	m.AddStaleRecovered(StaleDelivery, 1)
	m.SetHeartbeat(1000)
	text := scrape(t, m)

	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "worker_") {
			continue
		}
		// 检查标签名与标签值都仅出现约定低基数集合。
		for _, match := range regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="([^"]*)"`).FindAllStringSubmatch(line, -1) {
			name, value := match[1], match[2]
			switch name {
			case "outcome":
				if !validOutcome(value) {
					t.Fatalf("未允许 outcome 值 %q: %s", value, line)
				}
			case "stage":
				if !validStage(value) {
					t.Fatalf("未允许 stage 值 %q: %s", value, line)
				}
			case "kind":
				if !validStaleKind(value) {
					t.Fatalf("未允许 kind 值 %q: %s", value, line)
				}
			case "scope":
				if !validScope(value) {
					t.Fatalf("未允许 scope 值 %q: %s", value, line)
				}
			case "le":
			default:
				t.Fatalf("worker 指标出现未允许标签 %q: %s", name, line)
			}
		}
		for _, forbidden := range []string{"alice@example.com", "delivery_id=", "job_id=", "file_id=", "token=", "password=", "event_id="} {
			if strings.Contains(line, forbidden) {
				t.Fatalf("worker 指标出现敏感内容 %q: %s", forbidden, line)
			}
		}
	}
}
