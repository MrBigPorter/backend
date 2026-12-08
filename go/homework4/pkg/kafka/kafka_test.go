package kafka

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestNewProducerClose 验证 broker 不可达时构造不会失败（首次发送才连接），Close 可安全调用。
func TestNewProducerClose(t *testing.T) {
	p, err := NewProducer([]string{"127.0.0.1:1"})
	if err != nil {
		t.Fatalf("NewProducer() error = %v, 期望 nil", err)
	}
	p.Close()
}

// TestProduceReportsTopicAndKey 验证发送失败时错误里带 topic/key，且不带消息体。
func TestProduceReportsTopicAndKey(t *testing.T) {
	p, err := NewProducer([]string{"127.0.0.1:1"})
	if err != nil {
		t.Fatalf("NewProducer() error = %v", err)
	}
	defer p.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	secret := "不会出现在错误里的消息体"
	err = p.Produce(ctx, Message{Topic: "video.transcode.jobs", Key: "42", Value: []byte(secret)})
	if err == nil {
		t.Fatal("Produce() error = nil, 期望连接失败")
	}
	msg := err.Error()
	if !strings.Contains(msg, "topic=video.transcode.jobs") {
		t.Fatalf("错误缺少 topic: %s", msg)
	}
	if !strings.Contains(msg, "key=42") {
		t.Fatalf("错误缺少 key: %s", msg)
	}
	if strings.Contains(msg, secret) {
		t.Fatalf("错误泄漏了消息体: %s", msg)
	}
}

// TestConsumerCommitRejectsRecordWithoutRaw 验证 fake 构造的记录（无原始句柄）不会被提交。
func TestConsumerCommitRejectsRecordWithoutRaw(t *testing.T) {
	c := &franzConsumer{}
	err := c.Commit(context.Background(), []Record{{Topic: "t", Partition: 0, Offset: 1}})
	if err == nil {
		t.Fatal("Commit() error = nil, 期望缺少原始句柄")
	}
	if !strings.Contains(err.Error(), "原始句柄") {
		t.Fatalf("错误文案不符: %v", err)
	}
}

// TestConsumerPollStopsOnCanceledContext 验证 ctx 取消时 Poll 返回错误而不是空转。
func TestConsumerPollStopsOnCanceledContext(t *testing.T) {
	c, err := NewConsumer([]string{"127.0.0.1:1"}, "test-group", []string{"test-topic"}, time.Second)
	if err != nil {
		t.Fatalf("NewConsumer() error = %v", err)
	}
	defer c.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.Poll(ctx); err == nil {
		t.Fatal("Poll() error = nil, 期望 context canceled")
	}
}
