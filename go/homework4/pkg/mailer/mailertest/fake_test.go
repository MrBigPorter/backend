package mailertest_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"blog/pkg/mailer"
	"blog/pkg/mailer/mailertest"
)

func TestFakeRecordsSentMessages(t *testing.T) {
	fake := mailertest.New()
	ctx := context.Background()

	if err := fake.Send(ctx, mailer.Message{To: "alice@example.com", Subject: "hi"}); err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	sent := fake.Sent()
	if len(sent) != 1 || sent[0].To != "alice@example.com" {
		t.Fatalf("记录的消息不对: %+v", sent)
	}

	// 返回的是副本，改切片不影响 Fake 内部状态。
	sent[0].To = "mutated"
	if got := fake.Sent()[0].To; got != "alice@example.com" {
		t.Fatalf("Sent() 应返回副本，得到 %q", got)
	}
}

func TestFakeFailWithRecordsNothing(t *testing.T) {
	fake := mailertest.New()
	injected := errors.New("smtp down")
	fake.FailWith(injected)

	err := fake.Send(context.Background(), mailer.Message{To: "alice@example.com"})
	if !errors.Is(err, injected) {
		t.Fatalf("err = %v，期望注入的错误", err)
	}
	if got := len(fake.Sent()); got != 0 {
		t.Fatalf("失败时不应记录消息，得到 %d 条", got)
	}

	fake.FailWith(nil)
	if err := fake.Send(context.Background(), mailer.Message{To: "alice@example.com"}); err != nil {
		t.Fatalf("恢复后 Send 失败: %v", err)
	}
	if got := len(fake.Sent()); got != 1 {
		t.Fatalf("恢复后应记录 1 条，得到 %d 条", got)
	}
}

func TestFakeReset(t *testing.T) {
	fake := mailertest.New()
	fake.FailWith(errors.New("boom"))
	fake.Reset()

	if err := fake.Send(context.Background(), mailer.Message{To: "a@b"}); err != nil {
		t.Fatalf("Reset 后失败: %v", err)
	}
	if got := len(fake.Sent()); got != 1 {
		t.Fatalf("Reset 后应重新记录，得到 %d 条", got)
	}
}

func TestFakeConcurrentSends(t *testing.T) {
	fake := mailertest.New()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = fake.Send(context.Background(), mailer.Message{To: "alice@example.com"})
		}()
	}
	wg.Wait()

	if got := len(fake.Sent()); got != 20 {
		t.Fatalf("并发发送后记录 %d 条，期望 20", got)
	}
}
