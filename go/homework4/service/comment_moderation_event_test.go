package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"blog/models"
	"blog/pkg/eventqueue"
)

type submittedAudit struct {
	key string
	ev  eventqueue.Event
}

// recordingSubmitter 记录审核事件提交，并可按测试需要返回错误。
type recordingSubmitter struct {
	mu       sync.Mutex
	attempts []submittedAudit
	err      error
}

func (r *recordingSubmitter) Submit(key string, ev eventqueue.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts = append(r.attempts, submittedAudit{key: key, ev: ev})
	return r.err
}

func (r *recordingSubmitter) Attempts() []submittedAudit {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]submittedAudit, len(r.attempts))
	copy(out, r.attempts)
	return out
}

func TestReviewEnqueuesModerationAuditEvent(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "audit-author")
	post := mustCreateCommentPost(t, svc.db, author.ID, "审计文章")
	submitter := &recordingSubmitter{}
	svc.WithEventSubmitter(submitter)

	approved := mustCreateComment(t, svc, author.ID, post.ID, "通过审计")
	if _, err := svc.ReviewComment(context.Background(), approved.ID, models.CommentStatusApproved); err != nil {
		t.Fatalf("审核通过失败: %v", err)
	}

	rejected := mustCreateComment(t, svc, author.ID, post.ID, "拒绝审计")
	if _, err := svc.ReviewComment(context.Background(), rejected.ID, models.CommentStatusRejected); err != nil {
		t.Fatalf("审核拒绝失败: %v", err)
	}

	attempts := submitter.Attempts()
	if len(attempts) != 2 {
		t.Fatalf("提交次数 = %d，期望 2", len(attempts))
	}

	want := []struct {
		key     string
		status  string
		comment *models.Comment
	}{
		{fmt.Sprintf("comment_moderation:%d:approved", approved.ID), models.CommentStatusApproved, approved},
		{fmt.Sprintf("comment_moderation:%d:rejected", rejected.ID), models.CommentStatusRejected, rejected},
	}
	for i, w := range want {
		got := attempts[i]
		if got.key != w.key {
			t.Fatalf("第 %d 条 key = %q，期望 %q", i, got.key, w.key)
		}
		if got.ev.Kind != ModerationAuditEventKind {
			t.Fatalf("第 %d 条 Kind = %q，期望 %q", i, got.ev.Kind, ModerationAuditEventKind)
		}
		payload, ok := got.ev.Payload.(ModerationAuditEvent)
		if !ok {
			t.Fatalf("第 %d 条 Payload 类型 = %T，期望 ModerationAuditEvent", i, got.ev.Payload)
		}
		if payload.CommentID != w.comment.ID || payload.PostID != post.ID || payload.Status != w.status {
			t.Fatalf("第 %d 条 Payload = %+v，期望 comment_id=%d post_id=%d status=%s",
				i, payload, w.comment.ID, post.ID, w.status)
		}
	}
}

func TestReviewSkippedWhenInvalidOrDuplicate(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "skip-author")
	post := mustCreateCommentPost(t, svc.db, author.ID, "跳过文章")
	submitter := &recordingSubmitter{}
	svc.WithEventSubmitter(submitter)

	comment := mustCreateComment(t, svc, author.ID, post.ID, "只应提交一次")

	if _, err := svc.ReviewComment(context.Background(), comment.ID, models.CommentStatusPending); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("非法状态 err = %v，期望 ErrInvalidInput", err)
	}
	if len(submitter.Attempts()) != 0 {
		t.Fatalf("非法审核不应提交事件，实际 %d 条", len(submitter.Attempts()))
	}

	if _, err := svc.ReviewComment(context.Background(), comment.ID, models.CommentStatusApproved); err != nil {
		t.Fatalf("首次审核失败: %v", err)
	}
	if len(submitter.Attempts()) != 1 {
		t.Fatalf("首次审核后提交次数 = %d，期望 1", len(submitter.Attempts()))
	}

	if _, err := svc.ReviewComment(context.Background(), comment.ID, models.CommentStatusApproved); !errors.Is(err, ErrCommentAlreadyReviewed) {
		t.Fatalf("重复审核 err = %v，期望 ErrCommentAlreadyReviewed", err)
	}
	if _, err := svc.ReviewComment(context.Background(), 999999, models.CommentStatusApproved); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("不存在评论 err = %v，期望 ErrCommentNotFound", err)
	}
	if got := len(submitter.Attempts()); got != 1 {
		t.Fatalf("重复/不存在审核后提交次数 = %d，期望仍为 1", got)
	}
}

func TestReviewSucceedsWhenEventQueueRejects(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "reject-author")
	post := mustCreateCommentPost(t, svc.db, author.ID, "降级文章")
	submitter := &recordingSubmitter{err: errors.New("event queue full")}
	svc.WithEventSubmitter(submitter)

	comment := mustCreateComment(t, svc, author.ID, post.ID, "队列失败不影响审核")
	reviewed, err := svc.ReviewComment(context.Background(), comment.ID, models.CommentStatusApproved)
	if err != nil {
		t.Fatalf("事件提交失败不应影响审核: %v", err)
	}
	if reviewed == nil || reviewed.Status != models.CommentStatusApproved {
		t.Fatalf("审核结果 = %+v，期望状态 approved", reviewed)
	}
	if got := len(submitter.Attempts()); got != 1 {
		t.Fatalf("提交尝试次数 = %d，期望 1", got)
	}
	var stored models.Comment
	if err := svc.db.First(&stored, comment.ID).Error; err != nil {
		t.Fatalf("读取评论失败: %v", err)
	}
	if stored.Status != models.CommentStatusApproved {
		t.Fatalf("落库状态 = %q，期望 approved", stored.Status)
	}
}

func TestModerationAuditLogNoSensitiveContent(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	handler := NewModerationAuditHandler(log)

	err := handler(context.Background(), eventqueue.Event{
		Kind: ModerationAuditEventKind,
		Payload: ModerationAuditEvent{
			CommentID: 42,
			PostID:    7,
			Status:    models.CommentStatusApproved,
		},
	})
	if err != nil {
		t.Fatalf("handler 返回错误: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"event=comment_moderation_audit",
		"comment_id=42",
		"post_id=7",
		"status=approved",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("审计日志缺少 %q: %s", want, out)
		}
	}
	for _, forbidden := range []string{"@", "密码", "token", "评论正文"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("审计日志包含敏感内容 %q: %s", forbidden, out)
		}
	}

	// 非法载荷直接返回错误，不把载荷内容写进日志或错误信息。
	buf.Reset()
	secret := "alice@example.com 密码 token 评论正文"
	err = handler(context.Background(), eventqueue.Event{
		Kind:    ModerationAuditEventKind,
		Payload: secret,
	})
	if err == nil {
		t.Fatal("非法载荷应返回错误")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(buf.String(), secret) {
		t.Fatalf("非法载荷泄露到错误或日志: err=%v log=%s", err, buf.String())
	}
}
