package mailer_test

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"blog/pkg/mailer"
)

func TestPermanentNilReturnsNil(t *testing.T) {
	if err := mailer.Permanent(nil); err != nil {
		t.Fatalf("Permanent(nil) = %v，期望 nil", err)
	}
}

func TestPermanentWrapsAndUnwraps(t *testing.T) {
	inner := errors.New("550 mailbox unavailable")
	err := mailer.Permanent(inner)

	if !strings.Contains(err.Error(), inner.Error()) {
		t.Fatalf("Error() = %q，应包含底层错误 %q", err.Error(), inner.Error())
	}
	if !errors.Is(err, inner) {
		t.Fatal("errors.Is 应能穿透 PermanentError 找到底层错误")
	}
}

func TestIsRetryable(t *testing.T) {
	t.Run("nil 不重试", func(t *testing.T) {
		if mailer.IsRetryable(nil) {
			t.Fatal("nil 错误不应被判为可重试")
		}
	})

	t.Run("未分类错误默认可重试", func(t *testing.T) {
		if !mailer.IsRetryable(io.ErrUnexpectedEOF) {
			t.Fatal("未分类的网络错误应可重试")
		}
	})

	t.Run("永久错误不可重试", func(t *testing.T) {
		if mailer.IsRetryable(mailer.Permanent(errors.New("bad address"))) {
			t.Fatal("PermanentError 不应可重试")
		}
	})

	t.Run("包装后仍是永久错误", func(t *testing.T) {
		wrapped := fmt.Errorf("worker: send: %w", mailer.Permanent(errors.New("rejected")))
		if mailer.IsRetryable(wrapped) {
			t.Fatal("多层包装的 PermanentError 仍应不可重试")
		}
	})
}
