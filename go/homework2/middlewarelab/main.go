// defer / panic / context 五练：按 docs/middleware-exercises.md 的题目自己实现。
// 运行：go run ./middlewarelab 1（1~5 选一题）
package main

import (
	"context"
	"fmt"
	"os"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: go run ./middlewarelab <1-5>")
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
	default:
		fmt.Println("题目编号只能是 1-5")
	}
}

// 第 1 题：defer 是「函数返回前」执行，且后进先出
// 要求：order() 里依次 defer 打印 A、defer 打印 B，再打印 C；
// addOne() 用命名返回值 n，defer 里 n++，看最终返回值。
// 验收：能说出 defer 的注册顺序与执行顺序；解释 defer 为什么能改命名返回值。
// defer是在ex1返回值之前运行
func ex1() {
	defer order("A")
	defer order("B")
	defer order("C")
	fmt.Println("addone", addOne())
}

func order(s string) {
	fmt.Println("打印", s)
}

func addOne() (n int) {
	n = 1
	defer func() {
		n++
	}()
	return
}

// 第 2 题：panic 之后，普通语句被跳过，只有 defer 执行
// 要求：boom() 里 defer 打印「boom 的 defer」，然后 panic("炸了")，再打印「不会执行」；
// main 调用 boom() 后打印「main 结束」。
// 观察：哪几行打印了？退出码是多少？能描述栈展开。
func ex2() {
	//炸了,唯独defer还在跑
	defer func() {
		fmt.Println("boom 的 defer")
	}()
	boom()
	//炸了,后面都不允许运行了-》main.ex2()
	fmt.Println("main 结束")
}

func boom() {

	//炸了,后面都不允许运行了
	//panic 展开时会跳过普通语句
	panic("炸了")
	fmt.Println("不会执行")
}

// 第 3 题：recover 接住 panic，函数「正常返回」
// 要求：调用方加 defer + recover，再调用 boom（复用第 2 题的思路）；
// 变体：把 recover() 写成普通语句，看它返回什么。
// 验收：recover 为什么必须在 defer 里；接住后执行点在哪；Gin 为什么要 Abort。
func ex3() {
	defer func() {
		if r := recover(); r != nil {
			//recover接住的就是错误的信息
			fmt.Println("接住了:", r)
		}
		fmt.Println("defer 里后面还能跑")
	}()
	boom()
	//炸了,后面都不允许运行了-》main.ex2()
	fmt.Println("main 结束")
}

// 第 4 题：一个 goroutine 的 panic，外层 recover 接不住
// 要求：main 里 defer recover，然后起 goroutine 里 panic；
// main sleep 一秒等结果。
// 验收：main 的 recover 有没有接住？能说出修法。
func ex4() {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				fmt.Println("goroutine 内部接住:", r)
			}
		}()
		panic("goroutine 炸了")
	}()
	time.Sleep(time.Second)
}

// 第 5 题：context 超时是「通知」，不是「强杀」
// 要求：WithTimeout 100ms；下游用 select 等 ctx.Done()；
// 变体：下游改成 time.Sleep(300ms)，完全不看 ctx，对比耗时。
// 验收：能解释 DeadlineExceeded 由谁设置；中间件为什么不能强杀 handler。
func ex5() {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	done := make(chan struct{})
	go func() {
		// defer close(done)
		// select {
		// case <-ctx.Done():
		// 	fmt.Println("下游收到取消:", ctx.Err(), "耗时", time.Since(start))
		// case <-time.After(5 * time.Second):
		// 	fmt.Println("下游自己跑完了")
		// }
		defer close(done)
		time.Sleep(300 * time.Millisecond) // 完全不看 ctx
		fmt.Println("下游自己跑完了，耗时", time.Since(start))
	}()

	<-ctx.Done()
	fmt.Println("父 context 到期:", ctx.Err(), "耗时", time.Since(start))
	<-done // 等下游打印完再返回

}
