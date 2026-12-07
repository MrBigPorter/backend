package kafkatest

import (
	"context"
	"errors"
	"testing"

	"blog/pkg/kafka"
)

// 证明 Produce 后能 Poll 到，且 offset 从 0 递增、key/value 原样保留。
func TestProduceThenPoll(t *testing.T) {
	f := New()
	ctx := context.Background()

	if err := f.Produce(ctx, kafka.Message{Topic: "jobs", Key: "41", Value: []byte(`{"file_id":41}`)}); err != nil {
		t.Fatal(err)
	}
	if err := f.Produce(ctx, kafka.Message{Topic: "jobs", Key: "42", Value: []byte(`{"file_id":42}`)}); err != nil {
		t.Fatal(err)
	}

	records, err := f.Poll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("poll 到 %d 条，想要 2 条", len(records))
	}
	if records[0].Offset != 0 || records[1].Offset != 1 {
		t.Fatalf("offset 不是 0,1：%d,%d", records[0].Offset, records[1].Offset)
	}
	if string(records[0].Key) != "41" || string(records[0].Value) != `{"file_id":41}` {
		t.Fatalf("key/value 不一致")
	}
}

// 证明 Commit 后不再重复返回，且提交记录被记下来。
func TestCommitRemovesFromPoll(t *testing.T) {
	f := New()
	ctx := context.Background()

	_ = f.Produce(ctx, kafka.Message{Topic: "jobs", Key: "41", Value: []byte("a")})
	records, _ := f.Poll(ctx)

	if err := f.Commit(ctx, records); err != nil {
		t.Fatal(err)
	}
	if got := f.Committed(); len(got) != 1 {
		t.Fatalf("committed %d 条，想要 1 条", len(got))
	}
	records, _ = f.Poll(ctx)
	if len(records) != 0 {
		t.Fatalf("提交后还能 poll 到 %d 条", len(records))
	}
}

// 证明只提交成功的那些：失败的那条会重新出现（至少一次语义）。
func TestUncommittedRedelivered(t *testing.T) {
	f := New()
	ctx := context.Background()

	_ = f.Produce(ctx, kafka.Message{Topic: "jobs", Key: "41", Value: []byte("ok")})
	_ = f.Produce(ctx, kafka.Message{Topic: "jobs", Key: "42", Value: []byte("fail")})

	records, _ := f.Poll(ctx)
	// 只提交第一条，模拟第二条处理失败
	if err := f.Commit(ctx, records[:1]); err != nil {
		t.Fatal(err)
	}

	records, _ = f.Poll(ctx)
	if len(records) != 1 {
		t.Fatalf("重投 %d 条，想要 1 条", len(records))
	}
	if string(records[0].Key) != "42" {
		t.Fatalf("重投的是 key=%s，想要 42", records[0].Key)
	}
}

// 证明错误注入可用，relay 测试会用到。
func TestErrorInjection(t *testing.T) {
	f := New()
	ctx := context.Background()

	f.FailProduce(errors.New("kafka down"))
	if err := f.Produce(ctx, kafka.Message{Topic: "jobs"}); err == nil {
		t.Fatal("期望 produce 失败")
	}
	f.FailProduce(nil)

	f.FailPoll(errors.New("poll down"))
	if _, err := f.Poll(ctx); err == nil {
		t.Fatal("期望 poll 失败")
	}
}
