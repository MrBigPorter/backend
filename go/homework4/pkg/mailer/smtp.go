package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// SMTP 的三种加密模式。
const (
	TLSModeNone     = "none"     // 明文，只用于本地 Mailpit
	TLSModeStartTLS = "starttls" // 先明文连接，再升级 TLS（587 常见）
	TLSModeTLS      = "tls"      // 一连接就是 TLS（465 常见）
)

// SMTPOptions 是 SMTP 实现的构造参数，对应 config 里的 smtp_* 字段。
type SMTPOptions struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string // 发件地址，Mailpit 本地可随意填
	FromName string
	TLSMode  string // none/starttls/tls
	Timeout  time.Duration
}

type smtpMailer struct {
	opts SMTPOptions
	from string // 已格式化的 From 头
}

// NewSMTP 校验参数并返回 Mailer 实现；只做校验，不建立连接。
// mail_enabled=false 时 worker 根本不会构造它，因此这里不探测服务器。
func NewSMTP(opts SMTPOptions) (Mailer, error) {
	if strings.TrimSpace(opts.Host) == "" {
		return nil, errors.New("smtp host 不能为空")
	}
	if opts.Port < 1 || opts.Port > 65535 {
		return nil, fmt.Errorf("smtp port 必须在 1-65535，得到 %d", opts.Port)
	}
	if strings.TrimSpace(opts.From) == "" {
		return nil, errors.New("smtp from 不能为空")
	}
	switch opts.TLSMode {
	case TLSModeNone, TLSModeStartTLS, TLSModeTLS:
	default:
		return nil, fmt.Errorf("smtp tls_mode 只能是 none/starttls/tls，得到 %q", opts.TLSMode)
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}

	from := opts.From
	if opts.FromName != "" {
		from = mime.QEncoding.Encode("utf-8", opts.FromName) + " <" + opts.From + ">"
	}
	return &smtpMailer{opts: opts, from: from}, nil
}

// Send 按 SMTP 协议的固定顺序完成一次投递：
// 连接 → 握手 → (STARTTLS) → (认证) → MAIL FROM → RCPT TO → DATA → QUIT。
func (m *smtpMailer) Send(ctx context.Context, msg Message) error {
	if strings.TrimSpace(msg.To) == "" {
		return Permanent(errors.New("收件人不能为空"))
	}
	// 解析地址而不是直接拼进 RCPT TO：换行会让收件人字段注入额外 SMTP 命令。
	to, err := mail.ParseAddress(strings.TrimSpace(msg.To))
	if err != nil {
		return Permanent(fmt.Errorf("收件人地址非法: %w", err))
	}
	data, err := m.build(msg)
	if err != nil {
		return err
	}

	// 整个 SMTP 对话共用一个超时，避免单步卡住 worker。
	ctx, cancel := context.WithTimeout(ctx, m.opts.Timeout)
	defer cancel()

	addr := net.JoinHostPort(m.opts.Host, strconv.Itoa(m.opts.Port))
	dialer := &net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		// 连不上多半是网络/服务未起，默认可重试。
		return fmt.Errorf("连接 SMTP %s: %w", addr, err)
	}
	if m.opts.TLSMode == TLSModeTLS {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: m.opts.Host})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return fmt.Errorf("TLS 握手 %s: %w", addr, err)
		}
		conn = tlsConn
	}
	defer func() { _ = conn.Close() }()

	// 超时和取消都要能打断阻塞读写：deadline 管超时，AfterFunc 管停机。
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("设置 SMTP 超时 %s: %w", addr, err)
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	client, err := smtp.NewClient(conn, m.opts.Host)
	if err != nil {
		return fmt.Errorf("SMTP 握手: %w", err)
	}
	defer func() { _ = client.Close() }()

	if m.opts.TLSMode == TLSModeStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("SMTP 服务器不支持 STARTTLS")
		}
		if err := client.StartTLS(&tls.Config{ServerName: m.opts.Host}); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}
	if m.opts.Username != "" {
		auth := smtp.PlainAuth("", m.opts.Username, m.opts.Password, m.opts.Host)
		if err := client.Auth(auth); err != nil {
			return classifySMTPError("认证", err)
		}
	}
	if err := client.Mail(m.opts.From); err != nil {
		return classifySMTPError("MAIL FROM", err)
	}
	if err := client.Rcpt(to.Address); err != nil {
		return classifySMTPError("RCPT TO", err)
	}
	w, err := client.Data()
	if err != nil {
		return classifySMTPError("DATA", err)
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("写入邮件正文: %w", err)
	}
	if err := w.Close(); err != nil {
		return classifySMTPError("结束 DATA", err)
	}
	// DATA 关闭成功即服务器已接收；Quit 失败不能触发重发，否则重复投递。
	_ = client.Quit()
	return nil
}

// classifySMTPError 把 SMTP 5xx 标成不可重试；4xx 与网络错误保持可重试。
func classifySMTPError(stage string, err error) error {
	var tpErr *textproto.Error
	if errors.As(err, &tpErr) && tpErr.Code >= 500 {
		return Permanent(fmt.Errorf("%s: %w", stage, err))
	}
	return fmt.Errorf("%s: %w", stage, err)
}

// build 拼出完整的邮件字节：头 + 空行 + 正文。
// 有 HTML 时用 multipart/alternative 同时携带纯文本与 HTML 两个版本。
func (m *smtpMailer) build(msg Message) ([]byte, error) {
	var b bytes.Buffer
	header := func(k, v string) {
		if v == "" {
			return
		}
		// 去掉 CR/LF，防止 Subject/To 注入额外头。
		v = strings.ReplaceAll(v, "\r", "")
		v = strings.ReplaceAll(v, "\n", "")
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}

	header("From", m.from)
	header("To", msg.To)
	header("Subject", mime.QEncoding.Encode("utf-8", msg.Subject))
	header("Message-ID", msg.MessageID)
	header("Date", time.Now().Format(time.RFC1123Z))
	header("MIME-Version", "1.0")
	for k, v := range msg.Headers {
		header(k, v)
	}

	if msg.HTML == "" {
		header("Content-Type", `text/plain; charset="UTF-8"`)
		b.WriteString("\r\n")
		b.WriteString(msg.Text)
		b.WriteString("\r\n")
		return b.Bytes(), nil
	}

	const boundary = "mailer-boundary"
	header("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	fmt.Fprintf(&b, "\r\n--%s\r\n", boundary)
	fmt.Fprintf(&b, "Content-Type: text/plain; charset=\"UTF-8\"\r\n\r\n%s\r\n", msg.Text)
	fmt.Fprintf(&b, "--%s\r\n", boundary)
	fmt.Fprintf(&b, "Content-Type: text/html; charset=\"UTF-8\"\r\n\r\n%s\r\n", msg.HTML)
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes(), nil
}
