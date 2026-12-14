package workerobs

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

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

func TestHeartbeatUpdatesGaugeAndLogs(t *testing.T) {
	m := New(nil)
	buf := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(buf, nil))

	var unix atomic.Int64
	unix.Store(1000)
	hb := NewHeartbeat(m, log, 10*time.Millisecond, 20*time.Millisecond)
	hb.Start = time.Unix(900, 0)
	hb.Now = func() time.Time { return time.Unix(unix.Load(), 0) }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		hb.Run(ctx)
	}()

	waitFor(t, "heartbeat 日志", func() bool {
		return strings.Contains(buf.String(), "msg=heartbeat")
	})
	out := buf.String()
	for _, want := range []string{"msg=heartbeat", "level=INFO", "uptime="} {
		if !strings.Contains(out, want) {
			t.Fatalf("心跳日志缺少 %q: %s", want, out)
		}
	}

	unix.Store(1015)
	waitFor(t, "心跳指标更新", func() bool {
		return strings.Contains(scrape(t, m), "worker_heartbeat_timestamp_seconds 1015")
	})

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("取消后心跳循环未退出")
	}
	before := buf.String()
	time.Sleep(50 * time.Millisecond)
	if after := buf.String(); after != before {
		t.Fatalf("停止后仍输出心跳日志: before=%q after=%q", before, after)
	}
}

func TestHeartbeatImmediateTimestamp(t *testing.T) {
	m := New(nil)
	hb := NewHeartbeat(m, slog.New(slog.NewTextHandler(&syncBuffer{}, nil)), time.Hour, time.Hour)
	hb.Now = func() time.Time { return time.Unix(4242, 0) }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		hb.Run(ctx)
	}()
	waitFor(t, "启动即写入心跳时间戳", func() bool {
		return strings.Contains(scrape(t, m), "worker_heartbeat_timestamp_seconds 4242")
	})
	cancel()
	<-done
}
