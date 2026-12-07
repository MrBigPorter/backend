package repository_test

// 本文件是 repository/transcode.go 的验收测试（tasks 9.3）：
// 手工把任务改成 processing + 很老的 locked_at，模拟 worker 崩溃，
// 断言回收后的状态与 outbox 行符合预期。

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

const (
	testJobTopic = "video.transcode.jobs"
	testDLQTopic = "video.transcode.dlq"
)

// jobPayload 与转码消息体约定一致，用来解析 outbox.payload。
type jobPayload struct {
	JobID   uint   `json:"job_id"`
	FileID  uint   `json:"file_id"`
	Attempt int    `json:"attempt"`
	Reason  string `json:"reason"`
}

func newTranscodeRepo(conn *gorm.DB) repository.TranscodeRepository {
	return repository.NewTranscodeRepository(conn, testJobTopic, testDLQTopic)
}

// mustCreateStaleTranscode 造一条「worker 领走后失联」的任务：
// status=processing、locked_at 为很久以前、指定 attempts。
func mustCreateStaleTranscode(t *testing.T, conn *gorm.DB, fileID uint, attempts, maxAttempts int, lockedAt time.Time) *models.VideoTranscode {
	t.Helper()

	job := mustCreateTranscode(t, conn, fileID, models.TranscodeStatusProcessing)
	if err := conn.Model(&models.VideoTranscode{}).Where("id = ?", job.ID).
		Updates(map[string]any{
			"attempts":     attempts,
			"max_attempts": maxAttempts,
			"locked_at":    lockedAt,
			"worker_id":    "worker-dead",
		}).Error; err != nil {
		t.Fatalf("构造超时任务失败: %v", err)
	}
	if err := conn.First(job, job.ID).Error; err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	return job
}

func mustFindTranscode(t *testing.T, conn *gorm.DB, id uint) *models.VideoTranscode {
	t.Helper()

	var job models.VideoTranscode
	if err := conn.First(&job, id).Error; err != nil {
		t.Fatalf("读取转码任务 %d 失败: %v", id, err)
	}
	return &job
}

func findOutbox(t *testing.T, conn *gorm.DB) []models.Outbox {
	t.Helper()

	var rows []models.Outbox
	if err := conn.Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("读取 outbox 失败: %v", err)
	}
	return rows
}

// 正例：还有重试次数 → 改回 queued、清锁，并写一条 job topic 的 outbox。
func TestTranscodeRepositoryRecoverStaleRequeues(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := newTranscodeRepo(conn)
	ctx := context.Background()

	user := createUser(t, conn, "alice")
	file := mustCreateFile(t, conn, user.ID)
	job := mustCreateStaleTranscode(t, conn, file.ID, 1, 3, time.Now().Add(-40*time.Minute))

	result, err := repo.RecoverStale(ctx, 35*time.Minute, 10)
	if err != nil {
		t.Fatalf("RecoverStale 失败: %v", err)
	}
	if result.Requeued != 1 || result.Failed != 0 {
		t.Fatalf("result=%+v，想要 1 个 requeued", result)
	}

	got := mustFindTranscode(t, conn, job.ID)
	if got.Status != models.TranscodeStatusQueued {
		t.Fatalf("status=%q，想要 queued", got.Status)
	}
	if got.LockedAt != nil {
		t.Fatalf("locked_at 应清空，得到 %v", got.LockedAt)
	}
	if got.WorkerID != nil {
		t.Fatalf("worker_id 应清空，得到 %v", *got.WorkerID)
	}
	if got.NextRunAt.IsZero() {
		t.Fatal("next_run_at 应被刷新")
	}

	rows := findOutbox(t, conn)
	if len(rows) != 1 {
		t.Fatalf("outbox 有 %d 行，想要 1 行", len(rows))
	}
	ob := rows[0]
	if ob.Topic != testJobTopic {
		t.Fatalf("topic=%q，想要 %q", ob.Topic, testJobTopic)
	}
	if ob.PartitionKey != strconv.FormatUint(uint64(file.ID), 10) {
		t.Fatalf("partition_key=%q，想要 file_id %d", ob.PartitionKey, file.ID)
	}
	if ob.PublishedAt != nil {
		t.Fatal("新写的 outbox 不应已发布")
	}

	var payload jobPayload
	if err := json.Unmarshal(ob.Payload, &payload); err != nil {
		t.Fatalf("解析 payload 失败: %v（%s）", err, ob.Payload)
	}
	if payload.JobID != job.ID || payload.FileID != file.ID {
		t.Fatalf("payload=%+v，想要 job=%d file=%d", payload, job.ID, file.ID)
	}
	// 回收不加 attempts；下一次 worker 领取时会加到 2，所以消息里 attempt=2。
	if payload.Attempt != 2 {
		t.Fatalf("attempt=%d，想要 2", payload.Attempt)
	}
	if payload.Reason != "" {
		t.Fatalf("重新排队的消息不应带 reason，得到 %q", payload.Reason)
	}

	// 幂等：同一行已经变回 queued，再扫一次不会再处理。
	again, err := repo.RecoverStale(ctx, 35*time.Minute, 10)
	if err != nil {
		t.Fatalf("第二次 RecoverStale 失败: %v", err)
	}
	if again.Requeued != 0 || again.Failed != 0 {
		t.Fatalf("第二次回收 result=%+v，想要全 0", again)
	}
	if got := len(findOutbox(t, conn)); got != 1 {
		t.Fatalf("第二次回收又写了 outbox，共 %d 行", got)
	}
}

// 反例/异常：次数耗尽 → 标 failed、记 error_code，并进 DLQ topic。
func TestTranscodeRepositoryRecoverStaleFailsExhausted(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := newTranscodeRepo(conn)

	user := createUser(t, conn, "alice")
	file := mustCreateFile(t, conn, user.ID)
	job := mustCreateStaleTranscode(t, conn, file.ID, 3, 3, time.Now().Add(-2*time.Hour))

	result, err := repo.RecoverStale(context.Background(), 35*time.Minute, 10)
	if err != nil {
		t.Fatalf("RecoverStale 失败: %v", err)
	}
	if result.Failed != 1 || result.Requeued != 0 {
		t.Fatalf("result=%+v，想要 1 个 failed", result)
	}

	got := mustFindTranscode(t, conn, job.ID)
	if got.Status != models.TranscodeStatusFailed {
		t.Fatalf("status=%q，想要 failed", got.Status)
	}
	if got.LockedAt != nil {
		t.Fatalf("locked_at 应清空，得到 %v", got.LockedAt)
	}
	if got.ErrorCode == nil || *got.ErrorCode != "stale_lock" {
		t.Fatalf("error_code=%v，想要 stale_lock", got.ErrorCode)
	}

	rows := findOutbox(t, conn)
	if len(rows) != 1 {
		t.Fatalf("outbox 有 %d 行，想要 1 行", len(rows))
	}
	if rows[0].Topic != testDLQTopic {
		t.Fatalf("topic=%q，想要 DLQ %q", rows[0].Topic, testDLQTopic)
	}

	var payload jobPayload
	if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
		t.Fatalf("解析 payload 失败: %v", err)
	}
	if payload.Attempt != 3 {
		t.Fatalf("attempt=%d，想要 3", payload.Attempt)
	}
	if payload.Reason != "stale_lock" {
		t.Fatalf("reason=%q，想要 stale_lock", payload.Reason)
	}
}

// 反例：没到阈值的 processing、queued、ready 都不该被动。
func TestTranscodeRepositoryRecoverStaleIgnoresFreshAndOtherStates(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := newTranscodeRepo(conn)

	user := createUser(t, conn, "alice")

	freshFile := mustCreateFile(t, conn, user.ID)
	fresh := mustCreateStaleTranscode(t, conn, freshFile.ID, 1, 3, time.Now().Add(-5*time.Minute))

	queuedFile := mustCreateFile(t, conn, user.ID)
	queued := mustCreateTranscode(t, conn, queuedFile.ID, models.TranscodeStatusQueued)

	readyFile := mustCreateFile(t, conn, user.ID)
	ready := mustCreateTranscode(t, conn, readyFile.ID, models.TranscodeStatusReady)
	// 即使 locked_at 很老，ready 也不该被回收。
	if err := conn.Model(&models.VideoTranscode{}).Where("id = ?", ready.ID).
		Update("locked_at", time.Now().Add(-2*time.Hour)).Error; err != nil {
		t.Fatalf("构造 ready 行失败: %v", err)
	}

	result, err := repo.RecoverStale(context.Background(), 35*time.Minute, 10)
	if err != nil {
		t.Fatalf("RecoverStale 失败: %v", err)
	}
	if result.Requeued != 0 || result.Failed != 0 {
		t.Fatalf("result=%+v，想要全 0", result)
	}
	if got := len(findOutbox(t, conn)); got != 0 {
		t.Fatalf("不应写 outbox，得到 %d 行", got)
	}

	if got := mustFindTranscode(t, conn, fresh.ID); got.Status != models.TranscodeStatusProcessing {
		t.Fatalf("未到阈值的任务被改了：status=%q", got.Status)
	}
	if got := mustFindTranscode(t, conn, queued.ID); got.Status != models.TranscodeStatusQueued {
		t.Fatalf("queued 任务被改了：status=%q", got.Status)
	}
	if got := mustFindTranscode(t, conn, ready.ID); got.Status != models.TranscodeStatusReady {
		t.Fatalf("ready 任务被改了：status=%q", got.Status)
	}
}

// 数据量：每次最多回收 limit 条，剩下的下一轮再处理。
func TestTranscodeRepositoryRecoverStaleRespectsLimit(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := newTranscodeRepo(conn)
	ctx := context.Background()

	user := createUser(t, conn, "alice")
	file1 := mustCreateFile(t, conn, user.ID)
	file2 := mustCreateFile(t, conn, user.ID)
	old := time.Now().Add(-40 * time.Minute)
	job1 := mustCreateStaleTranscode(t, conn, file1.ID, 1, 3, old)
	job2 := mustCreateStaleTranscode(t, conn, file2.ID, 1, 3, old)

	result, err := repo.RecoverStale(ctx, 35*time.Minute, 1)
	if err != nil {
		t.Fatalf("RecoverStale 失败: %v", err)
	}
	if result.Requeued != 1 {
		t.Fatalf("Requeued=%d，想要 1", result.Requeued)
	}
	if got := mustFindTranscode(t, conn, job1.ID); got.Status != models.TranscodeStatusQueued {
		t.Fatalf("按 id 顺序应先回收 job1，status=%q", got.Status)
	}
	if got := mustFindTranscode(t, conn, job2.ID); got.Status != models.TranscodeStatusProcessing {
		t.Fatalf("超出 limit 的 job2 不应被回收，status=%q", got.Status)
	}

	// 下一轮处理剩下的。
	result, err = repo.RecoverStale(ctx, 35*time.Minute, 1)
	if err != nil {
		t.Fatalf("第二次 RecoverStale 失败: %v", err)
	}
	if result.Requeued != 1 {
		t.Fatalf("第二轮 Requeued=%d，想要 1", result.Requeued)
	}
	if got := mustFindTranscode(t, conn, job2.ID); got.Status != models.TranscodeStatusQueued {
		t.Fatalf("第二轮应回收 job2，status=%q", got.Status)
	}
}

// 非法参数：不碰数据库直接报错。
func TestTranscodeRepositoryRecoverStaleRejectsBadArgs(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := newTranscodeRepo(conn)

	if _, err := repo.RecoverStale(context.Background(), 0, 10); err == nil {
		t.Fatal("staleAfter=0 应报错")
	}
	if _, err := repo.RecoverStale(context.Background(), 35*time.Minute, 0); err == nil {
		t.Fatal("limit=0 应报错")
	}
}
