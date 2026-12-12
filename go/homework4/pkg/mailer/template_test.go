package mailer

import (
	"strings"
	"testing"

	"blog/models"
)

func TestMessageIDForIsDeterministic(t *testing.T) {
	got := MessageIDFor(42)
	want := "<notification-42@blog.local>"
	if got != want {
		t.Fatalf("MessageIDFor(42) = %q, 期望 %q", got, want)
	}
	if again := MessageIDFor(42); again != got {
		t.Fatalf("同一 delivery_id 的 Message-ID 不稳定: %q vs %q", got, again)
	}
	if MessageIDFor(43) == got {
		t.Fatal("不同 delivery_id 的 Message-ID 不应相同")
	}
}

func TestMessageIDForVerifyChangesWithToken(t *testing.T) {
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	a := MessageIDForVerify(11, hashA)
	b := MessageIDForVerify(11, hashB)
	if a == b {
		t.Fatalf("同一投递换 token 后 Message-ID 不应相同: %q", a)
	}
	if again := MessageIDForVerify(11, hashA); again != a {
		t.Fatalf("相同输入下 Message-ID 不稳定: %q vs %q", a, again)
	}
	if MessageIDForVerify(12, hashA) == a {
		t.Fatal("不同 delivery_id 的 Message-ID 不应相同")
	}
	if !strings.HasPrefix(a, "<notification-11-") {
		t.Fatalf("Message-ID 格式不对: %q", a)
	}
}

func TestRenderRegisterWelcome(t *testing.T) {
	msg, err := Render(
		models.NotificationEventRegisterWelcome,
		TemplateData{"nickname": "alice"},
		"alice@example.com",
		MessageIDFor(1),
	)
	if err != nil {
		t.Fatalf("Render 返回错误: %v", err)
	}
	if msg.To != "alice@example.com" || msg.MessageID != MessageIDFor(1) {
		t.Fatalf("收件人或 Message-ID 未透传: %+v", msg)
	}
	if msg.Subject != "欢迎加入博客" {
		t.Fatalf("主题 = %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, "alice") || !strings.Contains(msg.HTML, "alice") {
		t.Fatalf("欢迎信应包含昵称，text=%q html=%q", msg.Text, msg.HTML)
	}
}

func TestRenderLoginAlert(t *testing.T) {
	msg, err := Render(models.NotificationEventLoginAlert, TemplateData{}, "bob@example.com", MessageIDFor(2))
	if err != nil {
		t.Fatalf("Render 返回错误: %v", err)
	}
	if msg.Subject != "新登录提醒" {
		t.Fatalf("主题 = %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, "登录") || !strings.Contains(msg.HTML, "登录") {
		t.Fatalf("登录提醒内容缺失: text=%q html=%q", msg.Text, msg.HTML)
	}
}

func TestRenderPasswordChanged(t *testing.T) {
	msg, err := Render(models.NotificationEventPasswordChanged, TemplateData{}, "bob@example.com", MessageIDFor(3))
	if err != nil {
		t.Fatalf("Render 返回错误: %v", err)
	}
	if msg.Subject != "密码已修改" {
		t.Fatalf("主题 = %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, "密码") || !strings.Contains(msg.HTML, "密码") {
		t.Fatalf("改密通知内容缺失: text=%q html=%q", msg.Text, msg.HTML)
	}
}

func TestRenderCommentModeration(t *testing.T) {
	tests := []struct {
		name       string
		postID     any
		wantPostID string
		status     string
		wantStatus string
	}{
		{"已通过-int", 12, "12", models.CommentStatusApproved, "已通过"},
		{"未通过-float64", float64(34), "34", models.CommentStatusRejected, "未通过"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg, err := Render(models.NotificationEventCommentModeration, TemplateData{
				"post_id": tt.postID,
				"status":  tt.status,
			}, "carol@example.com", MessageIDFor(4))
			if err != nil {
				t.Fatalf("Render 返回错误: %v", err)
			}
			if msg.Subject != "评论审核结果" {
				t.Fatalf("主题 = %q", msg.Subject)
			}
			if !strings.Contains(msg.Text, "#"+tt.wantPostID) || !strings.Contains(msg.HTML, "#"+tt.wantPostID) {
				t.Fatalf("正文缺少文章编号 #%s: text=%q html=%q", tt.wantPostID, msg.Text, msg.HTML)
			}
			if !strings.Contains(msg.Text, tt.wantStatus) || !strings.Contains(msg.HTML, tt.wantStatus) {
				t.Fatalf("审核状态映射错误: text=%q html=%q 期望包含 %q", msg.Text, msg.HTML, tt.wantStatus)
			}
			if strings.Contains(msg.Text, tt.status) {
				t.Fatalf("正文不应出现原始状态值 %q: %q", tt.status, msg.Text)
			}
		})
	}
}

func TestRenderRegisterVerify(t *testing.T) {
	verifyURL := "https://blog.example.com/api/v1/auth/verify-email?token=abc123"
	msg, err := Render(
		models.NotificationEventRegisterVerify,
		TemplateData{
			"verify_url": verifyURL,
			"password":   "s3cret-password", // 不应出现在邮件里
		},
		"alice@example.com",
		MessageIDFor(6),
	)
	if err != nil {
		t.Fatalf("Render 返回错误: %v", err)
	}
	if msg.Subject != "验证你的邮箱" {
		t.Fatalf("主题 = %q", msg.Subject)
	}
	if !strings.Contains(msg.Text, verifyURL) || !strings.Contains(msg.HTML, verifyURL) {
		t.Fatalf("验证邮件缺少完整链接: text=%q html=%q", msg.Text, msg.HTML)
	}
	if strings.Contains(msg.Text, "s3cret-password") || strings.Contains(msg.HTML, "s3cret-password") {
		t.Fatal("验证邮件不应包含密码字段")
	}
}

func TestRenderRegisterVerifyRejectsMissingURL(t *testing.T) {
	cases := []TemplateData{
		{},                    // 完全没有 verify_url
		{"verify_url": ""},    // 空串
		{"verify_url": "   "}, // 只有空白
		{"verify_url": 123},   // 类型不对
	}
	for _, data := range cases {
		if _, err := Render(models.NotificationEventRegisterVerify, data, "a@example.com", ""); err == nil {
			t.Fatalf("缺少合法 verify_url 应返回错误: %v", data)
		}
	}
}

func TestRenderRejectsUnknownEventType(t *testing.T) {
	if _, err := Render("promo_blast", TemplateData{}, "a@example.com", ""); err == nil {
		t.Fatal("未知事件类型应返回错误")
	}
}

func TestRenderRejectsMissingOrInvalidPostID(t *testing.T) {
	cases := []TemplateData{
		{"status": models.CommentStatusApproved},
		{"post_id": "not-a-number", "status": models.CommentStatusApproved},
		{"post_id": -1, "status": models.CommentStatusApproved},
		{"post_id": float64(-5), "status": models.CommentStatusApproved},
	}
	for _, data := range cases {
		if _, err := Render(models.NotificationEventCommentModeration, data, "a@example.com", ""); err == nil {
			t.Fatalf("非法 post_id 应返回错误: %v", data)
		}
	}
}

func TestRenderRejectsUnknownModerationStatus(t *testing.T) {
	if _, err := Render(models.NotificationEventCommentModeration, TemplateData{
		"post_id": 1,
		"status":  "pending",
	}, "a@example.com", ""); err == nil {
		t.Fatal("审核状态非法应返回错误")
	}
}

func TestRenderIgnoresSensitiveExtraData(t *testing.T) {
	msg, err := Render(models.NotificationEventRegisterWelcome, TemplateData{
		"nickname": "alice",
		"password": "s3cret-password",
		"token":    "raw-token-value",
		"comment":  "这是评论正文",
	}, "alice@example.com", MessageIDFor(5))
	if err != nil {
		t.Fatalf("Render 返回错误: %v", err)
	}
	all := msg.Subject + msg.Text + msg.HTML
	for _, secret := range []string{"s3cret-password", "raw-token-value", "这是评论正文"} {
		if strings.Contains(all, secret) {
			t.Fatalf("邮件不应包含模板数据里的敏感字段 %q: %q", secret, all)
		}
	}
}

func TestRenderAllKnownEventsHaveTemplates(t *testing.T) {
	for _, eventType := range []string{
		models.NotificationEventRegisterWelcome,
		models.NotificationEventRegisterVerify,
		models.NotificationEventLoginAlert,
		models.NotificationEventPasswordChanged,
		models.NotificationEventCommentModeration,
	} {
		if _, ok := templates[eventType]; !ok {
			t.Fatalf("缺少事件模板: %s", eventType)
		}
	}
}
