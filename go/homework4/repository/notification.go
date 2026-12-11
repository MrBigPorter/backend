package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"blog/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// NotificationRepository 是 mail-worker 与 janitor 共用的投递状态机。
//
// 所有方法都以 notification_deliveries 的行为唯一真相；写 outbox 的方法
// （Fail、RecoverStale）必须与状态变更处于同一事务，避免「状态改了但没人再触发」。
type NotificationRepository interface {
	// Claim 条件领取一条投递：pending、未耗尽次数、已到 next_run_at。
	// 命中返回任务并把 attempts+1；重复消息、退避未到、已被别人领走都返回 (nil, nil)。
	Claim(ctx context.Context, deliveryID uint, workerID string) (*models.NotificationDelivery, error)

	// MarkSent 把本 worker 持有的投递置为 sent 并记录 sent_at。
	// 行已不归本 worker 时返回错误，不覆盖别人的状态。
	MarkSent(ctx context.Context, deliveryID uint, workerID string) error

	// Fail 在一个事务里处理发送失败：
	//   - retryable 且 attempts < max_attempts：回 pending、写一条退避到点后的延迟 outbox；
	//   - 否则：置 failed、写一条 DLQ outbox。
	// 返回是否安排了重试。
	Fail(ctx context.Context, deliveryID uint, workerID, reason string, retryable bool, backoff time.Duration) (bool, error)

	// RecoverStale 回收 processing 超过 staleAfter 的行（worker 崩溃）：
	// 还有次数的回 pending 并补发 outbox，次数耗尽的置 failed 并发 DLQ。
	RecoverStale(ctx context.Context, staleAfter time.Duration, limit int) (NotificationStaleResult, error)

	// DeleteTerminalBefore 分批删除 updated_at 早于 cutoff 的 sent/failed 行，
	// 返回本次删除行数；pending/processing 永不删除。
	DeleteTerminalBefore(ctx context.Context, cutoff time.Time, batch int) (int, error)
}

// NotificationStaleResult 汇总一次 stale 回收的结果。
type NotificationStaleResult struct {
	Requeued int // 放回队列的条数
	Failed   int // 次数耗尽、转入终态的条数
}

type notification struct {
	db        *gorm.DB
	mailTopic string
	dlqTopic  string
}

// NewNotificationRepository 注入两个 topic：Fail/RecoverStale 写 outbox 时需要，
// 但 repository 不应 import config，topic 由装配层传进来。
func NewNotificationRepository(db *gorm.DB, mailTopic, dlqTopic string) NotificationRepository {
	return &notification{
		db:        db,
		mailTopic: mailTopic,
		dlqTopic:  dlqTopic,
	}
}

func (r *notification) Claim(ctx context.Context, deliveryID uint, workerID string) (*models.NotificationDelivery, error) {
	if deliveryID == 0 {
		return nil, fmt.Errorf("deliveryID 不能为 0")
	}
	if strings.TrimSpace(workerID) == "" {
		return nil, fmt.Errorf("workerID 不能为空")
	}

	// 一条 UPDATE 同时完成「判断 + 抢占 + attempts+1」：
	//   - status='pending'：重复消息（已 processing/sent）更新 0 行；
	//   - attempts < max_attempts：次数耗尽不再领；
	//   - next_run_at <= now()：退避时间没到不领。
	// RETURNING 把抢到的行直接带回，省一次 SELECT。
	row := models.NotificationDelivery{}
	err := r.db.WithContext(ctx).Raw(`
		UPDATE notification_deliveries
		SET status = 'processing', attempts = attempts + 1,
		    locked_at = now(), worker_id = ?
		WHERE id = ?
		  AND status = 'pending'
		  AND attempts < max_attempts
		  AND next_run_at <= now()
		RETURNING *`, workerID, deliveryID).Scan(&row).Error
	if err != nil {
		return nil, fmt.Errorf("领取投递 %d: %w", deliveryID, err)
	}
	if row.ID == 0 {
		return nil, nil // 没抢到：重复消息、退避未到或次数耗尽
	}
	return &row, nil
}

func (r *notification) MarkSent(ctx context.Context, deliveryID uint, workerID string) error {
	if deliveryID == 0 || strings.TrimSpace(workerID) == "" {
		return fmt.Errorf("deliveryID 和 workerID 都不能为空")
	}

	// worker_id + status 两个条件共同防止「慢 worker 回来覆盖别人的状态」。
	res := r.db.WithContext(ctx).
		Model(&models.NotificationDelivery{}).
		Where("id = ? AND worker_id = ? AND status = ?",
			deliveryID, workerID, models.NotificationStatusProcessing).
		Updates(map[string]any{
			"status":     models.NotificationStatusSent,
			"sent_at":    gorm.Expr("now()"),
			"last_error": nil, // 清掉之前重试留下的错误
			"locked_at":  nil,
			"worker_id":  nil,
		})
	if res.Error != nil {
		return fmt.Errorf("标记投递 %d 已发送: %w", deliveryID, res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("投递 %d 已不归 worker %s 持有", deliveryID, workerID)
	}
	return nil
}

func (r *notification) Fail(ctx context.Context, deliveryID uint, workerID, reason string, retryable bool, backoff time.Duration) (bool, error) {
	if deliveryID == 0 || strings.TrimSpace(workerID) == "" {
		return false, fmt.Errorf("deliveryID 和 workerID 都不能为空")
	}
	if strings.TrimSpace(reason) == "" {
		return false, fmt.Errorf("失败原因不能为空")
	}
	if retryable && backoff <= 0 {
		return false, fmt.Errorf("重试退避必须大于 0")
	}

	retried := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 锁住本行读 attempts/max_attempts，决定重试还是进 DLQ。
		var row models.NotificationDelivery
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status = ? AND worker_id = ?",
				deliveryID, models.NotificationStatusProcessing, workerID).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil // 已被 stale 回收或别的 worker 接管，不改别人的行
		}
		if err != nil {
			return fmt.Errorf("读取投递 %d: %w", deliveryID, err)
		}

		payload, err := marshalDeliveryID(row.ID)
		if err != nil {
			return err
		}

		now := time.Now()
		if retryable && row.Attempts < row.MaxAttempts {
			// 回队列：清锁，退避到 next_run_at，并写一条同时间的延迟 outbox。
			nextRunAt := now.Add(backoff)
			if err := updateDeliveryState(tx, row.ID, workerID, map[string]any{
				"status":      models.NotificationStatusPending,
				"last_error":  reason,
				"next_run_at": nextRunAt,
				"locked_at":   nil,
				"worker_id":   nil,
			}); err != nil {
				return err
			}
			if err := insertOutboxAt(tx, r.mailTopic, row.UserID, payload, nextRunAt); err != nil {
				return err
			}
			retried = true
			return nil
		}

		// 次数耗尽或不可重试：终态 + DLQ。
		if err := updateDeliveryState(tx, row.ID, workerID, map[string]any{
			"status":     models.NotificationStatusFailed,
			"last_error": reason,
			"locked_at":  nil,
			"worker_id":  nil,
		}); err != nil {
			return err
		}
		return insertOutboxAt(tx, r.dlqTopic, row.UserID, payload, now)
	})
	if err != nil {
		return false, err
	}
	return retried, nil
}

// updateDeliveryState 更新投递行，并保证仍由本 worker 持有，防止误改别人的行。
func updateDeliveryState(tx *gorm.DB, deliveryID uint, workerID string, updates map[string]any) error {
	updates["updated_at"] = gorm.Expr("now()")
	res := tx.Model(&models.NotificationDelivery{}).
		Where("id = ? AND status = ? AND worker_id = ?",
			deliveryID, models.NotificationStatusProcessing, workerID).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("更新投递 %d: %w", deliveryID, res.Error)
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("更新投递 %d: 行已被接管", deliveryID)
	}
	return nil
}

func (r *notification) RecoverStale(ctx context.Context, staleAfter time.Duration, limit int) (NotificationStaleResult, error) {
	if staleAfter <= 0 {
		return NotificationStaleResult{}, fmt.Errorf("staleAfter 必须大于 0")
	}
	if limit <= 0 {
		return NotificationStaleResult{}, fmt.Errorf("stale 回收 limit 必须大于 0")
	}

	var result NotificationStaleResult

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 领取超时的 processing 行。FOR UPDATE SKIP LOCKED 让多个回收者
		// 各领各的，不会把同一行改两次。
		// 走 idx_notification_deliveries_stale 部分索引（status='processing' 且有 locked_at）。
		var rows []models.NotificationDelivery
		if err := tx.Raw(`
			SELECT id, attempts, max_attempts, user_id
			FROM notification_deliveries
			WHERE status = ?
			  AND locked_at IS NOT NULL
			  AND locked_at < now() - make_interval(secs => ?)
			ORDER BY locked_at
			LIMIT ?
			FOR UPDATE SKIP LOCKED`,
			models.NotificationStatusProcessing, staleAfter.Seconds(), limit,
		).Scan(&rows).Error; err != nil {
			return fmt.Errorf("领取超时投递: %w", err)
		}

		for _, row := range rows {
			payload, err := marshalDeliveryID(row.ID)
			if err != nil {
				return err
			}

			// 还有重试次数：放回队列，让 worker 重新领。
			// 这里不加 attempts —— 下一次 Claim 会加，回收再加等于一次崩溃吃掉两次机会。
			if row.Attempts < row.MaxAttempts {
				if err := requeueStaleDelivery(tx, row); err != nil {
					return err
				}
				// 状态和 outbox 同事务：不会出现「放了队列但没人触发」。
				if err := insertOutbox(tx, r.mailTopic, row.UserID, payload); err != nil {
					return err
				}
				result.Requeued++
				continue
			}

			// 次数耗尽：标 failed，发一条 DLQ 消息留档。
			if err := failStaleDelivery(tx, row); err != nil {
				return err
			}
			if err := insertOutbox(tx, r.dlqTopic, row.UserID, payload); err != nil {
				return err
			}
			result.Failed++
		}
		return nil
	})
	if err != nil {
		return NotificationStaleResult{}, err
	}
	return result, nil
}

// requeueStaleDelivery 把一行放回队列。
// 条件 status='processing' 是防御：行已被锁住，正常不会 0 行；
// 真被人工改过也不会把 sent 的行改回 pending。
func requeueStaleDelivery(tx *gorm.DB, row models.NotificationDelivery) error {
	res := tx.Model(&models.NotificationDelivery{}).
		Where("id = ? AND status = ?", row.ID, models.NotificationStatusProcessing).
		Updates(map[string]any{
			"status":      models.NotificationStatusPending,
			"locked_at":   nil,
			"worker_id":   nil,
			"next_run_at": gorm.Expr("now()"), // 立即可领
			"updated_at":  gorm.Expr("now()"),
		})
	if res.Error != nil {
		return fmt.Errorf("回收投递 %d 为 pending: %w", row.ID, res.Error)
	}
	return nil
}

// failStaleDelivery 把次数耗尽的行驶向终态，last_error 用 stale_lock
// 和真正的发送失败区分开，方便排查。
func failStaleDelivery(tx *gorm.DB, row models.NotificationDelivery) error {
	res := tx.Model(&models.NotificationDelivery{}).
		Where("id = ? AND status = ?", row.ID, models.NotificationStatusProcessing).
		Updates(map[string]any{
			"status":     models.NotificationStatusFailed,
			"locked_at":  nil,
			"worker_id":  nil,
			"updated_at": gorm.Expr("now()"),
			"last_error": "stale_lock",
		})
	if res.Error != nil {
		return fmt.Errorf("标记投递 %d 失败: %w", row.ID, res.Error)
	}
	return nil
}

func (r *notification) DeleteTerminalBefore(ctx context.Context, cutoff time.Time, batch int) (int, error) {
	if batch <= 0 {
		return 0, fmt.Errorf("batch 必须大于 0")
	}
	// 先构建子查询，再把 id 列表交给 DELETE；Postgres 的 DELETE 本身不支持 LIMIT。
	sub := r.db.Model(&models.NotificationDelivery{}).
		Select("id").
		Where("status IN ?", []string{models.NotificationStatusSent, models.NotificationStatusFailed}).
		Where("updated_at < ?", cutoff).
		Limit(batch)
	res := r.db.WithContext(ctx).
		Where("id IN (?)", sub).
		Delete(&models.NotificationDelivery{})
	return int(res.RowsAffected), res.Error
}

// marshalDeliveryID 组装消息体。payload 只带投递 ID：内容、收件人
// 都在表里，worker 领取后回表读取，邮箱和正文不进 Kafka。
func marshalDeliveryID(deliveryID uint) ([]byte, error) {
	payload, err := json.Marshal(map[string]uint{"delivery_id": deliveryID})
	if err != nil {
		return nil, fmt.Errorf("序列化投递 %d: %w", deliveryID, err)
	}
	return payload, nil
}
