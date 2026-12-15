package service

import (
	"context"
	"time"

	"golang.org/x/sync/errgroup"
)

// 详情聚合查询最多等 300ms。
const detailQueryTimeout = 300 * time.Millisecond

// 一个并发任务：optional=true 表示失败可以降级忽略。
type parallelTask struct {
	optional bool
	run      func(context.Context) error
}

// runParallelTasks 同时跑多个任务，等全部结束。
// 必选任务失败时取消其他任务并返回错误；可选任务失败忽略。
func runParallelTasks(ctx context.Context, timeout time.Duration, tasks ...parallelTask) error {
	// 加总超时：到点会自动取消 ctx。
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// errgroup 会生成一个子 ctx，任意任务返回错误时自动取消其他任务。
	g, gctx := errgroup.WithContext(ctx)

	for _, task := range tasks {
		g.Go(func() error {
			err := task.run(gctx)
			if err != nil && !task.optional {
				return err
			}
			return nil
		})
	}
	// 等所有 goroutine 结束；返回第一个非 nil 的错误。
	return g.Wait()
}
