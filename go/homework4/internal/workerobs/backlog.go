package workerobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const outboxBacklogQuery = `
SELECT
  count(*)::bigint AS pending,
  count(*) FILTER (WHERE available_at <= now())::bigint AS due,
  COALESCE(EXTRACT(EPOCH FROM max(now() - available_at)
    FILTER (WHERE available_at <= now()))::double precision, 0) AS oldest_due_age_seconds,
  COALESCE(max(attempts)::bigint, 0) AS max_pending_attempts
FROM outbox
WHERE published_at IS NULL`

const mailBacklogQuery = `
WITH pending AS (
  SELECT
    count(*)::bigint AS total,
    count(*) FILTER (WHERE next_run_at <= now())::bigint AS due,
    COALESCE(EXTRACT(EPOCH FROM max(now() - next_run_at)
      FILTER (WHERE next_run_at <= now()))::double precision, 0) AS oldest_due_age_seconds
  FROM notification_deliveries
  WHERE status = 'pending'
), processing AS (
  SELECT
    count(*)::bigint AS total,
    count(*) FILTER (WHERE locked_at IS NOT NULL
      AND locked_at < now() - make_interval(secs => $1))::bigint AS stale
  FROM notification_deliveries
  WHERE status = 'processing'
)
SELECT pending.total, pending.due, processing.total, processing.stale,
       pending.oldest_due_age_seconds
FROM pending, processing`

const transcodeBacklogQuery = `
WITH queued AS (
  SELECT
    count(*)::bigint AS total,
    count(*) FILTER (WHERE next_run_at <= now())::bigint AS due,
    COALESCE(EXTRACT(EPOCH FROM max(now() - next_run_at)
      FILTER (WHERE next_run_at <= now()))::double precision, 0) AS oldest_due_age_seconds
  FROM video_transcodes
  WHERE status = 'queued'
), processing AS (
  SELECT
    count(*)::bigint AS total,
    count(*) FILTER (WHERE locked_at IS NOT NULL
      AND locked_at < now() - make_interval(secs => $1))::bigint AS stale
  FROM video_transcodes
  WHERE status = 'processing'
)
SELECT queued.total, queued.due, processing.total, processing.stale,
       queued.oldest_due_age_seconds
FROM queued, processing`

// SampleOutboxBacklog 用数据库 now() 聚合 outbox 积压；不读取 payload/last_error。
func SampleOutboxBacklog(ctx context.Context, db *sql.DB) (map[string]float64, error) {
	if db == nil {
		return nil, errors.New("数据库连接为空")
	}
	var pending, due, maxAttempts int64
	var oldest float64
	if err := db.QueryRowContext(ctx, outboxBacklogQuery).
		Scan(&pending, &due, &oldest, &maxAttempts); err != nil {
		return nil, fmt.Errorf("查询 outbox 积压: %w", err)
	}
	return map[string]float64{
		"outbox_pending_count":          float64(pending),
		"outbox_due_count":              float64(due),
		"outbox_oldest_due_age_seconds": oldest,
		"outbox_max_pending_attempts":   float64(maxAttempts),
	}, nil
}

// SampleMailBacklog 聚合通知投递积压；不读取 recipient_email/template_data/last_error。
func SampleMailBacklog(ctx context.Context, db *sql.DB, staleLock time.Duration) (map[string]float64, error) {
	if db == nil {
		return nil, errors.New("数据库连接为空")
	}
	if staleLock <= 0 {
		return nil, errors.New("mail stale_lock 必须大于 0")
	}
	var pending, due, processing, stale int64
	var oldest float64
	if err := db.QueryRowContext(ctx, mailBacklogQuery, staleLock.Seconds()).
		Scan(&pending, &due, &processing, &stale, &oldest); err != nil {
		return nil, fmt.Errorf("查询通知投递积压: %w", err)
	}
	return map[string]float64{
		"mail_deliveries_pending_count":          float64(pending),
		"mail_deliveries_due_count":              float64(due),
		"mail_deliveries_processing_count":       float64(processing),
		"mail_deliveries_stale_count":            float64(stale),
		"mail_deliveries_oldest_due_age_seconds": oldest,
	}, nil
}

// SampleTranscodeBacklog 聚合转码任务积压；不新增迁移、不读取 HLS 结果大字段。
func SampleTranscodeBacklog(ctx context.Context, db *sql.DB, staleLock time.Duration) (map[string]float64, error) {
	if db == nil {
		return nil, errors.New("数据库连接为空")
	}
	if staleLock <= 0 {
		return nil, errors.New("transcode stale_lock 必须大于 0")
	}
	var queued, due, processing, stale int64
	var oldest float64
	if err := db.QueryRowContext(ctx, transcodeBacklogQuery, staleLock.Seconds()).
		Scan(&queued, &due, &processing, &stale, &oldest); err != nil {
		return nil, fmt.Errorf("查询转码任务积压: %w", err)
	}
	return map[string]float64{
		"transcode_jobs_queued_count":           float64(queued),
		"transcode_jobs_due_count":              float64(due),
		"transcode_jobs_processing_count":       float64(processing),
		"transcode_jobs_stale_count":            float64(stale),
		"transcode_jobs_oldest_due_age_seconds": oldest,
	}, nil
}

func outboxGauges(m *Metrics) []NamedGauge {
	return []NamedGauge{
		{Name: "outbox_pending_count", Gauge: m.RegisterGauge("outbox_pending_count", "未发布 outbox 行总数。")},
		{Name: "outbox_due_count", Gauge: m.RegisterGauge("outbox_due_count", "已到点但未发布的 outbox 行数。")},
		{Name: "outbox_oldest_due_age_seconds", Gauge: m.RegisterGauge("outbox_oldest_due_age_seconds", "最老到期 outbox 行等待秒数；无到期行为 0。")},
		{Name: "outbox_max_pending_attempts", Gauge: m.RegisterGauge("outbox_max_pending_attempts", "未发布 outbox 行的最大尝试次数；无 pending 行为 0。")},
	}
}

func mailGauges(m *Metrics) []NamedGauge {
	return []NamedGauge{
		{Name: "mail_deliveries_pending_count", Gauge: m.RegisterGauge("mail_deliveries_pending_count", "pending 通知投递总数（含未到退避时间）。")},
		{Name: "mail_deliveries_due_count", Gauge: m.RegisterGauge("mail_deliveries_due_count", "已到点 pending 通知投递数。")},
		{Name: "mail_deliveries_processing_count", Gauge: m.RegisterGauge("mail_deliveries_processing_count", "processing 通知投递数。")},
		{Name: "mail_deliveries_stale_count", Gauge: m.RegisterGauge("mail_deliveries_stale_count", "超过 mail_stale_lock 的 processing 通知投递数。")},
		{Name: "mail_deliveries_oldest_due_age_seconds", Gauge: m.RegisterGauge("mail_deliveries_oldest_due_age_seconds", "最老到期通知投递等待秒数；无到期行为 0。")},
	}
}

func transcodeGauges(m *Metrics) []NamedGauge {
	return []NamedGauge{
		{Name: "transcode_jobs_queued_count", Gauge: m.RegisterGauge("transcode_jobs_queued_count", "queued 转码任务总数。")},
		{Name: "transcode_jobs_due_count", Gauge: m.RegisterGauge("transcode_jobs_due_count", "已到点 queued 转码任务数。")},
		{Name: "transcode_jobs_processing_count", Gauge: m.RegisterGauge("transcode_jobs_processing_count", "processing 转码任务数。")},
		{Name: "transcode_jobs_stale_count", Gauge: m.RegisterGauge("transcode_jobs_stale_count", "超过 transcode_stale_lock 的 processing 转码任务数。")},
		{Name: "transcode_jobs_oldest_due_age_seconds", Gauge: m.RegisterGauge("transcode_jobs_oldest_due_age_seconds", "最老到期转码任务等待秒数；无到期行为 0。")},
	}
}

// NewOutboxSampler 创建 outbox scope 的采样器。
func NewOutboxSampler(m *Metrics, db *sql.DB, opts ...SamplerOption) (*BacklogSampler, error) {
	if db == nil {
		return nil, errors.New("workerobs: 数据库连接不能为空")
	}
	return NewBacklogSampler(m, ScopeOutbox, outboxGauges(m), func(ctx context.Context) (map[string]float64, error) {
		return SampleOutboxBacklog(ctx, db)
	}, opts...)
}

// NewMailSampler 创建 mail scope 的采样器。
func NewMailSampler(m *Metrics, db *sql.DB, staleLock time.Duration, opts ...SamplerOption) (*BacklogSampler, error) {
	if db == nil {
		return nil, errors.New("workerobs: 数据库连接不能为空")
	}
	if staleLock <= 0 {
		return nil, errors.New("workerobs: mail stale_lock 必须大于 0")
	}
	return NewBacklogSampler(m, ScopeMail, mailGauges(m), func(ctx context.Context) (map[string]float64, error) {
		return SampleMailBacklog(ctx, db, staleLock)
	}, opts...)
}

// NewTranscodeSampler 创建 transcode scope 的采样器。
func NewTranscodeSampler(m *Metrics, db *sql.DB, staleLock time.Duration, opts ...SamplerOption) (*BacklogSampler, error) {
	if db == nil {
		return nil, errors.New("workerobs: 数据库连接不能为空")
	}
	if staleLock <= 0 {
		return nil, errors.New("workerobs: transcode stale_lock 必须大于 0")
	}
	return NewBacklogSampler(m, ScopeTranscode, transcodeGauges(m), func(ctx context.Context) (map[string]float64, error) {
		return SampleTranscodeBacklog(ctx, db, staleLock)
	}, opts...)
}
