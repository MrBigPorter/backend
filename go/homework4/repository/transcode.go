package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"blog/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// transcodeJobPayload 是发给 worker 的任务消息体。
// 只放 job/file/attempt，不放文件名、URL、签名等敏感信息。
type transcodeJobPayload struct {
	JobID   uint   `json:"job_id"`
	FileID  uint   `json:"file_id"`
	Attempt int    `json:"attempt"`
	Reason  string `json:"reason,omitempty"`
}

// StaleRecoveryResult 汇报一轮回收的结果。
type StaleRecoveryResult struct {
	Requeued int // 改回 queued、重新排队的任务数
	Failed   int // 尝试次数耗尽、标 failed 并进 DLQ 的任务数
}

// ClaimedJob 是 worker 抢到的一条任务及对应的文件行。
// File 可能是零值（文件已被删除/查不到），由 worker 判为不可转码。
type ClaimedJob struct {
	Job  models.VideoTranscode
	File models.File
}

// TranscodeResult 是转码成功后要写回 video_transcodes 的结果字段。
type TranscodeResult struct {
	HLSPrefix   string
	PlaylistKey string
	DurationMS  int64
	Width       int
	Height      int
	OutputBytes int64
}

// TranscodeRepository 负责转码任务的状态操作。
type TranscodeRepository interface {
	// RecoverStale 把「processing 且 locked_at 早于 staleAfter」的行当作
	// worker 已崩溃：还能重试的改回 queued 并补发 outbox，次数耗尽的标 failed 进 DLQ。
	RecoverStale(ctx context.Context, staleAfter time.Duration, limit int) (StaleRecoveryResult, error)

	// ClaimJob 条件领取一条任务：queued、未耗尽次数、已到 next_run_at。
	// 命中返回任务与文件；重复消息、退避未到、已被别的 worker 领走都返回 (nil, nil)。
	// 领取成功时 attempts 当场 +1，锁和 worker_id 一并写入。
	ClaimJob(ctx context.Context, fileID uint, workerID string) (*ClaimedJob, error)

	// MarkReady 写回转码结果并置为 ready。只有「仍由本 worker 持有」时才生效。
	MarkReady(ctx context.Context, jobID uint, workerID string, result TranscodeResult) error

	// FailJob 在一个事务里处理失败：
	//   - retryable 且 attempts < max_attempts：改回 queued、写一条带退避的 job outbox；
	//   - 否则：标 failed、写一条 DLQ outbox。
	// 返回是否安排了重试。
	FailJob(ctx context.Context, jobID uint, workerID, errCode string, retryable bool, backoff time.Duration) (bool, error)
}

type transcodeRepository struct {
	db       *gorm.DB
	jobTopic string
	dlqTopic string
}

// 编译期检查：漏写方法时这里直接报错。
var _ TranscodeRepository = (*transcodeRepository)(nil)

// NewTranscodeRepository 注入两个 topic：回收时要写 outbox，
// 但仓库不该 import config，topic 由装配层传进来。
func NewTranscodeRepository(db *gorm.DB, jobTopic, dlqTopic string) TranscodeRepository {
	return &transcodeRepository{db: db, jobTopic: jobTopic, dlqTopic: dlqTopic}
}

func (r *transcodeRepository) ClaimJob(ctx context.Context, fileID uint, workerID string) (*ClaimedJob, error) {
	if fileID == 0 {
		return nil, fmt.Errorf("fileID 必须大于 0")
	}
	if strings.TrimSpace(workerID) == "" {
		return nil, fmt.Errorf("workerID 不能为空")
	}

	var claimed *ClaimedJob
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 一条 UPDATE 同时完成「判断 + 抢占 + attempts+1」：
		//   - status='queued'：重复消息（已 processing/ready）更新 0 行；
		//   - attempts < max_attempts：次数耗尽不再领；
		//   - next_run_at <= now()：退避时间没到不领。
		// RETURNING 把抢到的行直接带回，省一次 SELECT。
		var job models.VideoTranscode
		if err := tx.Raw(`
			UPDATE video_transcodes
			SET status = ?, attempts = attempts + 1,
			    locked_at = now(), worker_id = ?, updated_at = now()
			WHERE file_id = ?
			  AND status = ?
			  AND attempts < max_attempts
			  AND next_run_at <= now()
			RETURNING id, file_id, status, attempts, max_attempts`,
			models.TranscodeStatusProcessing, workerID, fileID, models.TranscodeStatusQueued,
		).Scan(&job).Error; err != nil {
			return fmt.Errorf("领取转码任务 file=%d: %w", fileID, err)
		}
		if job.ID == 0 {
			return nil // 没抢到：重复消息、退避未到或次数耗尽
		}

		// 文件行用来读 bucket/key、content_type 和归属用户；软删除的查不到。
		var file models.File
		err := tx.Where("id = ?", job.FileID).First(&file).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("读取转码文件 %d: %w", job.FileID, err)
		}
		claimed = &ClaimedJob{Job: job, File: file}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

func (r *transcodeRepository) MarkReady(ctx context.Context, jobID uint, workerID string, result TranscodeResult) error {
	if jobID == 0 || strings.TrimSpace(workerID) == "" {
		return fmt.Errorf("jobID 和 workerID 都不能为空")
	}

	res := r.db.WithContext(ctx).
		Model(&models.VideoTranscode{}).
		Where("id = ? AND status = ? AND worker_id = ?", jobID, models.TranscodeStatusProcessing, workerID).
		Updates(map[string]any{
			"status":       models.TranscodeStatusReady,
			"locked_at":    nil,
			"worker_id":    nil,
			"hls_prefix":   result.HLSPrefix,
			"playlist_key": result.PlaylistKey,
			"duration_ms":  result.DurationMS,
			"width":        result.Width,
			"height":       result.Height,
			"output_bytes": result.OutputBytes,
			"error_code":   nil,
			"updated_at":   gorm.Expr("now()"),
		})
	if res.Error != nil {
		return fmt.Errorf("标记转码任务 %d ready: %w", jobID, res.Error)
	}
	if res.RowsAffected != 1 {
		// 正常流程不会发生：stale 阈值大于任务超时，任务还在本 worker 手里。
		// 真发生了说明行已被回收/人工改过，报错让消息重投，不要假装成功。
		return fmt.Errorf("标记转码任务 %d ready: 行已被接管", jobID)
	}
	return nil
}

func (r *transcodeRepository) FailJob(ctx context.Context, jobID uint, workerID, errCode string, retryable bool, backoff time.Duration) (bool, error) {
	if jobID == 0 || strings.TrimSpace(workerID) == "" {
		return false, fmt.Errorf("jobID 和 workerID 都不能为空")
	}
	if strings.TrimSpace(errCode) == "" {
		return false, fmt.Errorf("errCode 不能为空")
	}

	retried := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 锁住本行，读 attempts/max_attempts，决定重试还是终态。
		var row models.VideoTranscode
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status = ? AND worker_id = ?",
				jobID, models.TranscodeStatusProcessing, workerID).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil // 已被 stale 回收或人工接管，不再重复处理
		}
		if err != nil {
			return fmt.Errorf("读取转码任务 %d: %w", jobID, err)
		}

		now := time.Now()
		if retryable && row.Attempts < row.MaxAttempts {
			// 放回队列：清锁，next_run_at 推到退避之后。
			if err := updateJobState(tx, row.ID, workerID, map[string]any{
				"status":      models.TranscodeStatusQueued,
				"locked_at":   nil,
				"worker_id":   nil,
				"next_run_at": now.Add(backoff),
				"error_code":  errCode,
			}); err != nil {
				return err
			}
			// 同事务写 job outbox，到点由 relay 重新发。
			payload, err := marshalTranscodeJob(row, row.Attempts+1, errCode)
			if err != nil {
				return err
			}
			if err := insertOutboxAt(tx, r.jobTopic, row.FileID, payload, now.Add(backoff)); err != nil {
				return err
			}
			retried = true
			return nil
		}

		// 次数耗尽（或不可重试）：终态 + DLQ。
		if err := updateJobState(tx, row.ID, workerID, map[string]any{
			"status":     models.TranscodeStatusFailed,
			"locked_at":  nil,
			"worker_id":  nil,
			"error_code": errCode,
		}); err != nil {
			return err
		}
		payload, err := marshalTranscodeJob(row, row.Attempts, errCode)
		if err != nil {
			return err
		}
		return insertOutboxAt(tx, r.dlqTopic, row.FileID, payload, now)
	})
	if err != nil {
		return false, err
	}
	return retried, nil
}

// updateJobState 更新 job 并保证仍由本 worker 持有，防止误改别人的行。
func updateJobState(tx *gorm.DB, jobID uint, workerID string, updates map[string]any) error {
	updates["updated_at"] = gorm.Expr("now()")
	res := tx.Model(&models.VideoTranscode{}).
		Where("id = ? AND status = ? AND worker_id = ?",
			jobID, models.TranscodeStatusProcessing, workerID).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("更新转码任务 %d: %w", jobID, res.Error)
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("更新转码任务 %d: 行已被接管", jobID)
	}
	return nil
}

func (r *transcodeRepository) RecoverStale(ctx context.Context, staleAfter time.Duration, limit int) (StaleRecoveryResult, error) {
	if staleAfter <= 0 {
		return StaleRecoveryResult{}, fmt.Errorf("staleAfter 必须大于 0")
	}
	if limit <= 0 {
		return StaleRecoveryResult{}, fmt.Errorf("stale 回收 limit 必须大于 0")
	}

	var result StaleRecoveryResult

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 领取超时的 processing 行。
		//
		// FOR UPDATE SKIP LOCKED：多个 relay 实例同时回收时各领各的，
		// 不会有两个人把同一行改两次。
		// make_interval 用参数拼时长，避免把 35m 写死进 SQL。
		//
		// 走 idx_video_transcodes_locked 部分索引（status='processing' 且有 locked_at）。
		var rows []models.VideoTranscode
		if err := tx.Raw(`
			SELECT id, file_id, attempts, max_attempts
			FROM video_transcodes
			WHERE status = ?
			  AND locked_at IS NOT NULL
			  AND locked_at < now() - make_interval(secs => ?)
			ORDER BY id
			LIMIT ?
			FOR UPDATE SKIP LOCKED`,
			models.TranscodeStatusProcessing, staleAfter.Seconds(), limit,
		).Scan(&rows).Error; err != nil {
			return fmt.Errorf("领取超时转码任务: %w", err)
		}

		for _, row := range rows {
			// 还有重试次数：放回队列，让 worker 重新领。
			// 注意这里不加 attempts —— 下一任 worker 的领取语句会加，
			// 这里再加就等于一次崩溃吃掉两次机会。
			if row.Attempts < row.MaxAttempts {
				if err := requeueStale(tx, row); err != nil {
					return err
				}
				// attempt 填「下一次领取后的值」，与 worker 的 attempts+1 对得上。
				payload, err := marshalTranscodeJob(row, row.Attempts+1, "")
				if err != nil {
					return err
				}
				if err := insertOutbox(tx, r.jobTopic, row.FileID, payload); err != nil {
					return err
				}
				result.Requeued++
				continue
			}

			// 次数耗尽：标 failed，发一条 DLQ 消息留档。
			if err := failStale(tx, row); err != nil {
				return err
			}
			payload, err := marshalTranscodeJob(row, row.Attempts, "stale_lock")
			if err != nil {
				return err
			}
			if err := insertOutbox(tx, r.dlqTopic, row.FileID, payload); err != nil {
				return err
			}
			result.Failed++
		}

		// 状态变更和 outbox 在同一个事务：不会出现「改了状态但没发任务」，
		// 也不会出现「发了任务但状态没改」。
		return nil
	})
	if err != nil {
		return StaleRecoveryResult{}, err
	}
	return result, nil
}

// requeueStale 把一行放回队列。
func requeueStale(tx *gorm.DB, row models.VideoTranscode) error {
	// 条件 status='processing' 是防御：行已被锁住，正常不会 0 行；
	// 真被人工改过也不会把 ready 的行改回 queued。
	// locked_at/worker_id 置 NULL，表示「现在没人做」。
	res := tx.Model(&models.VideoTranscode{}).
		Where("id = ? AND status = ?", row.ID, models.TranscodeStatusProcessing).
		Updates(map[string]any{
			"status":      models.TranscodeStatusQueued,
			"locked_at":   nil,
			"worker_id":   nil,
			"next_run_at": gorm.Expr("now()"), // 立即可领
			"updated_at":  gorm.Expr("now()"),
		})
	if res.Error != nil {
		return fmt.Errorf("回收转码任务 %d 为 queued: %w", row.ID, res.Error)
	}
	return nil
}

// failStale 把次数耗尽的行驶向终态。
func failStale(tx *gorm.DB, row models.VideoTranscode) error {
	res := tx.Model(&models.VideoTranscode{}).
		Where("id = ? AND status = ?", row.ID, models.TranscodeStatusProcessing).
		Updates(map[string]any{
			"status":     models.TranscodeStatusFailed,
			"locked_at":  nil,
			"worker_id":  nil,
			"error_code": "stale_lock", // 和 ffmpeg 失败区分开，方便排查
			"updated_at": gorm.Expr("now()"),
		})
	if res.Error != nil {
		return fmt.Errorf("标记转码任务 %d 失败: %w", row.ID, res.Error)
	}
	return nil
}

// marshalTranscodeJob 组装任务消息。
func marshalTranscodeJob(row models.VideoTranscode, attempt int, reason string) ([]byte, error) {
	payload, err := json.Marshal(transcodeJobPayload{
		JobID:   row.ID,
		FileID:  row.FileID,
		Attempt: attempt,
		Reason:  reason,
	})
	if err != nil {
		return nil, fmt.Errorf("序列化转码任务 %d: %w", row.ID, err)
	}
	return payload, nil
}

// insertOutbox 写一行待发布消息。partition_key 用 file_id：
// 同一文件的任务永远进同一个分区，顺序稳定。
func insertOutbox(tx *gorm.DB, topic string, fileID uint, payload []byte) error {
	return insertOutboxAt(tx, topic, fileID, payload, time.Now())
}

// insertOutboxAt 与 insertOutbox 相同，但可以指定 available_at：
// 重试消息要等退避时间到了才让 relay 发。
func insertOutboxAt(tx *gorm.DB, topic string, fileID uint, payload []byte, availableAt time.Time) error {
	row := models.Outbox{
		Topic:        topic,
		PartitionKey: strconv.FormatUint(uint64(fileID), 10),
		Payload:      payload,
		AvailableAt:  availableAt,
	}
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("写 outbox(%s): %w", topic, err)
	}
	return nil
}
