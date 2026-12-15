package metrics

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"blog/pkg/eventqueue"
)

// scrapeMetrics 抓取一次 /metrics 文本，供各测试断言输出。
func scrapeMetrics(t *testing.T, m *Metrics) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics 状态码 = %d，期望 200", rec.Code)
	}
	body, err := io.ReadAll(rec.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	return string(body)
}

// TestMetricsHandlerServesRegistry 验证 /metrics 能输出库自带的 Go 与进程指标。
func TestMetricsHandlerServesRegistry(t *testing.T) {
	m := New(nil, nil)
	m.ObserveRequest("GET", "/healthz", "200", 0.01)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics 状态码 = %d，期望 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("Content-Type = %q，期望包含 text/plain", ct)
	}
	text := scrapeMetrics(t, m)
	for _, want := range []string{"http_requests_total", "go_goroutines", "go_memstats_alloc_bytes", "process_cpu_seconds_total"} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 响应缺少指标 %q", want)
		}
	}
}

// TestMetricsObserveRequest 验证 ObserveRequest 会更新请求计数与耗时分位数统计。
func TestMetricsObserveRequest(t *testing.T) {
	m := New(nil, nil)
	m.ObserveRequest("GET", "/api/v1/posts/:id", "200", 0.01)
	m.ObserveRequest("GET", "/api/v1/posts/:id", "200", 0.02)
	m.ObserveRequest("POST", "/api/v1/posts", "500", 0.5)

	text := scrapeMetrics(t, m)
	checks := []*regexp.Regexp{
		regexp.MustCompile(`http_requests_total\{[^}]*method="GET"[^}]*route="/api/v1/posts/:id"[^}]*status="200"[^}]*\} 2`),
		regexp.MustCompile(`http_requests_total\{[^}]*method="POST"[^}]*route="/api/v1/posts"[^}]*status="500"[^}]*\} 1`),
		regexp.MustCompile(`http_request_duration_seconds_count\{[^}]*method="GET"[^}]*route="/api/v1/posts/:id"[^}]*\} 2`),
	}
	for _, re := range checks {
		if !re.MatchString(text) {
			t.Fatalf("/metrics 输出缺少匹配 %s 的行\n实际输出:\n%s", re, text)
		}
	}
}

// TestMetricsInflightGauge 验证在途请求 gauge 能随 Inc/Dec 增减。
func TestMetricsInflightGauge(t *testing.T) {
	m := New(nil, nil)

	m.InflightInc()
	m.InflightInc()
	if text := scrapeMetrics(t, m); !strings.Contains(text, "http_inflight_requests 2") {
		t.Fatalf("两次 Inc 后应看到 http_inflight_requests 2，实际:\n%s", text)
	}

	m.InflightDec()
	if text := scrapeMetrics(t, m); !strings.Contains(text, "http_inflight_requests 1") {
		t.Fatalf("一次 Dec 后应看到 http_inflight_requests 1，实际:\n%s", text)
	}

	m.InflightDec()
	if text := scrapeMetrics(t, m); !strings.Contains(text, "http_inflight_requests 0") {
		t.Fatalf("两次 Dec 后应看到 http_inflight_requests 0，实际:\n%s", text)
	}
}

// TestMetricsNewRegistriesAreIndependent 验证每次 New 使用独立 registry，
// 多次构造不会因为全局注册表重复注册而 panic。
func TestMetricsNewRegistriesAreIndependent(t *testing.T) {
	first := New(nil, nil)
	second := New(nil, nil)

	if first == second {
		t.Fatal("两次 New 返回了同一个实例")
	}
	if first.registry == second.registry {
		t.Fatal("两次 New 共用了同一个 registry")
	}
}

// TestMetricsRegistryExposesSeries 验证连接池快照与日志丢弃数都被暴露成指标。
func TestMetricsRegistryExposesSeries(t *testing.T) {
	stats := sql.DBStats{
		OpenConnections: 5,
		InUse:           2,
		Idle:            3,
		WaitCount:       7,
		WaitDuration:    1500 * time.Millisecond,
	}
	m := New(
		func() sql.DBStats { return stats },
		func() int64 { return 4 },
	)

	text := scrapeMetrics(t, m)
	for _, want := range []string{
		"db_pool_open_connections 5",
		"db_pool_in_use_connections 2",
		"db_pool_idle_connections 3",
		"db_pool_wait_count_total 7",
		"db_pool_wait_duration_seconds_total 1.5",
		"access_log_dropped_total 4",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 响应缺少 %q\n实际输出:\n%s", want, text)
		}
	}
}

// TestMetricsDroppedCounterFunc 验证 CounterFunc 每次抓取都会重新读取回调的当前值，
// 而不是注册时缓存一次。
func TestMetricsDroppedCounterFunc(t *testing.T) {
	var dropped int64
	m := New(nil, func() int64 { return dropped })

	if text := scrapeMetrics(t, m); !strings.Contains(text, "access_log_dropped_total 0") {
		t.Fatalf("初始丢弃数应为 0，实际:\n%s", text)
	}

	dropped = 3
	if text := scrapeMetrics(t, m); !strings.Contains(text, "access_log_dropped_total 3") {
		t.Fatalf("丢弃数变化后应读到 3，实际:\n%s", text)
	}

	dropped = 10
	if text := scrapeMetrics(t, m); !strings.Contains(text, "access_log_dropped_total 10") {
		t.Fatalf("丢弃数再次变化后应读到 10，实际:\n%s", text)
	}
}

// TestMetricsEventQueueStats 验证事件队列计数与深度指标按抓取时的快照输出。
func TestMetricsEventQueueStats(t *testing.T) {
	stats := eventqueue.Stats{
		Enqueued:       10,
		Processed:      9,
		Retries:        2,
		Failed:         1,
		Duplicates:     3,
		RejectedFull:   4,
		RejectedClosed: 5,
		Abandoned:      2,
		Pending:        6,
		Inflight:       1,
	}
	m := New(nil, nil, func() eventqueue.Stats { return stats })

	text := scrapeMetrics(t, m)
	for _, want := range []string{
		"event_queue_enqueued_total 10",
		"event_queue_processed_total 9",
		"event_queue_retries_total 2",
		"event_queue_failed_total 1",
		"event_queue_duplicates_total 3",
		"event_queue_abandoned_total 2",
		`event_queue_rejected_total{reason="full"} 4`,
		`event_queue_rejected_total{reason="closed"} 5`,
		"event_queue_pending 6",
		"event_queue_inflight 1",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("事件队列指标缺少 %q\n实际输出:\n%s", want, text)
		}
	}

	stats.Processed = 12
	stats.Pending = 0
	stats.Inflight = 0
	text = scrapeMetrics(t, m)
	for _, want := range []string{
		"event_queue_processed_total 12",
		"event_queue_pending 0",
		"event_queue_inflight 0",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("更新快照后缺少 %q\n实际输出:\n%s", want, text)
		}
	}
}
