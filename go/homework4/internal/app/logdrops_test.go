package app

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/pkg/logqueue"
)

// syncBuffer：logger 的 worker goroutine 写、测试 goroutine 读，bytes.Buffer 不安全。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// 队列丢弃后，周期性上报必须能看到累计条数。
func TestReportDroppedLogs(t *testing.T) {
	buf := &syncBuffer{}
	l := slog.New(slog.NewTextHandler(buf, nil))

	q := logqueue.New(1)
	t.Cleanup(q.Close)

	// 先让 worker 真正进入阻塞任务，再塞满缓冲，下一条才会丢弃。
	started := make(chan struct{})
	release := make(chan struct{})
	q.Enqueue(func() {
		close(started)
		<-release
	})
	<-started
	q.Enqueue(func() {}) // 占满容量为 1 的缓冲
	q.Enqueue(func() {}) // 丢弃
	close(release)       // 放 worker 走完

	stop := make(chan struct{})
	defer close(stop) // 先停上报
	go reportDroppedLogs(stop, q, l, 5*time.Millisecond)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), "access_log_dropped_total") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	out := buf.String()
	for _, want := range []string{"access_log_dropped_total", "level=WARN", "total="} {
		if !strings.Contains(out, want) {
			t.Fatalf("上报日志缺少 %q: %s", want, out)
		}
	}
}

// q 为 nil 时不做任何事，也不能 panic。
func TestReportDroppedLogsNilQueue(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	reportDroppedLogs(stop, nil, slog.Default(), time.Millisecond)
}
