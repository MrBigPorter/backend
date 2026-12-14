package main

// janitor 是 mail-worker 进程里的后台清理协程，做两件事：
//   - stale 回收：processing 超时的行回 pending，次数耗尽则 failed + DLQ；
//   - 终态清理：按保留期批量删除 sent/failed，pending/processing 永不删。
//
// 两件事都与发送共用 NotificationRepository，状态机只有一份实现。

import (
	"context"
	"log/slog"
	"time"

	"blog/internal/workerobs"
	"blog/repository"
)

func janitorRecordLoopError(obs *workerobs.Metrics, stage string) {
	if obs != nil {
		obs.RecordLoopError(stage)
	}
}

// recoverStaleOnce 执行一次 stale 回收并记录指标/日志。
func recoverStaleOnce(
	ctx context.Context,
	repo repository.NotificationRepository,
	log *slog.Logger,
	staleAfter time.Duration,
	obs *workerobs.Metrics,
) {
	res, err := repo.RecoverStale(ctx, staleAfter, mailStaleBatch)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		janitorRecordLoopError(obs, workerobs.StageRecover)
		log.Error("回收卡死的通知投递失败",
			"event", "stale_recover_failed",
			"stage", workerobs.StageRecover,
			"err", err,
		)
		return
	}
	n := res.Requeued + res.Failed
	if n > 0 {
		if obs != nil {
			obs.AddStaleRecovered(workerobs.StaleDelivery, n)
		}
		log.Warn("回收卡死的通知投递",
			"event", "stale_recovered",
			"kind", workerobs.StaleDelivery,
			"requeued", res.Requeued,
			"failed", res.Failed,
		)
	}
}

// runJanitor 在 ctx 取消前一直运行。
func runJanitor(
	ctx context.Context,
	repo repository.NotificationRepository,
	log *slog.Logger,
	staleAfter time.Duration,
	retention time.Duration,
	obs *workerobs.Metrics,
) {
	staleTicker := time.NewTicker(mailStaleCheckInterval)
	defer staleTicker.Stop()
	cleanupTicker := time.NewTicker(mailCleanupInterval)
	defer cleanupTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case <-staleTicker.C:
			if ctx.Err() != nil {
				return
			}
			recoverStaleOnce(ctx, repo, log, staleAfter, obs)

		case <-cleanupTicker.C:
			cleanupTerminal(ctx, repo, log, retention, obs)
		}
	}
}

// cleanupTerminal 分批删除终态记录，直到没有更多过期行或 ctx 取消。
// 每批 1000 条，避免长事务；删除条件只匹配 sent/failed。
func cleanupTerminal(ctx context.Context, repo repository.NotificationRepository, log *slog.Logger, retention time.Duration, obs *workerobs.Metrics) {
	cutoff := time.Now().Add(-retention)
	for {
		if ctx.Err() != nil {
			return
		}
		n, err := repo.DeleteTerminalBefore(ctx, cutoff, mailCleanupBatch)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			janitorRecordLoopError(obs, workerobs.StageCleanup)
			log.Error("清理终态通知投递失败",
				"event", "cleanup_failed",
				"stage", workerobs.StageCleanup,
				"err", err,
			)
			return
		}
		if n == 0 {
			return
		}
		log.Info("清理终态通知投递",
			"event", "cleanup_completed",
			"rows", n,
		)
		if n < mailCleanupBatch {
			return
		}
	}
}
