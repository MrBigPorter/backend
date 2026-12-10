package service

// 9.1 并发分页与写入：读列表与创建/发布/删除同时跑。
// 只断言「不会坏」：无预期外错误、页大小不越界、total 不为负、写操作不丢。
// 具体返回哪一页允许受并发写入影响，不要求 items 与 total 严格来自同一快照。

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"blog/models"
	"blog/pkg/pagination"
)

const (
	paginationReaders       = 10
	paginationReadsPerActor = 20
	paginationWriteTotal    = 100
)

func TestConcurrentPaginationAndWrites(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "porter")
	ctx := context.Background()

	// 读协程一开始就有数据可翻。
	for i := 0; i < 20; i++ {
		mustCreatePost(t, env, user.ID, fmt.Sprintf("分页-已发布-%d", i), "内容")
	}

	// 预先造 66 篇草稿：33 篇并发发布，33 篇并发删除。
	var toPublish, toDelete []uint
	for i := 0; i < 66; i++ {
		post := mustCreateDraftPost(t, env, user.ID, fmt.Sprintf("分页-草稿-%d", i), "内容")
		if i%2 == 0 {
			toPublish = append(toPublish, post.ID)
		} else {
			toDelete = append(toDelete, post.ID)
		}
	}

	start := make(chan struct{})
	errCh := make(chan error, paginationReaders+paginationWriteTotal)
	var wg sync.WaitGroup

	// 10 个读协程：公开列表与作者列表交替，页大小在 1–10 之间变化。
	for r := 0; r < paginationReaders; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			<-start
			for i := 0; i < paginationReadsPerActor; i++ {
				params := pagination.Normalize((r*3+i)%5+1, (r+i)%10+1)

				var (
					page pagination.Page[models.Post]
					err  error
				)
				if i%2 == 0 {
					page, err = env.List(ctx, "", params)
				} else {
					page, err = env.ListMine(ctx, user.ID, params)
				}
				if err != nil {
					errCh <- fmt.Errorf("读协程 %d 第 %d 轮: %w", r, i, err)
					return
				}
				if page.Total < 0 {
					errCh <- fmt.Errorf("读协程 %d 第 %d 轮: total=%d", r, i, page.Total)
					return
				}
				if len(page.Items) > params.Size {
					errCh <- fmt.Errorf("读协程 %d 第 %d 轮: len(items)=%d > size=%d",
						r, i, len(page.Items), params.Size)
					return
				}
				if page.Items == nil {
					errCh <- fmt.Errorf("读协程 %d 第 %d 轮: items 为 nil，期望空切片", r, i)
					return
				}
			}
		}(r)
	}

	// 100 个写协程：34 创建 + 33 发布 + 33 删除，各自操作独立文章。
	writeOps := make([]func() error, 0, paginationWriteTotal)
	for i := 0; i < 34; i++ {
		i := i
		writeOps = append(writeOps, func() error {
			_, err := env.Create(ctx, user.ID, fmt.Sprintf("分页-新建-%d", i), "内容", nil)
			return err
		})
	}
	for _, id := range toPublish {
		id := id
		writeOps = append(writeOps, func() error {
			return env.Publish(ctx, user.ID, id)
		})
	}
	for _, id := range toDelete {
		id := id
		writeOps = append(writeOps, func() error {
			return env.Delete(ctx, false, user.ID, id)
		})
	}
	for i, op := range writeOps {
		wg.Add(1)
		go func(i int, op func() error) {
			defer wg.Done()
			<-start
			if err := op(); err != nil {
				errCh <- fmt.Errorf("写协程 %d: %w", i, err)
			}
		}(i, op)
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("%v", err)
	}
	if t.Failed() {
		return
	}

	// 写操作互不覆盖：公开 20+33，作者可见 20+33+34（含草稿，排除已删）。
	pub, err := env.List(ctx, "", pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("收尾查询公开列表失败: %v", err)
	}
	if pub.Total != 53 {
		t.Fatalf("公开列表 total = %d, want 53", pub.Total)
	}
	mine, err := env.ListMine(ctx, user.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("收尾查询作者列表失败: %v", err)
	}
	if mine.Total != 87 {
		t.Fatalf("作者列表 total = %d, want 87", mine.Total)
	}
}
