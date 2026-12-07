package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// 编译期检查：*franzProducer 必须实现 Producer。
// 以后接口改了（比如 Produce 多一个参数），这一行会直接编译失败，
// 不用等到测试或运行时才发现。
var _ Producer = (*franzProducer)(nil)

// franzProducer 是 Producer 接口的真实实现，内部只持有 franz-go 的客户端。
// 业务代码（relay、worker）看不到 kgo，只能通过接口用它。
type franzProducer struct {
	client *kgo.Client
}

// NewProducer 创建 producer。
//
// brokers 是种子地址，例如 []string{"localhost:9092"}；
// 客户端连上其中任意一台后会自己发现整个集群，不需要写全所有 broker。
//
// 注意：kgo.NewClient 不会立刻建立连接，第一次 Produce 才真正连接。
// 所以 Kafka 暂时不可用时进程仍能启动，失败会在发送时返回给调用方重试。
func NewProducer(brokers []string) (Producer, error) {
	client, err := kgo.NewClient(
		// 食堂地址：先去这里问路，之后客户端自己找齐所有 broker。
		kgo.SeedBrokers(brokers...),

		// acks=all：所有同步副本都写入后才算成功，生产端「不丢」的关键。
		// 单节点只有 1 个副本，效果和 acks=1 接近，但以后加副本不用改代码。
		kgo.RequiredAcks(kgo.AllISRAcks()),

		// 不攒批：来一条发一条，不额外增加延迟。
		// relay 本来就是同步逐条发送，再 linger 只会让每条都多等一会儿。
		kgo.ProducerLinger(0),
	)
	if err != nil {
		// 这里是配置校验失败（比如 brokers 为空），不是网络失败。
		return nil, fmt.Errorf("创建 kafka producer: %w", err)
	}
	return &franzProducer{client: client}, nil
}

// Produce 把一条消息同步发到 Kafka，等 broker 回执后才返回。
//
// 返回 nil 表示发送成功；返回 error 时调用方（relay）负责记录失败并重试。
func (p *franzProducer) Produce(ctx context.Context, msg Message) error {
	// 把自定义 Message 转成 franz-go 的 Record。
	// Key 本质是字节，这里做一次 string → []byte 转换。
	record := &kgo.Record{
		Topic: msg.Topic, // 发到哪个 topic
		Key:   []byte(msg.Key),
		Value: msg.Value, // 已经是 JSON 字节，不再序列化
	}

	// ProduceSync 会阻塞到 broker 确认；FirstErr 取这一条的结果。
	// 用同步而不是异步，是因为 relay 必须知道成功后才能标记 published_at。
	if err := p.client.ProduceSync(ctx, record).FirstErr(); err != nil {
		// 错误里只带 topic 和 key（file_id），绝不打 Value：
		// Value 以后可能包含业务内容或敏感信息。
		// %w 保留原始错误，调用方仍可用 errors.Is/errors.As 判断。
		return fmt.Errorf("发布 kafka 消息 topic=%s key=%s: %w", msg.Topic, msg.Key, err)
	}
	return nil
}

// Close 关闭客户端：先把缓冲区里尚未发出的消息发完，再断开连接。
// franz-go 的 Close 不返回 error，所以接口也定义成无返回值。
func (p *franzProducer) Close() {
	p.client.Close()
}

// ---------------------------------------------------------------------------
// Consumer
// ---------------------------------------------------------------------------

// franzConsumer 是 Consumer 接口的真实实现。
// 同一 group 的多个 consumer（多个 worker 进程）会自动分摊分区。
type franzConsumer struct {
	client *kgo.Client
}

// 编译期检查：*franzConsumer 必须实现 Consumer。
var _ Consumer = (*franzConsumer)(nil)

// NewConsumer 创建消费者。
//
// group 相同的消费者属于同一个 consumer group；
// topics 是要订阅的 topic 列表；
// maxPollInterval 是「rebalance 开始后，成员完成手上工作并回来的最长时间」，
// 必须大于最长转码时间——worker 跑 ffmpeg 可能几十分钟，
// 这个值太小时成员回不来会被踢出组，分区重分给别人，任务被重复处理。
func NewConsumer(brokers []string, group string, topics []string, maxPollInterval time.Duration) (Consumer, error) {
	client, err := kgo.NewClient(
		// 食堂地址，同 producer。
		kgo.SeedBrokers(brokers...),

		// 同一个组名 = 同一班阿姨，分区在组内分摊。
		kgo.ConsumerGroup(group),

		// 订阅哪些 topic。
		kgo.ConsumeTopics(topics...),

		// 关键：关闭自动提交，改成处理成功后手动 Commit。
		// 自动提交默认每 5 秒一次，任务还没处理完 offset 就前进了，
		// 进程一崩，这条消息永远不会再投递 —— 这就是消费端「丢」。
		kgo.DisableAutoCommit(),

		// 注意：franz-go 没有 max.poll.interval.ms 选项。
		// 它的心跳由后台 goroutine 发送，Poll 阻塞再久也不会被判失联；
		// 这个参数对应 Kafka 协议的 rebalance_timeout（Java 客户端把
		// max.poll.interval.ms 填在这里），控制 rebalance 开始后成员
		// 有多久回来。默认 60s，对 30 分钟转码远远不够。
		kgo.RebalanceTimeout(maxPollInterval),

		// 新组没有已提交 offset 时从最早开始读，避免漏掉已经入队的任务。
		// 不写的话默认也是 AtStart，这里显式写出来表明意图。
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
	)
	if err != nil {
		return nil, fmt.Errorf("创建 kafka consumer: %w", err)
	}
	return &franzConsumer{client: client}, nil
}

// Poll 拉取一批消息；没有消息时会阻塞，直到有数据或 ctx 结束。
func (c *franzConsumer) Poll(ctx context.Context) ([]Record, error) {
	fetches := c.client.PollFetches(ctx)

	// PollFetches 本身不返回 error，错误放在 fetches.Err() 里：
	// context 取消、分区不存在、broker 拉取失败都在这里。
	if err := fetches.Err(); err != nil {
		return nil, fmt.Errorf("拉取 kafka 消息: %w", err)
	}

	records := make([]Record, 0, fetches.NumRecords())
	fetches.EachRecord(func(r *kgo.Record) {
		// 把 kgo.Record 转成接口里的 Record；
		// raw 保存原始句柄，Commit 时 CommitRecords 需要它。
		records = append(records, Record{
			Topic:     r.Topic,
			Partition: r.Partition,
			Offset:    r.Offset,
			Key:       r.Key,
			Value:     r.Value,
			raw:       r,
		})
	})
	return records, nil
}

// Commit 提交这一批已经处理成功的记录。
//
// 提交 offset=N 表示「N 已经处理完」，下次从 N+1 开始读。
// 只提交真正处理完的记录；没处理的不要混进来，否则那条消息就丢了。
func (c *franzConsumer) Commit(ctx context.Context, records []Record) error {
	raw := make([]*kgo.Record, 0, len(records))
	for _, rec := range records {
		// fake 构造的 Record 没有 raw；真实实现不可能为 nil。
		if rec.raw == nil {
			return fmt.Errorf("提交 kafka offset: record 缺少原始句柄")
		}
		raw = append(raw, rec.raw)
	}
	if err := c.client.CommitRecords(ctx, raw...); err != nil {
		return fmt.Errorf("提交 kafka offset: %w", err)
	}
	return nil
}

// Close 关闭消费者，停止拉取并退组。
func (c *franzConsumer) Close() {
	c.client.Close()
}
