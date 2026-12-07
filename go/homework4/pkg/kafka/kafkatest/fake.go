// Package kafkatest 提供内存版 Kafka，测试 relay/worker 时不连真实 broker。
package kafkatest

import (
	"context"
	"strconv"
	"sync"

	"blog/pkg/kafka"
)

// Fake 同时实现 kafka.Producer 和 kafka.Consumer。
// 只用于单协程测试，内部用 mutex 防误用。
type Fake struct {
	mu         sync.Mutex
	produced   []kafka.Message  // 生产过的消息，测试断言 key/topic 用
	pending    []kafka.Record   // 已生产、还没 Commit 的记录，Poll 反复返回它们
	committed  []kafka.Record   // 已提交的记录，测试断言提交了哪些
	offsets    map[string]int64 // topic → 下一条的 offset
	produceErr error
	pollErr    error
}

var (
	_ kafka.Producer = (*Fake)(nil)
	_ kafka.Consumer = (*Fake)(nil)
)

func New() *Fake {
	return &Fake{offsets: make(map[string]int64)}
}

// FailProduce 让下一次 Produce 返回 err；传 nil 恢复正常。
func (f *Fake) FailProduce(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.produceErr = err
}

// FailPoll 让下一次 Poll 返回 err；传 nil 恢复正常。
func (f *Fake) FailPoll(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pollErr = err
}

// Produce 模拟发布：记下消息，并追加到待消费队列。
// offset 按 topic 从 0 递增，与真实 Kafka 一致。
func (f *Fake) Produce(ctx context.Context, msg kafka.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// 真实 producer 在 ctx 取消时直接失败；fake 也照做，
	// 这样 relay 测试能模拟「停机时不要累加 attempts」的分支。
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.produceErr != nil {
		return f.produceErr
	}
	f.produced = append(f.produced, msg)

	offset := f.offsets[msg.Topic]
	f.offsets[msg.Topic] = offset + 1
	f.pending = append(f.pending, kafka.Record{
		Topic:     msg.Topic,
		Partition: 0,
		Offset:    offset,
		Key:       []byte(msg.Key),
		Value:     msg.Value,
	})
	return nil
}

// Poll 返回所有已生产、未提交的记录。
// 返回副本，调用方改动不影响 fake 内部状态。
func (f *Fake) Poll(ctx context.Context) ([]kafka.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.pollErr != nil {
		return nil, f.pollErr
	}
	out := make([]kafka.Record, len(f.pending))
	copy(out, f.pending)
	return out, nil
}

// Commit 把传入的记录从待消费队列移除。
// 没提交的记录下次 Poll 还会出现 —— 模拟「处理失败/进程崩溃后重投」。
func (f *Fake) Commit(ctx context.Context, records []kafka.Record) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	done := make(map[string]bool, len(records))
	for _, r := range records {
		done[recordKey(r)] = true
	}

	kept := f.pending[:0]
	for _, r := range f.pending {
		if done[recordKey(r)] {
			f.committed = append(f.committed, r)
			continue
		}
		kept = append(kept, r)
	}
	f.pending = kept
	return nil
}

func (f *Fake) Close() {} // 无资源可释放

// recordKey 用 topic/分区/offset 唯一定位一条记录。
func recordKey(r kafka.Record) string {
	return r.Topic + "/" + strconv.Itoa(int(r.Partition)) + "/" + strconv.FormatInt(r.Offset, 10)
}

// Produced 返回生产过的消息副本。
func (f *Fake) Produced() []kafka.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]kafka.Message, len(f.produced))
	copy(out, f.produced)
	return out
}

// Committed 返回已提交的记录副本。
func (f *Fake) Committed() []kafka.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]kafka.Record, len(f.committed))
	copy(out, f.committed)
	return out
}
