package main

import (
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

type Task struct {
	Name string
	Run  func()
}

type Person struct {
	Name string
	Age  int
}

type Employee struct {
	Person
	EmployeeID string
}

type Shape interface {
	Area() float64 //只有签名，没有{}
	Perimeter() float64
}

type Rectangle struct {
	Width, Height float64
}

type Circle struct {
	R float64
}

type Counter struct {
	mu    sync.Mutex
	count int
}

func main() {
	n := 5
	//把n的地址拿出来
	add(&n)
	fmt.Printf("输出修改后的值, %d\n", n)

	nums := []int{1, 2, 3}
	double(&nums)
	fmt.Printf("每个元素乘, %v\n", nums)

	printOddEven()

	calculateTime()

	employee := Employee{
		Name:       "porter",
		Age:        18,
		EmployeeID: "1233333",
	}
	employee.PrintInfo()

	r := Rectangle{Width: 3, Height: 4}
	fmt.Printf("矩形 面积: %.2f, 周长: %.2f\n", r.Area(), r.Perimeter())

	c := Circle{R: 5}
	fmt.Printf("圆   面积: %.2f, 周长: %.2f\n", c.Area(), c.Perimeter())

	unbufferedChannel()
	bufferedChannel()

	incEntry()
	atomicAdd()
}

// *int 拿到一个能存int地址的变量
func add(p *int) {
	//*p 解引用，拿到p指向的那个值
	*p = *p + 10
}

// 每个元素乘以2  指针指向一个能存切片int地址的变量
func double(p *[]int) {
	//拿出切片
	s := *p
	for i := range s {
		//先解引用
		s[i] *= 2
	}
}

func printOddEven() {
	var wg sync.WaitGroup

	// 添加2组
	wg.Add(2)

	go func() {
		//程序结束 标记减少1
		defer wg.Done()
		for i := 0; i <= 10; i++ {
			if i%2 == 1 {
				fmt.Printf("奇数, %d\n", i)
			}
		}
	}()

	go func() {
		//程序结束 标记减少1
		defer wg.Done()
		for i := 1; i <= 10; i++ {
			if i%2 == 0 {
				fmt.Printf("偶数, %d\n", i)
			}
		}
	}()

	//等待两个 go routine完成就退出
	wg.Wait()
}

func calculateTime() {
	//创建一组任务
	tasks := []Task{
		{"下载", func() {
			time.Sleep(100 * time.Millisecond)
		}},
		{
			"压缩", func() {
				time.Sleep(200 * time.Millisecond)
			}},
		{
			"上传", func() {
				time.Sleep(300 * time.Millisecond)
			},
		},
	}

	var wg sync.WaitGroup
	wg.Add(len(tasks))

	for _, t := range tasks {
		//开启N协程
		go func() {
			//程序结束 标记完成 否则出现 -》 all goroutines are asleep - deadlock!
			defer wg.Done()
			// 统计程序启动开始时间
			timeStart := time.Now()
			// ← 卡在这里 100/200/300ms
			t.Run()
			fmt.Printf("任务: %s, 耗时: %v\n", t.Name, time.Since(timeStart))
		}()
	}

	//等所有人都做完回家
	wg.Wait()
}

// 输出员工的信息
func (e Employee) PrintInfo() {
	fmt.Printf("员工姓名：%s, 员工年龄: %d, 工号：%s\n", e.Name, e.Age, e.EmployeeID)
}

// 同名，同参数，同返回值 实现接口
func (r Rectangle) Area() float64 {
	return r.Width * r.Height
}

func (r Rectangle) Perimeter() float64 {
	return 2 * (r.Width + r.Height)
}

func (c Circle) Area() float64 {
	return math.Pi * c.R * c.R
}

func (c Circle) Perimeter() float64 {
	return 2 * math.Pi * c.R
}

func unbufferedChannel() {
	//创建无缓冲管道
	ch := make(chan int)

	var wg sync.WaitGroup
	wg.Add(1) //只等消费者

	//生产
	go func() {
		// 发完关闭，必须在 defer 里
		defer close(ch)

		for i := 1; i <= 10; i++ {
			// 一个一个添加到管道
			ch <- i
		}

	}()

	//消费
	go func() {
		defer wg.Done() //完成
		for v := range ch {
			fmt.Printf("收到: %d\n", v)
		}
	}()

	wg.Wait() //等消费
}

func bufferedChannel() {
	//创建缓冲管道
	ch := make(chan int, 10)
	//添加等待
	var wg sync.WaitGroup
	//只等消费者
	wg.Add(1)

	//生产
	go func() {
		//谁触发谁关闭
		defer close(ch)
		for i := 1; i <= 100; i++ {
			ch <- i
		}
	}()

	//消费
	go func() {
		//  函数结束时只执行一次
		defer wg.Done()
		for v := range ch {
			fmt.Printf("有缓冲管道: %d\n", v)
		}
	}()

	//等待完成
	wg.Wait()
}

// 使用 sync.Mutex 来保护一个共享的计数器
func incEntry() {
	var wg sync.WaitGroup

	wg.Add(10)

	c := &Counter{}
	for i := 0; i < 10; i++ {
		go func() {
			//每个协程万事退出
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				c.inc()
			}
		}()
	}

	//等10个结束
	wg.Wait()

	fmt.Println("最终值:", c.count) // 1000
}
func (c *Counter) inc() {
	c.mu.Lock()
	defer c.mu.Unlock() // 加锁后立刻安排解锁，中间谁也别插
	(*c).count++
}

// 使用原子操作
func atomicAdd() {
	var count int64

	var wg sync.WaitGroup
	wg.Add(10)

	for i := 0; i < 10; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				//原子操作
				atomic.AddInt64(&count, 1)
			}
		}()
	}

	wg.Wait()
	println("原子操作结果:", count)

}
