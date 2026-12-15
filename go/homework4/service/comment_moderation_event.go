package service

import (
	"context"
	"fmt"
	"log/slog"

	"blog/models"
	"blog/pkg/eventqueue"
)

// ModerationAuditEventKind 是审核审计事件类型。
const ModerationAuditEventKind = "comment_moderation_audit"

// ModerationAuditEvent 是审核审计事件载荷，只含非敏感 ID 与状态。
type ModerationAuditEvent struct {
	CommentID uint
	PostID    uint
	Status    string
}

// EventSubmitter 是 CommentService 依赖的最小异步提交接口。
type EventSubmitter interface {
	Submit(key string, ev eventqueue.Event) error
}

// WithEventSubmitter 注入事件队列；未注入时审核不提交审计事件。
func (s *CommentService) WithEventSubmitter(sub EventSubmitter) *CommentService {
	s.events = sub
	return s
}

// ModerationAuditKey 生成审核事件幂等键。
func ModerationAuditKey(commentID uint, status string) string {
	return fmt.Sprintf("comment_moderation:%d:%s", commentID, status)
}

// submitModerationAudit 非阻塞提交审核审计事件；失败不影响审核结果，
// 提交拒绝由队列侧计数并记录不含载荷的告警日志。
func (s *CommentService) submitModerationAudit(comment *models.Comment) {
	if s.events == nil {
		return
	}
	_ = s.events.Submit(
		ModerationAuditKey(comment.ID, comment.Status),
		eventqueue.Event{
			Kind: ModerationAuditEventKind,
			Payload: ModerationAuditEvent{
				CommentID: comment.ID,
				PostID:    comment.PostID,
				Status:    comment.Status,
			},
		},
	)
}

// NewModerationAuditHandler 返回写结构化审核审计日志的 handler。
// 日志只包含事件类型、评论/文章 ID 与状态，不包含正文、邮箱或凭据。
func NewModerationAuditHandler(log *slog.Logger) eventqueue.Handler {
	return func(ctx context.Context, ev eventqueue.Event) error {
		if ev.Kind != ModerationAuditEventKind {
			return fmt.Errorf("unexpected event kind %q", ev.Kind)
		}
		audit, ok := ev.Payload.(ModerationAuditEvent)
		if !ok {
			return fmt.Errorf("unexpected payload type for %s", ev.Kind)
		}
		if log != nil {
			log.Info("评论审核审计",
				"event", ModerationAuditEventKind,
				"comment_id", audit.CommentID,
				"post_id", audit.PostID,
				"status", audit.Status,
			)
		}
		return nil
	}
}
