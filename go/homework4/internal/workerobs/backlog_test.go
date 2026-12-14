package workerobs

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"blog/migrations"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const workerObsTestSchema = "workerobs_test"

func newWorkerObsDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过积压 SQL 集成测试")
	}

	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if _, err := admin.Exec("DROP SCHEMA IF EXISTS " + workerObsTestSchema + " CASCADE"); err != nil {
		t.Fatalf("清理测试 schema 失败: %v", err)
	}
	if _, err := admin.Exec("CREATE SCHEMA " + workerObsTestSchema); err != nil {
		t.Fatalf("创建测试 schema 失败: %v", err)
	}
	_ = admin.Close()

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", workerObsTestSchema)
	u.RawQuery = q.Encode()

	if err := migrations.Up(u.String()); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		if admin, err := sql.Open("pgx", dsn); err == nil {
			_, _ = admin.Exec("DROP SCHEMA IF EXISTS " + workerObsTestSchema + " CASCADE")
			_ = admin.Close()
		}
	})
	return db
}

func insertTestUser(t *testing.T, db *sql.DB, suffix string) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(`
		INSERT INTO users (username, email, password, nickname)
		VALUES ($1, $2, $3, $4) RETURNING id`,
		"u"+suffix, "u"+suffix+"@example.com", "hash-"+suffix, "nick"+suffix,
	).Scan(&id)
	if err != nil {
		t.Fatalf("插入测试用户失败: %v", err)
	}
	return id
}

func insertTestFile(t *testing.T, db *sql.DB, userID int64, suffix string) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(`
		INSERT INTO files (user_id, purpose, status, incoming_key, final_bucket, final_key,
		                   original_name, content_type, size_bytes)
		VALUES ($1, 'attachment', 'ready', $2, 'private', $3, 'v.mp4', 'video/mp4', 1024)
		RETURNING id`,
		userID, "incoming/"+suffix, "files/"+suffix,
	).Scan(&id)
	if err != nil {
		t.Fatalf("插入测试文件失败: %v", err)
	}
	return id
}

func TestSampleOutboxBacklogEmptyAndBoundaries(t *testing.T) {
	db := newWorkerObsDB(t)
	ctx := context.Background()

	got, err := SampleOutboxBacklog(ctx, db)
	if err != nil {
		t.Fatalf("空表采样失败: %v", err)
	}
	for name, want := range map[string]float64{
		"outbox_pending_count":          0,
		"outbox_due_count":              0,
		"outbox_oldest_due_age_seconds": 0,
		"outbox_max_pending_attempts":   0,
	} {
		if got[name] != want {
			t.Fatalf("空表 %s = %v，期望 %v", name, got[name], want)
		}
	}

	// 3 条已到期（超过 2 分钟），1 条未来到期，1 条已发布；payload 放敏感内容确认不泄漏到指标。
	for i, attempts := range []int{2, 4, 11} {
		if _, err := db.Exec(`
			INSERT INTO outbox (topic, partition_key, payload, available_at, attempts, last_error)
			VALUES ('video.transcode.jobs', $1, $2, now() - interval '2 minutes', $3, 'secret-error')`,
			fmt.Sprintf("%d", i), fmt.Sprintf(`{"secret":"token-%d"}`, i), attempts,
		); err != nil {
			t.Fatalf("插入 outbox 行失败: %v", err)
		}
	}
	if _, err := db.Exec(`
		INSERT INTO outbox (topic, partition_key, payload, available_at, attempts)
		VALUES ('notification.email', '7', '{}', now() + interval '10 minutes', 99)`); err != nil {
		t.Fatalf("插入未来 outbox 行失败: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO outbox (topic, partition_key, payload, available_at, published_at, attempts)
		VALUES ('notification.email', '7', '{}', now() - interval '1 hour', now(), 50)`); err != nil {
		t.Fatalf("插入已发布 outbox 行失败: %v", err)
	}

	got, err = SampleOutboxBacklog(ctx, db)
	if err != nil {
		t.Fatalf("采样失败: %v", err)
	}
	if got["outbox_pending_count"] != 4 {
		t.Fatalf("pending = %v，期望 4", got["outbox_pending_count"])
	}
	if got["outbox_due_count"] != 3 {
		t.Fatalf("due = %v，期望 3", got["outbox_due_count"])
	}
	if got["outbox_max_pending_attempts"] != 99 {
		t.Fatalf("max attempts = %v，期望 99（含未来到期 pending）", got["outbox_max_pending_attempts"])
	}
	if got["outbox_oldest_due_age_seconds"] < 115 || got["outbox_oldest_due_age_seconds"] > 130 {
		t.Fatalf("oldest age = %v，期望约 120s", got["outbox_oldest_due_age_seconds"])
	}
}

func TestSampleMailBacklogBoundaries(t *testing.T) {
	db := newWorkerObsDB(t)
	ctx := context.Background()

	got, err := SampleMailBacklog(ctx, db, 2*time.Minute)
	if err != nil {
		t.Fatalf("空表采样失败: %v", err)
	}
	for _, name := range []string{
		"mail_deliveries_pending_count", "mail_deliveries_due_count",
		"mail_deliveries_processing_count", "mail_deliveries_stale_count",
		"mail_deliveries_oldest_due_age_seconds",
	} {
		if got[name] != 0 {
			t.Fatalf("空表 %s = %v，期望 0", name, got[name])
		}
	}

	userID := insertTestUser(t, db, "mail")
	insert := func(eventID, status string, nextRunAt time.Duration, lockedAgo *time.Duration, email, data string) {
		t.Helper()
		var locked any
		if lockedAgo != nil {
			locked = fmt.Sprintf("%s", time.Now().Add(-*lockedAgo).Format(time.RFC3339Nano))
		}
		_, err := db.Exec(`
			INSERT INTO notification_deliveries
			  (event_id, event_type, user_id, recipient_email, template_data, status,
			   attempts, max_attempts, next_run_at, locked_at, last_error)
			VALUES ($1, 'register_welcome', $2, $3, $4, $5, 1, 4,
			        now() + make_interval(secs => $6), $7, 'secret-last-error')`,
			eventID, userID, email, data, status, nextRunAt.Seconds(), locked,
		)
		if err != nil {
			t.Fatalf("插入投递行 %s 失败: %v", eventID, err)
		}
	}
	old := 10 * time.Minute
	fresh := time.Second
	insert("due", "pending", -30*time.Second, nil, "alice@example.com", `{"nickname":"alice"}`)
	insert("future", "pending", 5*time.Minute, nil, "bob@example.com", `{}`)
	insert("processing-fresh", "processing", 0, &fresh, "carol@example.com", `{}`)
	insert("processing-stale", "processing", 0, &old, "dave@example.com", `{}`)
	insert("sent", "sent", -time.Hour, nil, "eve@example.com", `{}`)
	insert("failed", "failed", -time.Hour, nil, "frank@example.com", `{}`)

	got, err = SampleMailBacklog(ctx, db, 2*time.Minute)
	if err != nil {
		t.Fatalf("采样失败: %v", err)
	}
	checks := map[string]float64{
		"mail_deliveries_pending_count":    2,
		"mail_deliveries_due_count":        1,
		"mail_deliveries_processing_count": 2,
		"mail_deliveries_stale_count":      1,
	}
	for name, want := range checks {
		if got[name] != want {
			t.Fatalf("%s = %v，期望 %v", name, got[name], want)
		}
	}
	if got["mail_deliveries_oldest_due_age_seconds"] < 25 ||
		got["mail_deliveries_oldest_due_age_seconds"] > 40 {
		t.Fatalf("oldest age = %v，期望约 30s", got["mail_deliveries_oldest_due_age_seconds"])
	}
	if math.IsNaN(got["mail_deliveries_due_count"]) {
		t.Fatal("gauge 不应为 NaN")
	}
}

func TestSampleTranscodeBacklogBoundaries(t *testing.T) {
	db := newWorkerObsDB(t)
	ctx := context.Background()

	got, err := SampleTranscodeBacklog(ctx, db, 5*time.Minute)
	if err != nil {
		t.Fatalf("空表采样失败: %v", err)
	}
	for _, name := range []string{
		"transcode_jobs_queued_count", "transcode_jobs_due_count",
		"transcode_jobs_processing_count", "transcode_jobs_stale_count",
		"transcode_jobs_oldest_due_age_seconds",
	} {
		if got[name] != 0 {
			t.Fatalf("空表 %s = %v，期望 0", name, got[name])
		}
	}

	userID := insertTestUser(t, db, "transcode")
	old := 10 * time.Minute
	fresh := time.Second
	insert := func(suffix, status string, nextRunAt time.Duration, lockedAgo *time.Duration) {
		t.Helper()
		fileID := insertTestFile(t, db, userID, suffix)
		var locked any
		if lockedAgo != nil {
			locked = time.Now().Add(-*lockedAgo).Format(time.RFC3339Nano)
		}
		_, err := db.Exec(`
			INSERT INTO video_transcodes (file_id, status, next_run_at, locked_at)
			VALUES ($1, $2, now() + make_interval(secs => $3), $4)`,
			fileID, status, nextRunAt.Seconds(), locked,
		)
		if err != nil {
			t.Fatalf("插入转码任务 %s 失败: %v", suffix, err)
		}
	}
	insert("q1", "queued", -60*time.Second, nil)
	insert("q2", "queued", -2*time.Minute, nil)
	insert("q-future", "queued", 5*time.Minute, nil)
	insert("p-fresh", "processing", 0, &fresh)
	insert("p-stale", "processing", 0, &old)

	got, err = SampleTranscodeBacklog(ctx, db, 5*time.Minute)
	if err != nil {
		t.Fatalf("采样失败: %v", err)
	}
	checks := map[string]float64{
		"transcode_jobs_queued_count":     3,
		"transcode_jobs_due_count":        2,
		"transcode_jobs_processing_count": 2,
		"transcode_jobs_stale_count":      1,
	}
	for name, want := range checks {
		if got[name] != want {
			t.Fatalf("%s = %v，期望 %v", name, got[name], want)
		}
	}
	if got["transcode_jobs_oldest_due_age_seconds"] < 115 ||
		got["transcode_jobs_oldest_due_age_seconds"] > 130 {
		t.Fatalf("oldest age = %v，期望约 120s", got["transcode_jobs_oldest_due_age_seconds"])
	}
}

func explainQuery(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启 EXPLAIN 事务失败: %v", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatalf("关闭 seqscan 失败: %v", err)
	}
	rows, err := tx.Query("EXPLAIN (COSTS OFF) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN 失败: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("读取 EXPLAIN 失败: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("EXPLAIN 结果错误: %v", err)
	}
	return strings.Join(lines, "\n")
}

// 数据量：≥100 行跨状态积压，核对聚合值、告警阈值与查询计划索引使用。
func TestBacklogVolumeValuesThresholdsAndExplain(t *testing.T) {
	db := newWorkerObsDB(t)
	ctx := context.Background()

	// outbox：60 条已到期（等待约 2 分钟）+ 60 条未来到期。
	for i := 0; i < 120; i++ {
		offset := "-2 minutes"
		attempts := i + 1
		if i >= 60 {
			offset = "+10 minutes"
			attempts = 0
		}
		if _, err := db.Exec(`
			INSERT INTO outbox (topic, partition_key, payload, available_at, attempts)
			VALUES ('notification.email', $1, '{}', now() + $2::interval, $3)`,
			fmt.Sprintf("%d", i), offset, attempts,
		); err != nil {
			t.Fatalf("插入批量 outbox 失败: %v", err)
		}
	}

	userID := insertTestUser(t, db, "volume")
	// mail：115 pending（110 due、5 未来）+ 12 processing（8 stale、4 fresh）+ 8 终态。
	for i := 0; i < 135; i++ {
		status := "pending"
		nextOffset := "-45 seconds"
		var locked any
		switch {
		case i < 110:
		case i < 115:
			nextOffset = "+10 minutes"
		case i < 123:
			status = "processing"
			nextOffset = "0 seconds"
			locked = time.Now().Add(-10 * time.Minute).Format(time.RFC3339Nano)
		case i < 127:
			status = "processing"
			nextOffset = "0 seconds"
			locked = time.Now().Add(-5 * time.Second).Format(time.RFC3339Nano)
		case i < 132:
			status = "sent"
			nextOffset = "-1 hour"
		default:
			status = "failed"
			nextOffset = "-1 hour"
		}
		if _, err := db.Exec(`
			INSERT INTO notification_deliveries
			  (event_id, event_type, user_id, recipient_email, template_data, status,
			   attempts, max_attempts, next_run_at, locked_at)
			VALUES ($1, 'register_welcome', $2, 'u@example.com', '{}', $3,
			        1, 4, now() + $4::interval, $5)`,
			fmt.Sprintf("volume:%d", i), userID, status, nextOffset, locked,
		); err != nil {
			t.Fatalf("插入批量投递失败: %v", err)
		}
	}

	// transcode：40 queued（30 due、10 未来）+ 20 processing（15 stale、5 fresh）。
	for i := 0; i < 60; i++ {
		fileID := insertTestFile(t, db, userID, fmt.Sprintf("vol%d", i))
		status := "queued"
		nextOffset := "-2 minutes"
		var locked any
		switch {
		case i < 30:
		case i < 40:
			nextOffset = "+10 minutes"
		case i < 55:
			status = "processing"
			nextOffset = "0 seconds"
			locked = time.Now().Add(-10 * time.Minute).Format(time.RFC3339Nano)
		default:
			status = "processing"
			nextOffset = "0 seconds"
			locked = time.Now().Add(-5 * time.Second).Format(time.RFC3339Nano)
		}
		if _, err := db.Exec(`
			INSERT INTO video_transcodes (file_id, status, next_run_at, locked_at)
			VALUES ($1, $2, now() + $3::interval, $4)`,
			fileID, status, nextOffset, locked,
		); err != nil {
			t.Fatalf("插入批量转码任务失败: %v", err)
		}
	}

	outbox, err := SampleOutboxBacklog(ctx, db)
	if err != nil {
		t.Fatalf("outbox 采样失败: %v", err)
	}
	if outbox["outbox_pending_count"] != 120 || outbox["outbox_due_count"] != 60 ||
		outbox["outbox_max_pending_attempts"] != 60 {
		t.Fatalf("outbox 聚合值不符: %v", outbox)
	}
	if outbox["outbox_oldest_due_age_seconds"] < 110 ||
		outbox["outbox_oldest_due_age_seconds"] > 140 {
		t.Fatalf("outbox oldest age = %v，期望约 120s", outbox["outbox_oldest_due_age_seconds"])
	}
	if !(outbox["outbox_due_count"] > 100 || outbox["outbox_oldest_due_age_seconds"] > 60) {
		t.Fatalf("outbox 应满足告警阈值: %v", outbox)
	}

	mail := func() map[string]float64 {
		got, err := SampleMailBacklog(ctx, db, 2*time.Minute)
		if err != nil {
			t.Fatalf("mail 采样失败: %v", err)
		}
		return got
	}()
	checks := map[string]float64{
		"mail_deliveries_pending_count":    115,
		"mail_deliveries_due_count":        110,
		"mail_deliveries_processing_count": 12,
		"mail_deliveries_stale_count":      8,
	}
	for name, want := range checks {
		if mail[name] != want {
			t.Fatalf("%s = %v，期望 %v", name, mail[name], want)
		}
	}
	if mail["mail_deliveries_oldest_due_age_seconds"] < 35 ||
		mail["mail_deliveries_oldest_due_age_seconds"] > 60 {
		t.Fatalf("mail oldest age = %v，期望约 45s", mail["mail_deliveries_oldest_due_age_seconds"])
	}
	if !(mail["mail_deliveries_due_count"] > 100 || mail["mail_deliveries_oldest_due_age_seconds"] > 120) {
		t.Fatalf("mail 应满足告警阈值: %v", mail)
	}

	transcode, err := SampleTranscodeBacklog(ctx, db, 5*time.Minute)
	if err != nil {
		t.Fatalf("transcode 采样失败: %v", err)
	}
	tChecks := map[string]float64{
		"transcode_jobs_queued_count":     40,
		"transcode_jobs_due_count":        30,
		"transcode_jobs_processing_count": 20,
		"transcode_jobs_stale_count":      15,
	}
	for name, want := range tChecks {
		if transcode[name] != want {
			t.Fatalf("%s = %v，期望 %v", name, transcode[name], want)
		}
	}
	if transcode["transcode_jobs_oldest_due_age_seconds"] < 110 ||
		transcode["transcode_jobs_oldest_due_age_seconds"] > 140 {
		t.Fatalf("transcode oldest age = %v，期望约 120s", transcode["transcode_jobs_oldest_due_age_seconds"])
	}
	if !(transcode["transcode_jobs_due_count"] > 20 || transcode["transcode_jobs_oldest_due_age_seconds"] > 600) {
		t.Fatalf("transcode 应满足告警阈值: %v", transcode)
	}

	// 查询计划：数据量下确认聚合查询可走既有索引/可接受路径（不新增迁移）。
	outboxPlan := explainQuery(t, db, outboxBacklogQuery)
	t.Logf("outbox backlog EXPLAIN:\n%s", outboxPlan)
	if !strings.Contains(outboxPlan, "idx_outbox_pending") {
		t.Fatalf("outbox 查询计划未使用 idx_outbox_pending:\n%s", outboxPlan)
	}
	mailPlan := explainQuery(t, db, mailBacklogQuery, (2 * time.Minute).Seconds())
	t.Logf("mail backlog EXPLAIN:\n%s", mailPlan)
	if !strings.Contains(mailPlan, "idx_notification_deliveries_") {
		t.Fatalf("mail 查询计划未使用通知投递既有索引:\n%s", mailPlan)
	}
	transcodePlan := explainQuery(t, db, transcodeBacklogQuery, (5 * time.Minute).Seconds())
	t.Logf("transcode backlog EXPLAIN:\n%s", transcodePlan)
	if !strings.Contains(transcodePlan, "idx_video_transcodes_") {
		t.Fatalf("transcode 查询计划未使用转码任务既有索引:\n%s", transcodePlan)
	}
}

// 异常故障：数据库连接断开后采样返回错误，sampler 置 NaN 并计数，同时 scrape 仍返回。
func TestBacklogSamplerDBFailureSetsNaNAndScrapeStaysAvailable(t *testing.T) {
	db := newWorkerObsDB(t)
	_ = db.Close()

	for name, sample := range map[string]func(context.Context, *sql.DB) (map[string]float64, error){
		"outbox": func(ctx context.Context, db *sql.DB) (map[string]float64, error) {
			return SampleOutboxBacklog(ctx, db)
		},
		"mail": func(ctx context.Context, db *sql.DB) (map[string]float64, error) {
			return SampleMailBacklog(ctx, db, time.Minute)
		},
		"transcode": func(ctx context.Context, db *sql.DB) (map[string]float64, error) {
			return SampleTranscodeBacklog(ctx, db, 5*time.Minute)
		},
	} {
		if _, err := sample(context.Background(), db); err == nil {
			t.Fatalf("%s 在数据库关闭后应返回错误", name)
		}
	}

	m := New(nil)
	s, err := NewMailSampler(m, db, time.Minute, WithSamplerLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err != nil {
		t.Fatalf("NewMailSampler: %v", err)
	}
	start := time.Now()
	s.SampleOnce(context.Background())
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("DB 故障采样耗时 %v，不应拖垮调用方", elapsed)
	}
	text := scrape(t, m)
	for _, want := range []string{
		"mail_deliveries_due_count NaN",
		`worker_backlog_sample_errors_total{scope="mail"} 1`,
		`worker_backlog_sample_timestamp_seconds{scope="mail"} 0`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("/metrics 缺少 %q:\n%s", want, text)
		}
	}
}

func TestBacklogQueriesDoNotReadSensitiveColumns(t *testing.T) {
	queries := map[string]string{
		"outbox":    outboxBacklogQuery,
		"mail":      mailBacklogQuery,
		"transcode": transcodeBacklogQuery,
	}
	for scope, q := range queries {
		lower := strings.ToLower(q)
		for _, col := range []string{"payload", "last_error", "recipient_email", "template_data", "hls_prefix", "playlist_key"} {
			if strings.Contains(lower, col) {
				t.Fatalf("%s 查询不应读取列 %s:\n%s", scope, col, q)
			}
		}
	}
}
