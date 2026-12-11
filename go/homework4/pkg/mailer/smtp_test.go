package mailer_test

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/pkg/mailer"
)

// fakeSMTPServer 是最小的 SMTP 服务器：只实现一次投递需要的命令，
// 并允许把 RCPT TO 的应答改成 5xx/4xx 来测错误分类。
type fakeSMTPServer struct {
	ln        net.Listener
	rcptReply string

	mu   sync.Mutex
	data []byte
}

func newFakeSMTPServer(t *testing.T, rcptReply string) *fakeSMTPServer {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听测试端口失败: %v", err)
	}
	s := &fakeSMTPServer{ln: ln, rcptReply: rcptReply}
	go s.serve()
	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *fakeSMTPServer) hostPort(t *testing.T) (string, int) {
	t.Helper()

	host, portStr, err := net.SplitHostPort(s.ln.Addr().String())
	if err != nil {
		t.Fatalf("解析测试端口失败: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("解析测试端口号失败: %v", err)
	}
	return host, port
}

func (s *fakeSMTPServer) received() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.data...)
}

func (s *fakeSMTPServer) serve() {
	conn, err := s.ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	reply := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	reply("220 fake ESMTP")
	r := bufio.NewReader(conn)

	for {
		raw, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line := strings.TrimRight(raw, "\r\n")
		upper := strings.ToUpper(line)

		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			reply("250-fake")
			reply("250 OK")
		case strings.HasPrefix(upper, "MAIL FROM"):
			reply("250 OK")
		case strings.HasPrefix(upper, "RCPT TO"):
			reply(s.rcptReply)
			if !strings.HasPrefix(s.rcptReply, "250") {
				return
			}
		case upper == "DATA":
			reply("354 go ahead")
			var body strings.Builder
			for {
				dl, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if dl == ".\r\n" {
					break
				}
				body.WriteString(dl)
			}
			s.mu.Lock()
			s.data = []byte(body.String())
			s.mu.Unlock()
			reply("250 OK")
		case upper == "QUIT":
			reply("221 Bye")
			return
		default:
			reply("250 OK")
		}
	}
}

func TestNewSMTPValidatesOptions(t *testing.T) {
	valid := mailer.SMTPOptions{Host: "localhost", Port: 1025, From: "noreply@blog.local", TLSMode: mailer.TLSModeNone}

	tests := []struct {
		name    string
		mutate  func(*mailer.SMTPOptions)
		wantErr bool
	}{
		{"合法参数", func(*mailer.SMTPOptions) {}, false},
		{"空 host", func(o *mailer.SMTPOptions) { o.Host = "" }, true},
		{"端口 0", func(o *mailer.SMTPOptions) { o.Port = 0 }, true},
		{"端口过大", func(o *mailer.SMTPOptions) { o.Port = 70000 }, true},
		{"空 from", func(o *mailer.SMTPOptions) { o.From = "" }, true},
		{"非法 tls_mode", func(o *mailer.SMTPOptions) { o.TLSMode = "ssl" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := valid
			tt.mutate(&opts)
			_, err := mailer.NewSMTP(opts)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NewSMTP err = %v，wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestSMTPRejectsInvalidRecipientAsPermanent(t *testing.T) {
	m, err := mailer.NewSMTP(mailer.SMTPOptions{
		Host: "127.0.0.1", Port: 1, From: "noreply@blog.local", TLSMode: mailer.TLSModeNone,
	})
	if err != nil {
		t.Fatalf("NewSMTP 失败: %v", err)
	}

	for _, to := range []string{"", "  ", "alice@example.com\r\nBcc: evil@example.com"} {
		err := m.Send(context.Background(), mailer.Message{To: to})
		if err == nil {
			t.Fatalf("To=%q 应返回错误", to)
		}
		if mailer.IsRetryable(err) {
			t.Fatalf("To=%q 的错误应不可重试: %v", to, err)
		}
	}
}

func TestSMTPRcpt5xxIsPermanent(t *testing.T) {
	server := newFakeSMTPServer(t, "550 5.1.1 user unknown")
	host, port := server.hostPort(t)
	m, err := mailer.NewSMTP(mailer.SMTPOptions{
		Host: host, Port: port, From: "noreply@blog.local", TLSMode: mailer.TLSModeNone, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("NewSMTP 失败: %v", err)
	}

	err = m.Send(context.Background(), mailer.Message{To: "alice@example.com", Subject: "hi", Text: "hello"})
	if err == nil {
		t.Fatal("550 拒绝应返回错误")
	}
	if mailer.IsRetryable(err) {
		t.Fatalf("550 应不可重试: %v", err)
	}
	if !strings.Contains(err.Error(), "RCPT TO") {
		t.Fatalf("错误应标明阶段: %v", err)
	}
}

func TestSMTPRcpt4xxIsRetryable(t *testing.T) {
	server := newFakeSMTPServer(t, "450 4.2.0 try again later")
	host, port := server.hostPort(t)
	m, _ := mailer.NewSMTP(mailer.SMTPOptions{
		Host: host, Port: port, From: "noreply@blog.local", TLSMode: mailer.TLSModeNone, Timeout: time.Second,
	})

	err := m.Send(context.Background(), mailer.Message{To: "alice@example.com", Subject: "hi", Text: "hello"})
	if err == nil {
		t.Fatal("450 拒绝应返回错误")
	}
	if !mailer.IsRetryable(err) {
		t.Fatalf("450 应可重试: %v", err)
	}
}

func TestSMTPSendBuildsMultipartMessage(t *testing.T) {
	server := newFakeSMTPServer(t, "250 OK")
	host, port := server.hostPort(t)
	m, _ := mailer.NewSMTP(mailer.SMTPOptions{
		Host: host, Port: port, From: "noreply@blog.local", FromName: "博客", TLSMode: mailer.TLSModeNone, Timeout: time.Second,
	})

	err := m.Send(context.Background(), mailer.Message{
		To:        "alice@example.com",
		Subject:   "欢迎加入",
		Text:      "纯文本版本",
		HTML:      "<p>HTML 版本</p>",
		MessageID: "<delivery-9@blog.local>",
	})
	if err != nil {
		t.Fatalf("Send 失败: %v", err)
	}

	got := string(server.received())
	for _, want := range []string{
		"To: alice@example.com",
		"Message-ID: <delivery-9@blog.local>",
		`Content-Type: multipart/alternative; boundary="mailer-boundary"`,
		`Content-Type: text/plain; charset="UTF-8"`,
		`Content-Type: text/html; charset="UTF-8"`,
		"纯文本版本",
		"<p>HTML 版本</p>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("邮件缺少 %q:\n%s", want, got)
		}
	}
	// 中文主题必须编码，否则 SMTP 头不是 7bit 安全。
	if !strings.Contains(got, "Subject: =?utf-8?q?") {
		t.Fatalf("中文主题未编码:\n%s", got)
	}
}

func TestSMTPTimesOutOnSilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听测试端口失败: %v", err)
	}
	defer ln.Close()
	// 接受连接但永远不发 220 问候：模拟卡死的 SMTP。
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			t.Cleanup(func() { conn.Close() })
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	m, _ := mailer.NewSMTP(mailer.SMTPOptions{
		Host: host, Port: port, From: "noreply@blog.local", TLSMode: mailer.TLSModeNone, Timeout: 200 * time.Millisecond,
	})

	start := time.Now()
	err = m.Send(context.Background(), mailer.Message{To: "alice@example.com", Subject: "hi", Text: "hello"})
	if err == nil {
		t.Fatal("服务器不响应应超时")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("超时未生效，耗时 %v", elapsed)
	}
	if !mailer.IsRetryable(err) {
		t.Fatalf("超时应可重试: %v", err)
	}
}
