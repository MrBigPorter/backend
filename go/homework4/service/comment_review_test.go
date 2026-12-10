package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"blog/models"
	"blog/pkg/pagination"
)

// 6.4：审核状态机在 service 层的合法/非法路径。
func TestReviewComment(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")

	// 非法状态：pending 不是审核动作，其他任意值也不能落库。
	comment := mustCreateComment(t, svc, author.ID, post.ID, "待审核")
	for _, status := range []string{"pending", "archived", ""} {
		_, err := svc.ReviewComment(context.Background(), comment.ID, status)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("status=%q err = %v, 期望 ErrInvalidInput", status, err)
		}
	}
	// 非法状态不应改变落库状态。
	var stored models.Comment
	if err := svc.db.First(&stored, comment.ID).Error; err != nil {
		t.Fatalf("读取评论失败: %v", err)
	}
	if stored.Status != models.CommentStatusPending {
		t.Fatalf("非法审核后 status = %q, 期望仍为 pending", stored.Status)
	}

	// 通过。
	reviewed, err := svc.ReviewComment(context.Background(), comment.ID, models.CommentStatusApproved)
	if err != nil {
		t.Fatalf("审核通过失败: %v", err)
	}
	if reviewed.Status != models.CommentStatusApproved {
		t.Fatalf("status = %q, 期望 approved", reviewed.Status)
	}

	// 终态互转与重复审核都是 409 语义。
	for _, status := range []string{models.CommentStatusApproved, models.CommentStatusRejected} {
		_, err := svc.ReviewComment(context.Background(), comment.ID, status)
		if !errors.Is(err, ErrCommentAlreadyReviewed) {
			t.Fatalf("重复审核 status=%q err = %v, 期望 ErrCommentAlreadyReviewed", status, err)
		}
	}

	// 拒绝一条新评论。
	other := mustCreateComment(t, svc, author.ID, post.ID, "将被拒绝")
	reviewed, err = svc.ReviewComment(context.Background(), other.ID, models.CommentStatusRejected)
	if err != nil {
		t.Fatalf("审核拒绝失败: %v", err)
	}
	if reviewed.Status != models.CommentStatusRejected {
		t.Fatalf("status = %q, 期望 rejected", reviewed.Status)
	}

	// 不存在的评论。
	if _, err := svc.ReviewComment(context.Background(), 999999, models.CommentStatusApproved); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("不存在评论 err = %v, 期望 ErrCommentNotFound", err)
	}
}

// 6.5：20 goroutine 同时审核同一条 pending 评论，循环 50 轮。
// 条件 UPDATE 保证每轮恰好一个成功，其余都是 ErrCommentAlreadyReviewed，
// 且数据库状态只变一次。
func TestReviewCommentConcurrent(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")

	const workers = 20
	const rounds = 50

	for round := 0; round < rounds; round++ {
		comment := mustCreateComment(t, svc, author.ID, post.ID, fmt.Sprintf("第 %d 轮", round))

		var (
			wg      sync.WaitGroup
			success int32
			start   = make(chan struct{})
			errs    = make([]error, workers)
		)
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func(i int) {
				defer wg.Done()
				<-start // 所有 goroutine 同一时刻出发，才是真并发
				_, err := svc.ReviewComment(context.Background(), comment.ID, models.CommentStatusApproved)
				errs[i] = err
				if err == nil {
					atomic.AddInt32(&success, 1)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		if success != 1 {
			t.Fatalf("第 %d 轮成功数 = %d, 期望恰好 1", round, success)
		}
		for i, err := range errs {
			if err != nil && !errors.Is(err, ErrCommentAlreadyReviewed) {
				t.Fatalf("第 %d 轮 goroutine %d err = %v, 期望 nil 或 ErrCommentAlreadyReviewed", round, i, err)
			}
		}

		var stored models.Comment
		if err := svc.db.First(&stored, comment.ID).Error; err != nil {
			t.Fatalf("第 %d 轮读取评论失败: %v", round, err)
		}
		if stored.Status != models.CommentStatusApproved {
			t.Fatalf("第 %d 轮落库 status = %q, 期望 approved", round, stored.Status)
		}
	}
}

// 9.2：并发 approve/reject 混合。20 goroutine × 50 轮审核同一条评论，
// 每轮仍只有一个赢家；终态必须等于赢家提交的状态，之后不能再互转。
func TestReviewCommentConcurrentMixed(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")

	const workers = 20
	const rounds = 50

	for round := 0; round < rounds; round++ {
		comment := mustCreateComment(t, svc, author.ID, post.ID, fmt.Sprintf("混合第 %d 轮", round))

		var (
			wg            sync.WaitGroup
			success       int32
			alreadyReview int32
			mu            sync.Mutex
			winnerStatus  string
			start         = make(chan struct{})
			errs          = make([]error, workers)
			statuses      = make([]string, workers)
		)

		for i := 0; i < workers; i++ {
			statuses[i] = models.CommentStatusApproved
			if i%2 == 1 {
				statuses[i] = models.CommentStatusRejected
			}
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, errs[i] = svc.ReviewComment(context.Background(), comment.ID, statuses[i])
				switch {
				case errs[i] == nil:
					atomic.AddInt32(&success, 1)
					mu.Lock()
					winnerStatus = statuses[i]
					mu.Unlock()
				case errors.Is(errs[i], ErrCommentAlreadyReviewed):
					atomic.AddInt32(&alreadyReview, 1)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		if got := atomic.LoadInt32(&success); got != 1 {
			t.Fatalf("第 %d 轮成功数 = %d, 期望恰好 1", round, got)
		}
		if got := atomic.LoadInt32(&alreadyReview); got != workers-1 {
			t.Fatalf("第 %d 轮 409 数 = %d, 期望 %d", round, got, workers-1)
		}
		for i, err := range errs {
			if err != nil && !errors.Is(err, ErrCommentAlreadyReviewed) {
				t.Fatalf("第 %d 轮 goroutine %d err = %v, 期望 nil 或 ErrCommentAlreadyReviewed", round, i, err)
			}
		}

		var stored models.Comment
		if err := svc.db.First(&stored, comment.ID).Error; err != nil {
			t.Fatalf("第 %d 轮读取评论失败: %v", round, err)
		}
		if stored.Status != winnerStatus {
			t.Fatalf("第 %d 轮终态 = %q, 期望赢家提交的 %q", round, stored.Status, winnerStatus)
		}

		// 终态不能再互转：换成另一个状态再审核一次，仍应 409。
		other := models.CommentStatusApproved
		if winnerStatus == models.CommentStatusApproved {
			other = models.CommentStatusRejected
		}
		if _, err := svc.ReviewComment(context.Background(), comment.ID, other); !errors.Is(err, ErrCommentAlreadyReviewed) {
			t.Fatalf("第 %d 轮终态互转 err = %v, 期望 ErrCommentAlreadyReviewed", round, err)
		}
		var after models.Comment
		if err := svc.db.First(&after, comment.ID).Error; err != nil {
			t.Fatalf("第 %d 轮二次读取评论失败: %v", round, err)
		}
		if after.Status != winnerStatus {
			t.Fatalf("第 %d 轮终态被改写: %q -> %q", round, winnerStatus, after.Status)
		}
	}
}

func TestReviewCommentLifecycle(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")
	otherPost := mustCreateCommentPost(t, svc.db, author.ID, "另一篇")

	// 作者先软删评论，再审核 -> 404。
	deletedComment := mustCreateComment(t, svc, author.ID, post.ID, "先删评论")
	if err := svc.Delete(context.Background(), author.ID, deletedComment.ID); err != nil {
		t.Fatalf("软删评论失败: %v", err)
	}
	if _, err := svc.ReviewComment(context.Background(), deletedComment.ID, models.CommentStatusApproved); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("审核已删评论 err = %v, 期望 ErrCommentNotFound", err)
	}

	// 文章先软删，再审核其下评论 -> 404。
	orphan := mustCreateComment(t, svc, author.ID, otherPost.ID, "文章已删")
	if err := svc.db.Delete(&models.Post{}, otherPost.ID).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}
	if _, err := svc.ReviewComment(context.Background(), orphan.ID, models.CommentStatusApproved); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("审核已删文章下评论 err = %v, 期望 ErrCommentNotFound", err)
	}

	// 队列只保留仍可审核的评论。
	live := mustCreateComment(t, svc, author.ID, post.ID, "可审核")
	queue, err := svc.ListPending(context.Background(), pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询队列失败: %v", err)
	}
	if queue.Total != 1 || len(queue.Items) != 1 || queue.Items[0].ID != live.ID {
		t.Fatalf("队列 total=%d items=%d，期望只含 %d（排除已删评论与已删文章）",
			queue.Total, len(queue.Items), live.ID)
	}
}
