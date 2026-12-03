package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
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

func TestAdd(t *testing.T) {
	n := 5
	add(&n)
	if n != 15 {
		t.Errorf("add(&5) 后 n = %d，期望 15", n)
	}
}

func TestDouble(t *testing.T) {
	nums := []int{1, 2, 3}
	double(&nums)
	want := []int{2, 4, 6}
	for i := range want {
		if nums[i] != want[i] {
			t.Fatalf("double(%v) = %v，期望 %v", []int{1, 2, 3}, nums, want)
		}
	}
}

func TestRectangleArea(t *testing.T) {
	r := Rectangle{Width: 3, Height: 4}
	if got := r.Area(); got != 12 {
		t.Errorf("Rectangle{3,4}.Area() = %v，期望 12", got)
	}
}

func TestRectanglePerimeter(t *testing.T) {
	r := Rectangle{Width: 3, Height: 4}
	if got := r.Perimeter(); got != 14 {
		t.Errorf("Rectangle{3,4}.Perimeter() = %v，期望 14", got)
	}
}

func TestCircleArea(t *testing.T) {
	c := Circle{R: 5}
	want := math.Pi * 25
	if got := c.Area(); math.Abs(got-want) > 1e-9 {
		t.Errorf("Circle{5}.Area() = %v，期望 %v", got, want)
	}
}

func TestCirclePerimeter(t *testing.T) {
	c := Circle{R: 5}
	want := 2 * math.Pi * 5
	if got := c.Perimeter(); math.Abs(got-want) > 1e-9 {
		t.Errorf("Circle{5}.Perimeter() = %v，期望 %v", got, want)
	}
}

func TestEmployeePrintInfo(t *testing.T) {
	e := Employee{
		Person:     Person{Name: "porter", Age: 18},
		EmployeeID: "1233333",
	}

	out, _ := captureOutput(t, 2*time.Second, e.PrintInfo)
	for _, want := range []string{"porter", "18", "1233333"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
}

func TestPrintOddEven(t *testing.T) {
	out, _ := captureOutput(t, 5*time.Second, printOddEven)

	for i := 1; i <= 10; i++ {
		kind := "偶数"
		if i%2 == 1 {
			kind = "奇数"
		}
		want := fmt.Sprintf("%s, %d", kind, i)
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
}

func TestCalculateTime(t *testing.T) {
	out, elapsed := captureOutput(t, 5*time.Second, calculateTime)

	for _, want := range []string{"下载", "压缩", "上传"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
	// 三个任务各睡 100/200/300ms，并发执行总耗时应在 300ms 左右。
	if elapsed < 250*time.Millisecond {
		t.Errorf("耗时 %v 太短，任务好像没有真正执行", elapsed)
	}
}

func TestUnbufferedChannel(t *testing.T) {
	out, _ := captureOutput(t, 5*time.Second, unbufferedChannel)

	for i := 1; i <= 10; i++ {
		want := fmt.Sprintf("收到: %d", i)
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q，实际输出：%q", want, out)
		}
	}
}

func TestBufferedChannel(t *testing.T) {
	out, _ := captureOutput(t, 5*time.Second, bufferedChannel)

	if got := strings.Count(out, "有缓冲管道:"); got != 100 {
		t.Errorf("打印了 %d 条，期望 100 条", got)
	}
}

func TestCounterConcurrentInc(t *testing.T) {
	c := &Counter{}

	var wg sync.WaitGroup
	wg.Add(10)
	for i := 0; i < 10; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				c.inc()
			}
		}()
	}
	wg.Wait()

	// 用 -race 跑时需要显式读，顺便验证竞态。
	if c.count != 10000 {
		t.Errorf("并发自增后 count = %d，期望 10000", c.count)
	}
}

func TestIncEntry(t *testing.T) {
	out, _ := captureOutput(t, 5*time.Second, incEntry)
	if !strings.Contains(out, "10000") {
		t.Errorf("incEntry 输出应包含 10000，实际输出：%q", out)
	}
}
