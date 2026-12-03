package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// captureOutput 在超时保护下执行 f，返回它打印到 stdout 的内容和耗时。
// 如果 f 死锁，测试会失败而不是一直挂着。
func captureOutput(t *testing.T, timeout time.Duration, f func()) (string, time.Duration) {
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
		t.Fatalf("函数在 %v 内没有结束，可能死锁了", timeout)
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

func assertOrder(t *testing.T, out string, parts ...string) {
	t.Helper()
	last := -1
	for _, p := range parts {
		idx := strings.Index(out, p)
		if idx < 0 {
			t.Fatalf("输出缺少 %q，实际输出：%q", p, out)
		}
		if idx <= last {
			t.Fatalf("%q 出现顺序不对，实际输出：%q", p, out)
		}
		last = idx
	}
}

// parseLatency 从输出里按正则抓「耗时 xx.xxms」，返回毫秒数。
func parseLatency(t *testing.T, out, pattern string) float64 {
	t.Helper()
	m := regexp.MustCompile(pattern).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("输出里找不到 %q，实际输出：%q", pattern, out)
	}
	ms, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		t.Fatalf("解析耗时 %q 失败: %v", m[1], err)
	}
	return ms
}

func TestEx1DeferLIFOAndNamedReturn(t *testing.T) {
	out, _ := captureOutput(t, 2*time.Second, ex1)

	// addOne 的命名返回值被 defer 的 n++ 改成 2。
	if !strings.Contains(out, "addone 2") {
		t.Errorf("输出应包含 %q，实际输出：%q", "addone 2", out)
	}
	// 普通语句先执行，defer 后进先出：C、B、A。
	assertOrder(t, out, "addone 2", "打印 C", "打印 B", "打印 A")
}

func TestEx2PanicSkipsStatements(t *testing.T) {
	// ex2 会让进程崩溃，只能在子进程里跑，否则测试进程也会挂。
	bin := filepath.Join(t.TempDir(), "mwlab")
	build := exec.Command("go", "build", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("构建练习程序失败: %v\n%s", err, output)
	}

	cmd := exec.Command(bin, "2")
	out, err := cmd.CombinedOutput()
	text := string(out)

	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("期望进程崩溃退出，实际 err=%v，输出：%q", err, text)
	}
	if code := exitErr.ExitCode(); code != 2 {
		t.Errorf("退出码 = %d，期望 2", code)
	}
	if !strings.Contains(text, "boom 的 defer") {
		t.Errorf("输出缺少 %q，实际输出：%q", "boom 的 defer", text)
	}
	if !strings.Contains(text, "panic: 炸了") {
		t.Errorf("输出缺少 panic 信息，实际输出：%q", text)
	}
	for _, skipped := range []string{"不会执行", "main 结束"} {
		if strings.Contains(text, skipped) {
			t.Errorf("panic 后不应执行 %q，实际输出：%q", skipped, text)
		}
	}
}

func TestEx3RecoverReturnsNormally(t *testing.T) {
	out, _ := captureOutput(t, 2*time.Second, ex3)

	if !strings.Contains(out, "接住了: 炸了") {
		t.Errorf("输出缺少 %q，实际输出：%q", "接住了: 炸了", out)
	}
	// recover 是让函数返回，不是从 panic 处继续：boom 后面的语句不执行。
	if strings.Contains(out, "main 结束") {
		t.Errorf("recover 后不应继续执行 boom 之后的语句，实际输出：%q", out)
	}
}

func TestEx4GoroutineRecoversItsOwnPanic(t *testing.T) {
	out, elapsed := captureOutput(t, 3*time.Second, ex4)

	if !strings.Contains(out, "goroutine 内部接住: goroutine 炸了") {
		t.Errorf("输出缺少 goroutine 内部 recover 的信息，实际输出：%q", out)
	}
	// ex4 里 main sleep 了 1 秒等 goroutine。
	if elapsed < 900*time.Millisecond {
		t.Errorf("耗时 %v 太短，main 好像没有等待 goroutine", elapsed)
	}
}

func TestEx5DeadlineDoesNotKillDownstream(t *testing.T) {
	out, elapsed := captureOutput(t, 3*time.Second, ex5)

	// 父 context 100ms 到期，下游无视 ctx 睡 300ms，两者都打印。
	assertOrder(t, out, "父 context 到期: context deadline exceeded", "下游自己跑完了")

	// 父 context 到期时间应远早于下游跑完时间：超时是通知，不是强杀。
	parentMs := parseLatency(t, out, `父 context 到期: context deadline exceeded 耗时 ([0-9.]+)ms`)
	if parentMs < 80 || parentMs > 200 {
		t.Errorf("父 context 到期耗时 = %.1fms，期望 100ms 左右", parentMs)
	}
	downstreamMs := parseLatency(t, out, `下游自己跑完了，耗时 ([0-9.]+)ms`)
	if downstreamMs < 280 {
		t.Errorf("下游耗时 = %.1fms，期望至少 280ms（忽略了 ctx，不会被强杀）", downstreamMs)
	}

	if elapsed < 280*time.Millisecond {
		t.Errorf("总耗时 %v 太短，下游的 300ms sleep 好像没有跑完", elapsed)
	}
}
