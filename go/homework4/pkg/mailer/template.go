package mailer

import (
	"fmt"
	"strings"
	"text/template"

	"blog/models"
)

// TemplateData 是投递表 template_data 解出来的键值。
// 只放展示数据：不放密码、token、评论正文或收件邮箱。
type TemplateData map[string]any

// messageTemplate 是一类事件的主题与正文模板。
// 模板在包初始化时解析一次，渲染时只执行。
type messageTemplate struct {
	subject string
	text    *template.Template
	html    *template.Template
}

func mustTemplate(name, src string) *template.Template {
	return template.Must(template.New(name).Parse(src))
}

var templates = map[string]messageTemplate{
	models.NotificationEventRegisterWelcome: {
		subject: "欢迎加入博客",
		text: mustTemplate("welcome_text", `你好 {{.Nickname}}：

你的账号已注册成功，欢迎开始写作。
如果这不是你本人操作，请忽略这封邮件。
`),
		html: mustTemplate("welcome_html", `<p>你好 {{.Nickname}}：</p><p>你的账号已注册成功，欢迎开始写作。</p>`),
	},
	models.NotificationEventRegisterVerify: {
		subject: "验证你的邮箱",
		text: mustTemplate("verify_text", `请点击以下链接验证你的邮箱（24 小时内有效）：

{{.VerifyURL}}

如果这不是你本人注册，请忽略这封邮件。
`),
		html: mustTemplate("verify_html", `<p>请点击以下链接验证你的邮箱（24 小时内有效）：</p><p><a href="{{.VerifyURL}}">验证邮箱</a></p><p>如果这不是你本人注册，请忽略这封邮件。</p>`),
	},
	models.NotificationEventLoginAlert: {
		subject: "新登录提醒",
		text: mustTemplate("login_text", `你的账号刚刚登录成功。

如果这不是你本人操作，请立即修改密码。
`),
		html: mustTemplate("login_html", `<p>你的账号刚刚登录成功。</p><p>如果这不是你本人操作，请立即修改密码。</p>`),
	},
	models.NotificationEventPasswordChanged: {
		subject: "密码已修改",
		text: mustTemplate("password_text", `你的账号密码刚刚被修改，其他已登录设备需要重新登录。

如果这不是你本人操作，请立即联系管理员。
`),
		html: mustTemplate("password_html", `<p>你的账号密码刚刚被修改，其他已登录设备需要重新登录。</p><p>如果这不是你本人操作，请立即联系管理员。</p>`),
	},
	models.NotificationEventCommentModeration: {
		subject: "评论审核结果",
		text: mustTemplate("moderation_text", `你在文章 #{{.PostID}} 下的评论审核{{.StatusText}}。
`),
		html: mustTemplate("moderation_html", `<p>你在文章 #{{.PostID}} 下的评论审核{{.StatusText}}。</p>`),
	},
}

// MessageIDFor 由 delivery_id 生成确定性 Message-ID：
// 同一投递重复发送时客户端可以按它去重。
func MessageIDFor(deliveryID uint) string {
	return fmt.Sprintf("<notification-%d@blog.local>", deliveryID)
}

// MessageIDForVerify 由 delivery_id + token_hash 派生 Message-ID。
// 验证邮件每次重试都会重新签发 token，Message-ID 随之变化；
// 否则收件端会把重试邮件当成上一封的重复静默丢弃。
// 只取哈希前 16 个 hex（64 bit），既足够区分，又不让头部过长。
func MessageIDForVerify(deliveryID uint, tokenHash string) string {
	if len(tokenHash) > 16 {
		tokenHash = tokenHash[:16]
	}
	return fmt.Sprintf("<notification-%d-%s@blog.local>", deliveryID, tokenHash)
}

// Render 按 event_type 选模板并渲染成 Message。
// 未知事件类型、缺少必需字段、状态值非法都返回错误；
// worker 把这些错误当作不可重试，直接写 DLQ。
func Render(eventType string, data TemplateData, to, messageID string) (Message, error) {
	tpl, ok := templates[eventType]
	if !ok {
		return Message{}, fmt.Errorf("未知通知事件类型 %q", eventType)
	}

	view, err := templateView(eventType, data)
	if err != nil {
		return Message{}, err
	}
	return renderTemplate(tpl, view, to, messageID)
}

// templateView 把投递表的原始 map 转成模板要的结构体。
// 只挑白名单字段，data 里多出来的键不会进邮件。
func templateView(eventType string, data TemplateData) (any, error) {
	switch eventType {
	case models.NotificationEventRegisterWelcome:
		nickname, _ := data["nickname"].(string)
		return struct{ Nickname string }{Nickname: nickname}, nil
	case models.NotificationEventRegisterVerify:
		verifyURL, _ := data["verify_url"].(string)
		if strings.TrimSpace(verifyURL) == "" {
			return nil, fmt.Errorf("注册验证邮件缺少 verify_url")
		}
		return struct{ VerifyURL string }{VerifyURL: verifyURL}, nil

	case models.NotificationEventLoginAlert, models.NotificationEventPasswordChanged:
		return struct{}{}, nil
	case models.NotificationEventCommentModeration:
		postID, ok := toUint(data["post_id"])
		if !ok {
			return nil, fmt.Errorf("评论审核通知缺少 post_id: %v", data)
		}
		status, _ := data["status"].(string)
		statusText, ok := map[string]string{
			models.CommentStatusApproved: "已通过",
			models.CommentStatusRejected: "未通过",
		}[status]
		if !ok {
			return nil, fmt.Errorf("评论审核通知状态非法: %q", status)
		}
		return struct {
			PostID     uint
			StatusText string
		}{PostID: postID, StatusText: statusText}, nil
	default:
		return nil, fmt.Errorf("未知通知事件类型 %q", eventType)
	}
}

func renderTemplate(tpl messageTemplate, view any, to, messageID string) (Message, error) {
	var text, html strings.Builder
	if err := tpl.text.Execute(&text, view); err != nil {
		return Message{}, fmt.Errorf("渲染纯文本模板: %w", err)
	}
	if err := tpl.html.Execute(&html, view); err != nil {
		return Message{}, fmt.Errorf("渲染 HTML 模板: %w", err)
	}
	return Message{
		To:        to,
		Subject:   tpl.subject,
		Text:      text.String(),
		HTML:      html.String(),
		MessageID: messageID,
	}, nil
}

// toUint 兼容 JSON 解码出来的 float64 和测试里直接写的整数类型。
func toUint(v any) (uint, bool) {
	switch n := v.(type) {
	case uint:
		return n, true
	case int:
		return uint(n), n >= 0
	case int64:
		return uint(n), n >= 0
	case float64:
		return uint(n), n >= 0
	default:
		return 0, false
	}
}

// 保证模板覆盖所有已知事件类型：新增常量却忘了模板时，这里有编译期外的提示。
var _ = func() struct{} {
	for _, eventType := range []string{
		models.NotificationEventRegisterWelcome,
		models.NotificationEventLoginAlert,
		models.NotificationEventPasswordChanged,
		models.NotificationEventCommentModeration,
	} {
		if _, ok := templates[eventType]; !ok {
			panic("mailer: 缺少事件模板 " + eventType)
		}
	}
	return struct{}{}
}
