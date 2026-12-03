package app

import (
	"log/slog"
	"time"

	"blog/pkg/logqueue"
)

// dropReportInterval 是访问日志丢弃计数的上报周期。
// 周期太长，线上丢日志很久才发现；太短，日志噪音大。
const dropReportInterval = 5 * time.Second

// reportDroppedLogs 按固定周期输出累计丢弃的访问日志条数。
// 队列满时请求不受影响，但「丢了多少」必须可见，否则就是静默丢日志。
// stop 关闭后退出；q 为 nil（未启用异步队列）时直接返回。
func reportDroppedLogs(stop <-chan struct{}, q *logqueue.Queue, log *slog.Logger, interval time.Duration) {
	if q == nil {
		return
	}

	t := time.NewTicker(interval)
	defer t.Stop()

	for {
		select {
		case <-t.C:
			// Dropped 返回累计值，不是本周期增量。
			if n := q.Dropped(); n > 0 {
				log.Warn("access_log_dropped_total", "total", n)
			}
		case <-stop:
			return
		}
	}
}
