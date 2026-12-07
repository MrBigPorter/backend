package kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

// Message 是待发布的一条消息。
type Message struct {
	Topic string
	Key   string
	Value []byte
}

// Producer 只负责把一条消息发到 Kafka；重试、退避由调用方决定。
type Producer interface {
	Produce(ctx context.Context, msg Message) error
	Close()
}

// Record 是消费到的一条消息。
type Record struct {
	Topic     string
	Partition int32
	Offset    int64
	Key       []byte
	Value     []byte

	// raw 保存 franz-go 的原始记录，CommitRecords 需要它。
	// fake 构造的 Record 这里是 nil，fake 的 Commit 不读它。
	raw *kgo.Record
}

// Consumer 一次拉一批，处理成功后由调用方显式 Commit。
type Consumer interface {
	Poll(ctx context.Context) ([]Record, error)
	Commit(ctx context.Context, records []Record) error
	Close()
}
