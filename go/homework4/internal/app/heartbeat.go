package app

import (
	"log/slog"
	"time"
)

// heartbeatInterval 是运行心跳日志的周期，供 6b-2 告警判断进程与日志链路是否存活。
const heartbeatInterval = 5 * time.Minute

// runHeartbeat 每 interval 输出一条 msg="heartbeat" 的 Info 日志，带 uptime。
// 不包含任何账号、邮箱、token 或请求数据；stop 关闭后循环退出。
func runHeartbeat(stop <-chan struct{}, interval time.Duration, log *slog.Logger) {
	if interval <= 0 {
		return
	}
	start := time.Now()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			log.Info("heartbeat", "uptime", time.Since(start))
		case <-stop:
			return
		}
	}
}
