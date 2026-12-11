// Package mailertest 提供 mailer.Mailer 的测试替身。
// worker 和模板测试一律用它，不连真实 SMTP。
package mailertest

import (
	"context"
	"sync"

	"blog/pkg/mailer"
)

// Fake 记录每次 Send 的消息，并可注入发送错误。
// 所有方法都可并发调用。
type Fake struct {
	mu       sync.Mutex
	sent     []mailer.Message
	failWith error
}

// New 返回一个空 Fake。
func New() *Fake { return &Fake{} }

// Send 实现 mailer.Mailer。注入了错误时返回该错误且不记录消息，
// 方便测试「失败后重试」与「DLQ」分支。
func (f *Fake) Send(ctx context.Context, msg mailer.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return f.failWith
	}
	f.sent = append(f.sent, msg)
	return nil
}

// Sent 返回已发送消息的副本，调用方修改切片不会影响 Fake。
func (f *Fake) Sent() []mailer.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mailer.Message(nil), f.sent...)
}

// FailWith 设置后续 Send 返回的错误；传 nil 恢复正常。
func (f *Fake) FailWith(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failWith = err
}

// Reset 清空已记录的消息和注入的错误。
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = nil
	f.failWith = nil
}
