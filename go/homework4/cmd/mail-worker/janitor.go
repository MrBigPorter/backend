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

	"blog/repository"
)

// runJanitor 在 ctx 取消前一直运行。
func runJanitor(
	ctx context.Context,
	repo repository.NotificationRepository,
	log *slog.Logger,
	staleAfter time.Duration,
	retention time.Duration,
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
			res, err := repo.RecoverStale(ctx, staleAfter, mailStaleBatch)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Error("回收卡死的通知投递失败", "err", err)
				continue
			}
			if res.Requeued > 0 || res.Failed > 0 {
				log.Warn("回收卡死的通知投递",
					"requeued", res.Requeued,
					"failed", res.Failed,
				)
			}

		case <-cleanupTicker.C:
			cleanupTerminal(ctx, repo, log, retention)
		}
	}
}

// cleanupTerminal 分批删除终态记录，直到没有更多过期行或 ctx 取消。
// 每批 1000 条，避免长事务；删除条件只匹配 sent/failed。
func cleanupTerminal(ctx context.Context, repo repository.NotificationRepository, log *slog.Logger, retention time.Duration) {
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
			log.Error("清理终态通知投递失败", "err", err)
			return
		}
		if n == 0 {
			return
		}
		log.Info("清理终态通知投递", "rows", n)
		if n < mailCleanupBatch {
			return
		}
	}
}
