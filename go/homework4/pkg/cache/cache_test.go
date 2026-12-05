package cache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"blog/pkg/cache"
)

func TestNoop(t *testing.T) {
	ctx := context.Background()
	n := cache.Noop{}

	_, err := n.Get(ctx, "k")
	if !errors.Is(err, cache.ErrMiss) {
		t.Fatalf("Get err = %v，期望 ErrMiss", err)
	}

	if err := n.Set(ctx, "k", []byte("v"), time.Second); err != nil {
		t.Errorf("Set err = %v，期望 nil", err)
	}
	if err := n.Del(ctx, "k"); err != nil {
		t.Errorf("Del err = %v，期望 nil", err)
	}
	if err := n.Close(); err != nil {
		t.Errorf("Close err = %v，期望 nil", err)
	}
}

func TestPostKeys(t *testing.T) {
	if got := cache.PostDetailKey(1); got != "blog:v1:post:detail:1" {
		t.Fatalf("PostDetailKey = %q，期望 %q", got, "blog:v1:post:detail:1")
	}
	if got := cache.PostMissKey(1); got != "blog:v1:post:miss:1" {
		t.Fatalf("PostMissKey = %q，期望 %q", got, "blog:v1:post:miss:1")
	}
}
