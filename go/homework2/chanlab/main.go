// channel 七练 + 1 个附加题：按 docs/concurrency-exercises.md 的题目自己实现。
// 运行：go run ./chanlab 1（1~8 选一题）
package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: go run ./chanlab <1-8>")
		return
	}

	switch os.Args[1] {
	case "1":
		ex1()
	case "2":
		ex2()
	case "3":
		ex3()
	case "4":
		ex4()
	case "5":
		ex5()
	case "6":
		ex6()
	case "7":
		ex7()
	case "8":
		ex8()
	default:
		fmt.Println("题目编号只能是 1-8")
	}
}

// 第 1 题：无缓冲 channel 是一个「会合点」
// 要求：主 goroutine 先打印「准备发送」；起 goroutine 接收并打印「收到」；
// 主 goroutine 发送 `ch <- 1` 后打印「发送完成」。
// 验收：解释两个打印的先后顺序；再试一次「先发后收」看报什么错。
func ex1() {
	// TODO(你): 在这里实现第 1 题
	ch := make(chan int)
	fmt.Println("准备发送")
	//在等待,chan有值
	go func() {
		//接收在前头后面 <- ch
		v := <-ch
		fmt.Println("收到", v)
	}()
	//发送1到chan中
	ch <- 1
	//等待有人来接收
	fmt.Print("发送完成")
}

// 第 2 题：缓冲容量决定「能不能放进去就走」
// 要求：ch 容量 1；goroutine 睡 1 秒后取走；主 goroutine 连续放两个值，
// 用 time.Since 打印每次发送花了多久。
// 验收：第一次约 0 秒，第二次约 1 秒，并解释原因。
func ex2() {
	//缓冲为1，永远只有一个，取完才能发进去
	ch := make(chan int, 1)

	//排一个人去接受
	go func() {
		//晚1s到
		time.Sleep(1 * time.Second)
		//取走，收到，只能取得1
		v := <-ch
		fmt.Println("取完", v)
	}()

	start := time.Now()
	//连续放两个
	ch <- 1
	fmt.Println("放了1，耗时", time.Since(start))

	start = time.Now()
	ch <- 2
	fmt.Println("放了2，耗时", time.Since(start))
	fmt.Print("完成")
}

// 第 3 题：select + default = 不阻塞
// 要求：ch 容量 1 并先占满；写 trySend(ch, v)，select 成功打印「放进去了」，
// default 打印「满了，丢弃」；满时调用一次，取走一个后再调用一次。
// 验收：第一次走 default，第二次成功；说出去掉 default 会怎样。
func ex3() {
	ch := make(chan int, 1)
	//马上放一个进去
	ch <- 0
	// 满 → 丢弃
	trySend(ch, 1)
	<-ch //取得没有给任何人，扔垃圾
	trySend(ch, 2)
}

func trySend(ch chan int, v int) {
	select {
	case ch <- v:
		fmt.Println("放进去了", v)
	default:
		fmt.Println("满了，丢弃", v)
	}
}

// 第 4 题：close + range 是「结束信号」
// 要求：ch 容量 3，放 1、2、3 后 close；用 range 打印，循环后打印「range 结束」；
// 再用 v, ok := <-ch 看 ok 的值。
// 验收：循环正常结束；ok 为 false 并解释含义。
func ex4() {
	ch := make(chan int, 3)
	ch <- 1
	ch <- 2
	ch <- 3
	close(ch) // 没有更多值了

	for v := range ch {
		fmt.Println("取得", v)
	}
	fmt.Println("range 结束") // range 结束之后才执行

	v, ok := <-ch
	fmt.Println("再取一次：", v, ok)
}

// 第 5 题：done 是「等一个事件」
// 要求：done := make(chan struct{})；goroutine 睡 1 秒后 close(done)；
// 主 goroutine 打印「开始等」，执行 <-done，再打印「等到了」和耗时。
// 验收：耗时约 1 秒；删掉 close(done) 再跑，观察现象。
func ex5() {
	done := make(chan struct{})

	go func() {
		time.Sleep(1 * time.Second)
		//关闭
		close(done)
	}()

	start := time.Now()
	fmt.Println("开始等")
	//取得扔掉不给任何人
	<-done //无done就直接走完退出，等不到go func()
	fmt.Println("等到了")
	fmt.Println("耗时", time.Since(start))
}

// 第 6 题：等 done，但不能无限等
// 要求：实现 waitDone(done, timeout)：
//   - done 在 timeout 内关闭 → 返回 true
//   - 超过 timeout 仍未关闭 → 返回 false
//
// 验收：done 100ms 后关闭 → true；done 永不关闭、timeout=200ms → false 且耗时约 200ms。
// 和 logqueue 的关系：Close() 里的 <-q.done 就是这个「等」，5.3 要给它加上超时分支。
func ex6() {
	// 情况 1：done 会关闭  信号通道，不传数据，只用来「关闭=通知」
	done := make(chan struct{})
	go func() {
		time.Sleep(100 * time.Millisecond)
		// 100ms 后发出「完成」信号
		close(done)
	}()
	start := time.Now()
	ok := waitDone(done, time.Second) // 等 done，最多等 1 秒
	fmt.Println("关闭场景：", ok, "耗时", time.Since(start))

	// 情况 2：done 永远不会关闭
	start = time.Now()
	ok = waitDone(make(chan struct{}), 200*time.Millisecond)
	fmt.Println("超时场景：", ok, "耗时", time.Since(start))
}

func waitDone(done <-chan struct{}, timeout time.Duration) bool {
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// 第 7 题：给日志队列写一个带超时的 Close
// 要求：
//   - NewQueue(size, write) 建 ch 和 done，起一个 worker：
//     for line := range ch { write(line) }，循环结束后 close(done)。
//   - Enqueue(line) 非阻塞投递，满了返回 false（select + default）。
//   - Close(timeout) 先 close(ch)，再返回 waitDone(done, timeout)。
//
// 验收：正常 writer 时 Close 返回 true 且所有行都写完；
// writer 卡住时 Close 在 timeout 后返回 false，但 worker 仍会在解除阻塞后写完剩余行。
// 和 logqueue 的关系：这就是 `pkg/logqueue` 的 Queue 去掉日志格式化后的最小版本。
func ex7() {
	written := make(chan string, 10)
	write := func(line string) {
		time.Sleep(100 * time.Millisecond) // 模拟慢写；想复现卡死可改成 <-block
		written <- line
	}

	q := NewQueue(10, write)
	q.Enqueue("a")
	q.Enqueue("b")

	start := time.Now()
	ok := q.Close(50 * time.Millisecond)
	fmt.Println("Close 返回", ok, "耗时", time.Since(start))

	time.Sleep(300 * time.Millisecond)
	fmt.Println("worker 最终写完", len(written), "条") // 关闭超时了，但 worker 还在干活
}

type Queue struct {
	ch   chan string
	done chan struct{} //一个一次性的 flag，标记开关，默认开
}

func NewQueue(size int, write func(string)) *Queue {
	q := &Queue{
		ch:   make(chan string, size),
		done: make(chan struct{}),
	}
	go func() {
		//收到ch关闭，有缓冲的还会继续工作，排空为止
		for line := range q.ch {
			write(line)
		}
		// 到这里说明：ch 已关闭，且取空了
		//关闭通知，然后顺便说我做完了
		close(q.done)
	}()
	// 3. 立刻返回；worker 在后台阻塞等任务
	return q
}

func (q *Queue) Enqueue(line string) bool {
	// select 投递，满了返回 false
	select {
	case q.ch <- line:
		return true
	default:
		return false
	}
}

func (q *Queue) Close(timeout time.Duration) bool {
	// ① 告诉 worker：没有新任务了
	//worker 用 range 等它关闭才结束
	//close(ch) 只说明「不会再送新任务」，不说明「任务都处理完了」
	close(q.ch)
	return waitDone(q.done, timeout)
}

// 第 8 题（附加）：可取消的定时清理循环（回看 homework4 的 runFileJanitor）。
// 要求：见 docs/concurrency-exercises.md「第 8 题」。
// 提示：需要 import "context"；骨架留给你自己写，不要照抄 homework4。
func ex8() {
	fmt.Println("第 8 题还没写：先看 docs/concurrency-exercises.md，再动手")
}
