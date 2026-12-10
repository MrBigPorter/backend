package service

// 6.12 并发交叉回归：两个操作在同一屏障后同时起跑，循环 50 轮。
// 断言只允许 nil 或明确的业务错误（ErrPostNotFound / ErrForbidden），
// 出现其它错误说明 handler 会映射成 500；删除成功后文章必须保持不可见。

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"blog/models"
)

const crossoverRounds = 50

// barrierRun 让所有操作在同一屏障后起跑，按参数顺序返回各自错误。
func barrierRun(ops ...func() error) []error {
	start := make(chan struct{})
	errs := make([]error, len(ops))
	var wg sync.WaitGroup
	for i, op := range ops {
		wg.Add(1)
		go func(i int, op func() error) {
			defer wg.Done()
			<-start
			errs[i] = op()
		}(i, op)
	}
	close(start)
	wg.Wait()
	return errs
}

// assertAllowed 限定错误集合；未列出的错误会被 handler 当成 500。
func assertAllowed(t *testing.T, label string, err error, allowed ...error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, want := range allowed {
		if errors.Is(err, want) {
			return
		}
	}
	t.Fatalf("%s: 出现预期外错误（会变成 500）: %v", label, err)
}

// mustBeDeleted 断言软删标记存在，且公开读取已经 404。
func mustBeDeleted(t *testing.T, env *postTestEnv, id uint) {
	t.Helper()

	var stored models.Post
	if err := env.db.Unscoped().Select("deleted_at").First(&stored, id).Error; err != nil {
		t.Fatalf("读取文章 %d 失败: %v", id, err)
	}
	if !stored.DeletedAt.Valid {
		t.Fatalf("文章 %d 的 deleted_at 为空：已删文章被写操作复活", id)
	}
	if _, err := env.Get(context.Background(), id); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("已删文章仍可公开读取: err=%v", err)
	}
}

func TestConcurrentPublishSameDraft50Rounds(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "porter")

	for i := 0; i < crossoverRounds; i++ {
		post := mustCreateDraftPost(t, env, user.ID, fmt.Sprintf("并发发布-%d", i), "内容")
		errs := barrierRun(
			func() error { return env.Publish(context.Background(), user.ID, post.ID) },
			func() error { return env.Publish(context.Background(), user.ID, post.ID) },
		)
		for _, err := range errs {
			// 发布是幂等的：条件 UPDATE 输掉的一方重读后也应按成功返回。
			assertAllowed(t, fmt.Sprintf("第 %d 轮 publish", i), err)
		}

		got, err := env.Get(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("第 %d 轮公开读取失败: %v", i, err)
		}
		if got.Status != models.PostStatusPublished {
			t.Fatalf("第 %d 轮状态 = %q, 期望 published", i, got.Status)
		}
	}
}

func TestConcurrentDeleteSamePost50Rounds(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "porter")

	for i := 0; i < crossoverRounds; i++ {
		post := mustCreatePost(t, env, user.ID, fmt.Sprintf("并发删除-%d", i), "内容")
		errs := barrierRun(
			func() error { return env.Delete(context.Background(), false, user.ID, post.ID) },
			func() error { return env.Delete(context.Background(), false, user.ID, post.ID) },
		)

		success := 0
		for _, err := range errs {
			if err == nil {
				success++
			}
			assertAllowed(t, fmt.Sprintf("第 %d 轮 delete", i), err, ErrPostNotFound)
		}
		if success == 0 {
			t.Fatalf("第 %d 轮并发删除没有任何一次成功", i)
		}
		mustBeDeleted(t, env, post.ID)
	}
}

func TestPublishAndDeleteConcurrent50Rounds(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "porter")

	for i := 0; i < crossoverRounds; i++ {
		post := mustCreateDraftPost(t, env, user.ID, fmt.Sprintf("发布对阵删除-%d", i), "内容")
		errs := barrierRun(
			func() error { return env.Publish(context.Background(), user.ID, post.ID) },
			func() error { return env.Delete(context.Background(), false, user.ID, post.ID) },
		)

		// 发布可能赢也可能输给删除；只有一次删除，所以删除必须成功。
		assertAllowed(t, fmt.Sprintf("第 %d 轮 publish", i), errs[0], ErrPostNotFound)
		if errs[1] != nil {
			t.Fatalf("第 %d 轮 delete 失败: %v", i, errs[1])
		}
		// 即使发布返回成功，也不能让已删文章复活。
		mustBeDeleted(t, env, post.ID)
	}
}

func TestUpdateAndDeleteConcurrent50Rounds(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "porter")

	for i := 0; i < crossoverRounds; i++ {
		post := mustCreatePost(t, env, user.ID, fmt.Sprintf("更新对阵删除-%d", i), "内容")
		newTitle := fmt.Sprintf("新标题-%d", i)
		errs := barrierRun(
			func() error {
				_, err := env.Update(context.Background(), false, user.ID, post.ID, &newTitle, nil)
				return err
			},
			func() error { return env.Delete(context.Background(), false, user.ID, post.ID) },
		)

		// 更新输给删除时是 404；赢的时候也不能把 deleted_at 清掉。
		assertAllowed(t, fmt.Sprintf("第 %d 轮 update", i), errs[0], ErrPostNotFound)
		if errs[1] != nil {
			t.Fatalf("第 %d 轮 delete 失败: %v", i, errs[1])
		}
		mustBeDeleted(t, env, post.ID)
	}
}
