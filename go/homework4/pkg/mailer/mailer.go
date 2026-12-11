package mailer

import (
	"context"
	"errors"
	"fmt"
)

// Message 是一封待发邮件。HTML 为空时只发纯文本。
type Message struct {
	To        string
	Subject   string
	Text      string
	HTML      string
	MessageID string
	Headers   map[string]string
}

// Mailer 是发送邮件的唯一入口。
// worker 只依赖这个接口：生产用 SMTP 实现，测试用 mailertest.Fake。
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// PermanentError 标记不可重试的发送错误：
// 收件人地址非法、SMTP 5xx 永久拒绝等，重试多少次都一样。
// 注意 SMTP 4xx 是临时失败，交给 IsRetryable 默认按可重试处理。
type PermanentError struct {
	Err error
}

func (e *PermanentError) Error() string {
	return fmt.Sprintf("mailer: 永久失败: %v", e.Err)
}

func (e *PermanentError) Unwrap() error {
	return e.Err
}

// Permanent 把 err 包装成不可重试错误；err 为 nil 时返回 nil。
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// IsRetryable 判断错误是否值得重试。
// 未分类的错误（网络超时、连接断开、临时故障）默认可重试；
// 只有 PermanentError 返回 false。
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var permanent *PermanentError
	return !errors.As(err, &permanent)
}
