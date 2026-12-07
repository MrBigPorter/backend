package repository_test

// 本文件是 repository/transcode.go 中 worker 侧方法的验收测试（tasks 10.1–10.3）：
// ClaimJob 的条件领取、MarkReady 的持有校验、FailJob 的重试/终态分流。

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"blog/models"
	"blog/repository"
)

const testWorkerID = "worker-test-1"

func TestTranscodeRepositoryClaimJob(t *testing.T) {
	ctx := context.Background()

	t.Run("成功领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "alice")
		file := mustCreateFile(t, conn, user.ID)
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil {
			t.Fatalf("ClaimJob 失败: %v", err)
		}
		if claimed == nil {
			t.Fatal("应领取到任务")
		}
		if claimed.Job.Status != models.TranscodeStatusProcessing {
			t.Fatalf("status = %q，期望 processing", claimed.Job.Status)
		}
		if claimed.Job.Attempts != 1 {
			t.Fatalf("attempts = %d，期望 1（领取即 +1）", claimed.Job.Attempts)
		}
		if claimed.File.ID != file.ID {
			t.Fatalf("file.ID = %d，期望 %d", claimed.File.ID, file.ID)
		}

		job := mustFindTranscode(t, conn, claimed.Job.ID)
		if job.WorkerID == nil || *job.WorkerID != testWorkerID {
			t.Fatalf("worker_id = %v，期望 %q", job.WorkerID, testWorkerID)
		}
		if job.LockedAt == nil {
			t.Fatal("locked_at 应被写入")
		}
	})

	t.Run("重复消息不重复领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "bob")
		file := mustCreateFile(t, conn, user.ID)
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		if _, err := repo.ClaimJob(ctx, file.ID, testWorkerID); err != nil {
			t.Fatalf("首次领取失败: %v", err)
		}
		claimed, err := repo.ClaimJob(ctx, file.ID, "worker-test-2")
		if err != nil {
			t.Fatalf("重复领取返回错误: %v", err)
		}
		if claimed != nil {
			t.Fatal("已 processing 的任务不应被再次领取")
		}
	})

	t.Run("退避时间未到不领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "carol")
		file := mustCreateFile(t, conn, user.ID)
		job := mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		// next_run_at 推到 10 分钟后：重试消息提前到了也不能做。
		if err := conn.Model(&models.VideoTranscode{}).Where("id = ?", job.ID).
			Update("next_run_at", time.Now().Add(10*time.Minute)).Error; err != nil {
			t.Fatalf("更新 next_run_at 失败: %v", err)
		}

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil {
			t.Fatalf("ClaimJob 失败: %v", err)
		}
		if claimed != nil {
			t.Fatal("退避未到的任务不应被领取")
		}
	})

	t.Run("次数耗尽不领取", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "dave")
		file := mustCreateFile(t, conn, user.ID)
		job := mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		if err := conn.Model(&models.VideoTranscode{}).Where("id = ?", job.ID).
			Updates(map[string]any{"attempts": 3, "max_attempts": 3}).Error; err != nil {
			t.Fatalf("构造次数耗尽任务失败: %v", err)
		}

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil {
			t.Fatalf("ClaimJob 失败: %v", err)
		}
		if claimed != nil {
			t.Fatal("attempts 已达 max_attempts 的任务不应被领取")
		}
	})

	t.Run("参数非法报错", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		if _, err := repo.ClaimJob(ctx, 0, testWorkerID); err == nil {
			t.Fatal("fileID=0 应报错")
		}
		if _, err := repo.ClaimJob(ctx, 1, "  "); err == nil {
			t.Fatal("空 workerID 应报错")
		}
	})
}

func TestTranscodeRepositoryMarkReady(t *testing.T) {
	ctx := context.Background()

	t.Run("成功写回结果", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "alice")
		file := mustCreateFile(t, conn, user.ID)
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil || claimed == nil {
			t.Fatalf("ClaimJob: %v / %v", claimed, err)
		}

		result := repository.TranscodeResult{
			HLSPrefix:   "hls/1/1",
			PlaylistKey: "hls/1/1/index.m3u8",
			DurationMS:  12_000,
			Width:       1280,
			Height:      720,
			OutputBytes: 3_456_789,
		}
		if err := repo.MarkReady(ctx, claimed.Job.ID, testWorkerID, result); err != nil {
			t.Fatalf("MarkReady 失败: %v", err)
		}

		job := mustFindTranscode(t, conn, claimed.Job.ID)
		if job.Status != models.TranscodeStatusReady {
			t.Fatalf("status = %q，期望 ready", job.Status)
		}
		if job.LockedAt != nil || job.WorkerID != nil {
			t.Fatal("ready 后应清空 locked_at/worker_id")
		}
		if job.PlaylistKey == nil || *job.PlaylistKey != result.PlaylistKey {
			t.Fatalf("playlist_key = %v", job.PlaylistKey)
		}
		if job.OutputBytes == nil || *job.OutputBytes != result.OutputBytes {
			t.Fatalf("output_bytes = %v", job.OutputBytes)
		}
		if job.ErrorCode != nil {
			t.Fatalf("error_code 应为空，实际 %v", *job.ErrorCode)
		}
	})

	t.Run("非持有者不能写回", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "bob")
		file := mustCreateFile(t, conn, user.ID)
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil || claimed == nil {
			t.Fatalf("ClaimJob: %v / %v", claimed, err)
		}

		err = repo.MarkReady(ctx, claimed.Job.ID, "worker-other", repository.TranscodeResult{})
		if err == nil {
			t.Fatal("别的 worker 不应能标 ready")
		}

		job := mustFindTranscode(t, conn, claimed.Job.ID)
		if job.Status != models.TranscodeStatusProcessing {
			t.Fatalf("status = %q，期望仍是 processing", job.Status)
		}
	})
}

func TestTranscodeRepositoryFailJob(t *testing.T) {
	ctx := context.Background()

	t.Run("可重试：回到 queued 并写退避 outbox", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "alice")
		file := mustCreateFile(t, conn, user.ID)
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil || claimed == nil {
			t.Fatalf("ClaimJob: %v / %v", claimed, err)
		}

		backoff := 5 * time.Minute
		retried, err := repo.FailJob(ctx, claimed.Job.ID, testWorkerID, "ffmpeg_failed", true, backoff)
		if err != nil {
			t.Fatalf("FailJob 失败: %v", err)
		}
		if !retried {
			t.Fatal("应安排重试")
		}

		job := mustFindTranscode(t, conn, claimed.Job.ID)
		if job.Status != models.TranscodeStatusQueued {
			t.Fatalf("status = %q，期望 queued", job.Status)
		}
		if job.LockedAt != nil || job.WorkerID != nil {
			t.Fatal("放回队列时应清锁")
		}
		if job.ErrorCode == nil || *job.ErrorCode != "ffmpeg_failed" {
			t.Fatalf("error_code = %v", job.ErrorCode)
		}
		if job.NextRunAt.Before(time.Now().Add(4 * time.Minute)) {
			t.Fatalf("next_run_at = %v，应在退避之后", job.NextRunAt)
		}

		rows := findOutbox(t, conn)
		if len(rows) != 1 {
			t.Fatalf("outbox 行数 = %d，期望 1", len(rows))
		}
		if rows[0].Topic != testJobTopic {
			t.Fatalf("topic = %q，期望 %q", rows[0].Topic, testJobTopic)
		}
		if rows[0].AvailableAt.Before(time.Now().Add(4 * time.Minute)) {
			t.Fatalf("available_at = %v，应在退避之后", rows[0].AvailableAt)
		}
		payload := decodeJobPayload(t, rows[0].Payload)
		if payload.Attempt != 2 {
			t.Fatalf("payload.attempt = %d，期望 2（下一次领取后的值）", payload.Attempt)
		}
		if payload.Reason != "ffmpeg_failed" {
			t.Fatalf("payload.reason = %q", payload.Reason)
		}
	})

	t.Run("次数耗尽：failed + DLQ", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "bob")
		file := mustCreateFile(t, conn, user.ID)
		job := mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		// attempts=max：领取后 3/3，重试已没有名额。
		if err := conn.Model(&models.VideoTranscode{}).Where("id = ?", job.ID).
			Updates(map[string]any{"attempts": 2, "max_attempts": 3}).Error; err != nil {
			t.Fatalf("构造任务失败: %v", err)
		}

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil || claimed == nil {
			t.Fatalf("ClaimJob: %v / %v", claimed, err)
		}

		retried, err := repo.FailJob(ctx, claimed.Job.ID, testWorkerID, "ffmpeg_failed", true, time.Minute)
		if err != nil {
			t.Fatalf("FailJob 失败: %v", err)
		}
		if retried {
			t.Fatal("次数耗尽不应再安排重试")
		}

		got := mustFindTranscode(t, conn, claimed.Job.ID)
		if got.Status != models.TranscodeStatusFailed {
			t.Fatalf("status = %q，期望 failed", got.Status)
		}

		rows := findOutbox(t, conn)
		if len(rows) != 1 {
			t.Fatalf("outbox 行数 = %d，期望 1", len(rows))
		}
		if rows[0].Topic != testDLQTopic {
			t.Fatalf("topic = %q，期望 %q", rows[0].Topic, testDLQTopic)
		}
	})

	t.Run("不可重试：直接 failed + DLQ", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "carol")
		file := mustCreateFile(t, conn, user.ID)
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil || claimed == nil {
			t.Fatalf("ClaimJob: %v / %v", claimed, err)
		}

		retried, err := repo.FailJob(ctx, claimed.Job.ID, testWorkerID, "invalid_file", false, time.Minute)
		if err != nil {
			t.Fatalf("FailJob 失败: %v", err)
		}
		if retried {
			t.Fatal("不可重试的失败不应安排重试")
		}

		got := mustFindTranscode(t, conn, claimed.Job.ID)
		if got.Status != models.TranscodeStatusFailed {
			t.Fatalf("status = %q，期望 failed", got.Status)
		}
		if got.ErrorCode == nil || *got.ErrorCode != "invalid_file" {
			t.Fatalf("error_code = %v", got.ErrorCode)
		}

		rows := findOutbox(t, conn)
		if len(rows) != 1 || rows[0].Topic != testDLQTopic {
			t.Fatalf("应写一条 DLQ outbox，实际 %+v", rows)
		}
	})

	t.Run("行已被接管则静默跳过", func(t *testing.T) {
		_, conn := newTestEnv(t)
		repo := newTranscodeRepo(conn)

		user := createUser(t, conn, "dave")
		file := mustCreateFile(t, conn, user.ID)
		mustCreateTranscode(t, conn, file.ID, models.TranscodeStatusQueued)

		claimed, err := repo.ClaimJob(ctx, file.ID, testWorkerID)
		if err != nil || claimed == nil {
			t.Fatalf("ClaimJob: %v / %v", claimed, err)
		}

		retried, err := repo.FailJob(ctx, claimed.Job.ID, "worker-other", "ffmpeg_failed", true, time.Minute)
		if err != nil {
			t.Fatalf("FailJob 应静默跳过，实际报错: %v", err)
		}
		if retried {
			t.Fatal("非持有者不应安排重试")
		}
		if rows := findOutbox(t, conn); len(rows) != 0 {
			t.Fatalf("不应写 outbox，实际 %d 行", len(rows))
		}
	})
}

func decodeJobPayload(t *testing.T, data []byte) jobPayload {
	t.Helper()

	var p jobPayload
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatalf("解析任务消息失败: %v", err)
	}
	return p
}
