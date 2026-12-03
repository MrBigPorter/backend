package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"blog/internal/app"
)

// main 只负责两件事：接退出信号、决定退出码。
// 启动、装配、监听、优雅关闭都在 internal/app。
func main() {
	os.Exit(run())
}

// run 单独包一层，让 signal.NotifyContext 的 defer stop() 能真正执行；
// os.Exit 只在最外层调用，避免跳过 defer。
func run() int {
	// 收到 SIGINT（Ctrl+C）或 SIGTERM（docker stop / kill）时 ctx 被取消。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		return 1
	}
	return 0
}
