package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// runExercise 在超时保护下执行一个练习题，返回它打印到 stdout 的内容和耗时。
// 如果练习题因为死锁卡住，这里会失败而不是让 go test 一直挂着。
func runExercise(t *testing.T, timeout time.Duration, f func()) (string, time.Duration) {
	t.Helper()

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建管道失败: %v", err)
	}
	os.Stdout = w

	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()

	select {
	case <-done:
	case <-time.After(timeout):
		os.Stdout = oldStdout
		w.Close()
		t.Fatalf("练习题在 %v 内没有结束，可能卡住了（死锁）", timeout)
	}

	w.Close()
	os.Stdout = oldStdout
	out, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatalf("读取输出失败: %v", err)
	}
	return string(out), time.Since(start)
}

// assertOrder 断言 out 中每个子串按给定顺序出现。
func assertOrder(t *testing.T, out string, parts ...string) {
	t.Helper()
	rest := out
	for _, p := range parts {
		i := strings.Index(rest, p)
		if i < 0 {
			t.Fatalf("输出 %q 中找不到 %q，或者顺序不对", out, p)
		}
		rest = rest[i+len(p):]
	}
}

func TestEx1UnbufferedRendezvous(t *testing.T) {
	out, _ := runExercise(t, 5*time.Second, ex1)

	for _, want := range []string{"准备发送", "收到 1", "发送完成"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
	// 发送和接收是同一刻会合的，两者先后顺序不保证，所以不断言相对顺序。
	assertOrder(t, out, "准备发送", "收到 1")
	assertOrder(t, out, "准备发送", "发送完成")
}

func TestEx2BufferedSenderWaitsWhenFull(t *testing.T) {
	out, elapsed := runExercise(t, 5*time.Second, ex2)

	for _, want := range []string{"放了1", "放了2"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
	// 第二次发送必须等接收方睡醒取走第一个值，所以总耗时至少约 1 秒。
	if elapsed < 900*time.Millisecond {
		t.Errorf("耗时 %v 太短：第二次发送应该被满缓冲阻塞约 1 秒", elapsed)
	}
	assertOrder(t, out, "放了1", "放了2")
}

func TestEx3SelectDefault(t *testing.T) {
	out, _ := runExercise(t, 5*time.Second, ex3)

	for _, want := range []string{"满了，丢弃", "放进去了"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
	// 先满（走 default），取走一个腾位后才放得进去。
	assertOrder(t, out, "满了，丢弃", "放进去了")
}

func TestEx4CloseAndRange(t *testing.T) {
	out, _ := runExercise(t, 5*time.Second, ex4)

	for _, want := range []string{"取得 1", "取得 2", "取得 3", "range 结束", "false"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
	// range 按入队顺序取完，之后才打印「range 结束」，最后 ok=false。
	assertOrder(t, out, "取得 1", "取得 2", "取得 3", "range 结束", "false")
}

func TestEx5DoneSignalWaits(t *testing.T) {
	out, elapsed := runExercise(t, 5*time.Second, ex5)

	for _, want := range []string{"开始等", "等到了"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q（提示：内置 println 写到 stderr，测试抓不到，请改用 fmt.Println）", want, out)
		}
	}
	// <-done 要等 goroutine 睡满 1 秒并 close(done) 才放行。
	if elapsed < 900*time.Millisecond {
		t.Errorf("耗时 %v 太短：<-done 应该等约 1 秒", elapsed)
	}
	assertOrder(t, out, "开始等", "等到了")
}
