package main

// 本文件是 cmd/outbox-relay 的验收测试（tasks 9.2）：
// relay 从真实数据库领 outbox 行，用 kafkatest.Fake 代替 Kafka，
// 断言「发出去的 key 正确」和「成功后标记 published_at」。
//
// 需要 TEST_DATABASE_URL 指向独立测试库，未设置时整组跳过。
// repository/outbox_test.go 已经单独验证了 SQL 细节；这里验证的是接线：
// tick → ProcessPending → publish → 标记。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"blog/db"
	"blog/migrations"
	"blog/models"
	"blog/pkg/kafka"
	"blog/pkg/kafka/kafkatest"
	"blog/repository"

	"gorm.io/gorm"
)

// relay 测试用独立 schema，和 repository 测试的 schema 分开，避免并行时互相清表。
const relayTestSchema = "outbox_relay_test"

// newRelayEnv 建独立 schema、跑正式迁移，返回底层连接。
func newRelayEnv(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过 relay 集成测试")
	}

	// 1. 先用默认 schema 建出独立 schema。
	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if err := admin.Exec("DROP SCHEMA IF EXISTS " + relayTestSchema + " CASCADE").Error; err != nil {
		t.Fatalf("清理测试 schema 失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + relayTestSchema).Error; err != nil {
		t.Fatalf("创建测试 schema 失败: %v", err)
	}
	if sqlDB, err := admin.DB(); err == nil {
		sqlDB.Close()
	}

	// 2. search_path 指到独立 schema，迁移和查询都只影响这里。
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", relayTestSchema)
	u.RawQuery = q.Encode()

	if err := migrations.Up(u.String()); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}

	conn, err := db.New(u.String())
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	if err := conn.Exec("TRUNCATE TABLE outbox RESTART IDENTITY").Error; err != nil {
		t.Fatalf("清空 outbox 失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("TRUNCATE TABLE outbox RESTART IDENTITY")
		// 每个用例都会新建连接池，用完关掉，避免耗尽 Postgres max_connections。
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	})
	return conn
}

// newTestRelay 组装被测 relay：真实仓库 + 假 producer + 静默日志。
func newTestRelay(conn *gorm.DB, fake *kafkatest.Fake, batch int) *relay {
	return &relay{
		repo:     repository.NewOutboxRepository(conn),
		producer: fake,
		log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		batch:    batch,
		interval: time.Second, // tick 的直接测试用不到，填个合法值
	}
}

// createOutboxRow 造一条已到点的待发布行。
func createOutboxRow(t *testing.T, conn *gorm.DB, topic, key string) *models.Outbox {
	t.Helper()

	row := &models.Outbox{
		Topic:        topic,
		PartitionKey: key,
		Payload:      []byte(`{"file_id":42}`),
		AvailableAt:  time.Now().Add(-time.Minute),
	}
	if err := conn.Create(row).Error; err != nil {
		t.Fatalf("创建 outbox 行失败: %v", err)
	}
	return row
}

// 正例：tick 把行发出去，topic/key/value 原样映射，成功后写 published_at。
func TestRelayTickPublishesWithPartitionKey(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	r := newTestRelay(conn, fake, 10)

	row := createOutboxRow(t, conn, "video.transcode.jobs", "42")

	r.tick(context.Background())

	msgs := fake.Produced()
	if len(msgs) != 1 {
		t.Fatalf("produce 了 %d 条，想要 1 条", len(msgs))
	}
	if msgs[0].Topic != row.Topic {
		t.Fatalf("topic=%q，想要 %q", msgs[0].Topic, row.Topic)
	}
	// key 决定分区：同一文件必须进同一分区，所以 relay 必须原样传 PartitionKey。
	if msgs[0].Key != row.PartitionKey {
		t.Fatalf("key=%q，想要 %q", msgs[0].Key, row.PartitionKey)
	}
	if string(msgs[0].Value) != string(row.Payload) {
		// jsonb 存进去会被 Postgres 规范化（空格等），按 JSON 语义比较而不是字节。
		assertSameJSON(t, msgs[0].Value, row.Payload)
	}

	var after models.Outbox
	if err := conn.First(&after, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.PublishedAt == nil {
		t.Fatal("发布成功后应标记 published_at")
	}
	if after.Attempts != 0 {
		t.Fatalf("成功发布不应累加 attempts，得到 %d", after.Attempts)
	}
}

// 异常故障：Kafka 不可用 → 不标已发布、attempts+1、记 last_error；
// 恢复后下一轮成功发布，attempts 不再增长。
func TestRelayTickRecordsFailureThenRetries(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	r := newTestRelay(conn, fake, 10)

	row := createOutboxRow(t, conn, "video.transcode.jobs", "42")

	fake.FailProduce(errors.New("kafka down"))
	r.tick(context.Background())

	if got := len(fake.Produced()); got != 0 {
		t.Fatalf("失败时不应记录成功消息，得到 %d 条", got)
	}

	var after models.Outbox
	if err := conn.First(&after, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.PublishedAt != nil {
		t.Fatal("发布失败的行不应标记 published_at")
	}
	if after.Attempts != 1 {
		t.Fatalf("attempts=%d，想要 1", after.Attempts)
	}
	if after.LastError == nil || !strings.Contains(*after.LastError, "kafka down") {
		t.Fatalf("last_error=%v，想要包含 kafka down", after.LastError)
	}

	// Kafka 恢复：下一轮发布成功。
	fake.FailProduce(nil)
	r.tick(context.Background())

	if got := len(fake.Produced()); got != 1 {
		t.Fatalf("恢复后应发布 1 条，得到 %d 条", got)
	}
	if err := conn.First(&after, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.PublishedAt == nil {
		t.Fatal("重试成功后应标记 published_at")
	}
	if after.Attempts != 1 {
		t.Fatalf("成功后 attempts 不应变化，得到 %d", after.Attempts)
	}
}

// 数据量：每次 tick 最多处理 batch 条，剩下的下一轮再领。
func TestRelayTickProcessesAtMostBatch(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	r := newTestRelay(conn, fake, 1)

	first := createOutboxRow(t, conn, "video.transcode.jobs", "41")
	second := createOutboxRow(t, conn, "video.transcode.jobs", "42")

	r.tick(context.Background())
	if got := len(fake.Produced()); got != 1 {
		t.Fatalf("batch=1 第一轮应发布 1 条，得到 %d 条", got)
	}

	var a, b models.Outbox
	if err := conn.First(&a, first.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := conn.First(&b, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	// 按 id 顺序领取：先发的必须是第一条。
	if a.PublishedAt == nil {
		t.Fatal("id 较小的行应先被发布")
	}
	if b.PublishedAt != nil {
		t.Fatal("超出 batch 的行应留到下一轮")
	}

	r.tick(context.Background())
	if got := len(fake.Produced()); got != 2 {
		t.Fatalf("第二轮后共应发布 2 条，得到 %d 条", got)
	}
	if err := conn.First(&b, second.ID).Error; err != nil {
		t.Fatal(err)
	}
	if b.PublishedAt == nil {
		t.Fatal("第二轮应发布剩余的行")
	}
}

// assertSameJSON 按 JSON 语义比较两段字节：jsonb 会被 Postgres 重新排版，
// 直接比字节会因为多一个空格而误报。
func assertSameJSON(t *testing.T, got, want []byte) {
	t.Helper()

	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("解析发布 value 失败: %v（%s）", err, got)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("解析期望 value 失败: %v（%s）", err, want)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("value=%s，想要 %s", got, want)
	}
}

// 生命周期：cleanup 只删保留期外的已发布行，未发布和最近发布的不动。
func TestRelayCleanupDeletesOldPublishedRows(t *testing.T) {
	conn := newRelayEnv(t)
	r := newTestRelay(conn, kafkatest.New(), 10)

	oldPublished := createOutboxRow(t, conn, "video.transcode.jobs", "41")
	freshPublished := createOutboxRow(t, conn, "video.transcode.jobs", "42")
	oldUnpublished := createOutboxRow(t, conn, "video.transcode.jobs", "43")

	markPublished := func(id uint, at time.Time) {
		t.Helper()
		if err := conn.Model(&models.Outbox{}).Where("id = ?", id).
			Update("published_at", at).Error; err != nil {
			t.Fatalf("标记 outbox %d 发布时间失败: %v", id, err)
		}
	}
	markPublished(oldPublished.ID, time.Now().Add(-8*24*time.Hour))
	markPublished(freshPublished.ID, time.Now().Add(-24*time.Hour))

	r.cleanup(context.Background())

	// 注意：每次查询都用新的结构体。复用同一个结构体时，
	// GORM 会把结构体里已有的主键也拼进 WHERE（id=3 AND id=2），查不到。
	var gone models.Outbox
	if err := conn.Unscoped().First(&gone, oldPublished.ID).Error; err == nil {
		t.Fatal("保留期外的已发布行应被删除")
	}
	var keptFresh models.Outbox
	if err := conn.First(&keptFresh, freshPublished.ID).Error; err != nil {
		t.Fatalf("最近发布的行应保留: %v", err)
	}
	if keptFresh.PublishedAt == nil {
		t.Fatal("最近发布的行 published_at 不应被清空")
	}
	var keptUnpublished models.Outbox
	if err := conn.First(&keptUnpublished, oldUnpublished.ID).Error; err != nil {
		t.Fatalf("未发布的行应保留: %v", err)
	}
	if keptUnpublished.PublishedAt != nil {
		t.Fatal("未发布的行不应被标记 published_at")
	}
}

// 生命周期：收到退出信号（ctx 取消）时不把取消当成发布失败，
// attempts 不增长，行保持未发布，下次启动重发。
func TestRelayTickCanceledContextDoesNotCountFailure(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	r := newTestRelay(conn, fake, 10)

	row := createOutboxRow(t, conn, "video.transcode.jobs", "42")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 模拟 SIGTERM：在 tick 开始前就已取消

	r.tick(ctx)

	if got := len(fake.Produced()); got != 0 {
		t.Fatalf("取消后不应发布，得到 %d 条", got)
	}

	var after models.Outbox
	if err := conn.First(&after, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.PublishedAt != nil {
		t.Fatal("取消后不应标记 published_at")
	}
	if after.Attempts != 0 {
		t.Fatalf("取消不算发布失败，attempts 应为 0，得到 %d", after.Attempts)
	}
}

// timeoutProducer 让指定 key 的消息一直不 ack，直到 publish 的 ctx 到期；
// 其余消息照常交给 kafkatest.Fake。
type timeoutProducer struct {
	fake     *kafkatest.Fake
	blockKey string
}

func (p timeoutProducer) Produce(ctx context.Context, msg kafka.Message) error {
	if msg.Key == p.blockKey {
		<-ctx.Done()
		return ctx.Err()
	}
	return p.fake.Produce(ctx, msg)
}

func (timeoutProducer) Close() {}

// 异常故障：单条 Produce 卡到 ack 超时时，记为失败（attempts+1、last_error），
// 事务不跟着卡死，同批后面的消息仍能发布。
func TestRelayTickProduceTimeout(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	slowRow := createOutboxRow(t, conn, "video.transcode.jobs", "42")
	fastRow := createOutboxRow(t, conn, "video.transcode.jobs", "43")

	r := newTestRelay(conn, fake, 10)
	r.producer = timeoutProducer{fake: fake, blockKey: "42"}

	start := time.Now()
	r.tick(context.Background())
	elapsed := time.Since(start)

	// 超时应该是单条的 publishTimeout，而不是整批卡住。
	if elapsed < 4*time.Second || elapsed > 10*time.Second {
		t.Fatalf("耗时 %v，期望约一个 publishTimeout（%v）", elapsed, publishTimeout)
	}

	// 卡住的那条：attempts+1、last_error 记录超时、仍未发布。
	var slow models.Outbox
	if err := conn.First(&slow, slowRow.ID).Error; err != nil {
		t.Fatal(err)
	}
	if slow.Attempts != 1 {
		t.Fatalf("attempts = %d，期望 1", slow.Attempts)
	}
	if slow.LastError == nil || !strings.Contains(*slow.LastError, "deadline exceeded") {
		t.Fatalf("last_error = %v，期望包含 deadline exceeded", slow.LastError)
	}
	if slow.PublishedAt != nil {
		t.Fatal("超时的行不应标记 published_at")
	}

	// 同批后面的消息不受影响。
	var fast models.Outbox
	if err := conn.First(&fast, fastRow.ID).Error; err != nil {
		t.Fatal(err)
	}
	if fast.PublishedAt == nil {
		t.Fatal("同批后面的行应正常标记 published_at")
	}
	if fast.Attempts != 0 {
		t.Fatalf("成功发布的行 attempts 应为 0，得到 %d", fast.Attempts)
	}
	msgs := fake.Produced()
	if len(msgs) != 1 || msgs[0].Key != "43" {
		t.Fatalf("produced = %+v，期望只有 key=43 一条", msgs)
	}
}

// 正例（任务 4.1、4.4）：通知邮件的 outbox 行原样进入 notification.email。
// key 必须是 user_id；value 只有 delivery_id，不含邮箱、昵称或正文。
func TestRelayTickPublishesNotificationMail(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	r := newTestRelay(conn, fake, 10)

	payload := []byte(`{"delivery_id":9}`)
	row := &models.Outbox{
		Topic:        "notification.email",
		PartitionKey: "7", // user_id
		Payload:      payload,
		AvailableAt:  time.Now().Add(-time.Minute),
	}
	if err := conn.Create(row).Error; err != nil {
		t.Fatalf("创建 outbox 行失败: %v", err)
	}

	r.tick(context.Background())

	msgs := fake.Produced()
	if len(msgs) != 1 {
		t.Fatalf("produce 了 %d 条，想要 1 条", len(msgs))
	}
	if msgs[0].Topic != "notification.email" {
		t.Fatalf("topic=%q，想要 notification.email", msgs[0].Topic)
	}
	if msgs[0].Key != "7" {
		t.Fatalf("key=%q，想要 user_id=7", msgs[0].Key)
	}
	assertSameJSON(t, msgs[0].Value, payload)

	var val map[string]any
	if err := json.Unmarshal(msgs[0].Value, &val); err != nil {
		t.Fatalf("解析 value 失败: %v", err)
	}
	if len(val) != 1 {
		t.Fatalf("value 字段 = %v，期望只有 delivery_id", val)
	}
	if _, ok := val["delivery_id"]; !ok {
		t.Fatalf("value 缺少 delivery_id: %s", msgs[0].Value)
	}
	if strings.Contains(string(msgs[0].Value), "@") {
		t.Fatalf("value 不应包含邮箱: %s", msgs[0].Value)
	}

	var after models.Outbox
	if err := conn.First(&after, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.PublishedAt == nil {
		t.Fatal("发布成功后应标记 published_at")
	}
}

// 异常故障（任务 4.3）：available_at 还没到（重试退避）的通知行本轮不发，
// 保持未发布，下一轮到点再发。
func TestRelayTickSkipsFutureNotificationRow(t *testing.T) {
	conn := newRelayEnv(t)
	fake := kafkatest.New()
	r := newTestRelay(conn, fake, 10)

	row := &models.Outbox{
		Topic:        "notification.email",
		PartitionKey: "7",
		Payload:      []byte(`{"delivery_id":9}`),
		AvailableAt:  time.Now().Add(10 * time.Minute),
	}
	if err := conn.Create(row).Error; err != nil {
		t.Fatalf("创建 outbox 行失败: %v", err)
	}

	r.tick(context.Background())

	if got := len(fake.Produced()); got != 0 {
		t.Fatalf("退避未到的行不应发布，得到 %d 条", got)
	}
	var after models.Outbox
	if err := conn.First(&after, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.PublishedAt != nil {
		t.Fatal("未到点的行不应标记 published_at")
	}
	if after.Attempts != 0 {
		t.Fatalf("未到点不算失败，attempts=%d", after.Attempts)
	}
}
