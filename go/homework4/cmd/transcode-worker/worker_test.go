package main

// 本文件是 cmd/transcode-worker 的验收测试（tasks 10.4–10.6）：
// 用 fake 的仓库/存储/媒体替代真实依赖，验证「领取 → 处理 → 写回/失败分流」
// 以及消费循环逐个提交 offset 的行为。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/kafka"
	"blog/pkg/kafka/kafkatest"
	"blog/repository"
)

// ---------------------------------------------------------------------------
// fakes
// ---------------------------------------------------------------------------

// fakeRepo 记录所有状态写回，并按配置返回 ClaimJob 结果。
type fakeRepo struct {
	mu sync.Mutex

	claim       *repository.ClaimedJob
	claimErr    error
	claimCalls  []uint
	markErr     error
	markReady   []repository.TranscodeResult
	markJobID   uint
	failErr     error
	failCode    string
	failRetry   bool
	failBackoff time.Duration
	failCalls   int
	failRetried *bool // 非空时覆盖 FailJob 的返回值（测试次数耗尽/DLQ）
}

func (r *fakeRepo) ClaimJob(_ context.Context, fileID uint, _ string) (*repository.ClaimedJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimCalls = append(r.claimCalls, fileID)
	return r.claim, r.claimErr
}

func (r *fakeRepo) MarkReady(ctx context.Context, jobID uint, _ string, result repository.TranscodeResult) error {
	// 模拟真实仓储：ctx 已过期时写库直接失败。
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.markErr != nil {
		return r.markErr
	}
	r.markJobID = jobID
	r.markReady = append(r.markReady, result)
	return nil
}

func (r *fakeRepo) FailJob(ctx context.Context, _ uint, _, code string, retryable bool, backoff time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failErr != nil {
		return false, r.failErr
	}
	r.failCalls++
	r.failCode = code
	r.failRetry = retryable
	r.failBackoff = backoff
	if r.failRetried != nil {
		return *r.failRetried, nil
	}
	return retryable, nil
}

func (r *fakeRepo) snapshot() (marks []repository.TranscodeResult, failCode string, failRetry bool, failCalls int, failBackoff time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]repository.TranscodeResult(nil), r.markReady...), r.failCode, r.failRetry, r.failCalls, r.failBackoff
}

// fakeStore 用内存 map 模拟 R2。
type fakeStore struct {
	mu sync.Mutex

	objects  map[string][]byte
	putOrder []string
	deleted  []string
	getErr   error
	putErr   error
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: map[string][]byte{"files/7/42": []byte("fake video bytes")}}
}

func (s *fakeStore) GetObject(_ context.Context, _, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return nil, s.getErr
	}
	if _, ok := s.objects[key]; !ok {
		return nil, errors.New("对象不存在")
	}
	return io.NopCloser(bytes.NewReader(s.objects[key])), nil
}

func (s *fakeStore) PutObject(_ context.Context, _, key string, body io.Reader, size int64, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil {
		return s.putErr
	}
	data, err := io.ReadAll(io.LimitReader(body, size))
	if err != nil {
		return err
	}
	s.objects[key] = data
	s.putOrder = append(s.putOrder, key)
	return nil
}

func (s *fakeStore) DeletePrefix(_ context.Context, _, prefix string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, prefix)
	return nil
}

func (s *fakeStore) order() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.putOrder...)
}

// fakeMedia 不跑 ffmpeg：直接声明视频信息和错误，转码时写两个切片 + manifest。
type fakeMedia struct {
	mu sync.Mutex

	info           videoInfo
	probeErr       error
	transcodeErr   error
	transcodeN     int
	transcodeDelay time.Duration
}

const fakeManifest = "#EXTM3U\n#EXT-X-VERSION:3\nseg_00000.ts\nseg_00001.ts\n"

func (m *fakeMedia) probe(context.Context, string) (videoInfo, error) {
	if m.probeErr != nil {
		return videoInfo{}, m.probeErr
	}
	return m.info, nil
}

func (m *fakeMedia) transcode(ctx context.Context, _, outDir string, _ videoInfo, _ bool) error {
	m.mu.Lock()
	m.transcodeN++
	m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if m.transcodeErr != nil {
		return m.transcodeErr
	}
	if m.transcodeDelay > 0 {
		select {
		case <-time.After(m.transcodeDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	files := map[string]string{
		"index.m3u8":   fakeManifest,
		"seg_00000.ts": "segment-zero",
		"seg_00001.ts": "seg-1",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(outDir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (m *fakeMedia) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.transcodeN
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func newTestWorker(t *testing.T, repo jobRepository, store objectStore, media mediaProcessor, consumer kafka.Consumer) *worker {
	t.Helper()

	shutdownCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	return &worker{
		repo:         repo,
		store:        store,
		media:        media,
		consumer:     consumer,
		log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		workerID:     "worker-test",
		jobTimeout:   time.Minute,
		maxDuration:  2 * time.Hour,
		maxHeight:    720,
		retryBackoff: []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute},
		shutdownCtx:  shutdownCtx,
	}
}

func testClaimed(fileOption func(*models.File)) *repository.ClaimedJob {
	file := models.File{
		ID:          42,
		UserID:      7,
		Purpose:     models.FilePurposeAttachment,
		Status:      models.FileStatusReady,
		ContentType: "video/mp4",
		SizeBytes:   1024,
		FinalBucket: "private",
		FinalKey:    "files/7/42",
	}
	if fileOption != nil {
		fileOption(&file)
	}
	return &repository.ClaimedJob{
		Job:  models.VideoTranscode{ID: 9, FileID: file.ID, Attempts: 1, MaxAttempts: 3},
		File: file,
	}
}

func jobMessageBytes(t *testing.T, fileID uint) []byte {
	t.Helper()

	data, err := json.Marshal(jobMessage{JobID: 9, FileID: fileID, Attempt: 1})
	if err != nil {
		t.Fatalf("序列化任务消息失败: %v", err)
	}
	return data
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待超时：%s", what)
}

// runOnce 把一条消息喂给 worker.run，处理并提交后取消循环。
func runOnce(t *testing.T, w *worker, fake *kafkatest.Fake, value []byte) {
	t.Helper()

	if err := fake.Produce(context.Background(), kafka.Message{
		Topic: "video.transcode.jobs",
		Key:   "42",
		Value: value,
	}); err != nil {
		t.Fatalf("写入 fake kafka 失败: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx)
	}()

	waitFor(t, "offset 被提交", func() bool { return len(fake.Committed()) == 1 })
	cancel()
	<-done
}

// ---------------------------------------------------------------------------
// 正例
// ---------------------------------------------------------------------------

func TestWorkerTranscodesAndMarksReady(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	media := &fakeMedia{info: videoInfo{
		Duration:   90 * time.Second,
		Width:      1920,
		Height:     1080,
		VideoCodec: "vp9",
		AudioCodec: "opus",
	}}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	marks, failCode, _, failCalls, _ := repo.snapshot()
	if failCalls != 0 {
		t.Fatalf("成功任务不应调用 FailJob，实际 %d 次（code=%s）", failCalls, failCode)
	}
	if len(marks) != 1 {
		t.Fatalf("MarkReady 调用 %d 次，期望 1", len(marks))
	}
	got := marks[0]
	if got.PlaylistKey != "hls/7/42/index.m3u8" {
		t.Fatalf("playlist_key = %q", got.PlaylistKey)
	}
	if got.HLSPrefix != "hls/7/42" {
		t.Fatalf("hls_prefix = %q", got.HLSPrefix)
	}
	if got.DurationMS != 90_000 {
		t.Fatalf("duration_ms = %d", got.DurationMS)
	}
	// 1080p 源、上限 720：输出 1280x720。
	if got.Width != 1280 || got.Height != 720 {
		t.Fatalf("尺寸 = %dx%d，期望 1280x720", got.Width, got.Height)
	}
	if got.OutputBytes != int64(len(fakeManifest)+len("segment-zero")+len("seg-1")) {
		t.Fatalf("output_bytes = %d", got.OutputBytes)
	}

	order := store.order()
	if len(order) != 3 {
		t.Fatalf("上传对象数 = %d，期望 3", len(order))
	}
	// 切片先传，manifest 最后。
	if order[len(order)-1] != "hls/7/42/index.m3u8" {
		t.Fatalf("最后一个上传的应是 manifest，实际 %q", order[len(order)-1])
	}
}

// TestProcessPersistOutlivesTranscode 回归 10.12：
// 转码耗时超过 persistTimeout 时，MarkReady 仍必须成功。
func TestProcessPersistOutlivesTranscode(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	media := &fakeMedia{
		info: videoInfo{
			Duration:   30 * time.Second,
			Width:      320,
			Height:     240,
			VideoCodec: "h264",
			AudioCodec: "aac",
		},
		transcodeDelay: 100 * time.Millisecond,
	}
	w := newTestWorker(t, repo, store, media, kafkatest.New())
	// 故意让写回超时短于转码耗时：ctx 若在转码前创建，这里必失败。
	w.persistTimeout = 50 * time.Millisecond

	if err := w.process(context.Background(), testClaimed(nil)); err != nil {
		t.Fatalf("process() = %v，期望写回成功", err)
	}
	marks, _, _, failCalls, _ := repo.snapshot()
	if failCalls != 0 || len(marks) != 1 {
		t.Fatalf("MarkReady=%d 次，FailJob=%d 次，期望 1/0", len(marks), failCalls)
	}
}

func TestWorkerRemuxesH264AAC(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	media := &fakeMedia{info: videoInfo{
		Duration:   10 * time.Second,
		Width:      640,
		Height:     360,
		VideoCodec: "h264",
		AudioCodec: "aac",
	}}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	marks, _, _, _, _ := repo.snapshot()
	if len(marks) != 1 {
		t.Fatalf("MarkReady 调用 %d 次，期望 1", len(marks))
	}
	// copy 模式不缩放：尺寸与源一致。
	if marks[0].Width != 640 || marks[0].Height != 360 {
		t.Fatalf("remux 尺寸 = %dx%d，期望 640x360", marks[0].Width, marks[0].Height)
	}
}

// ---------------------------------------------------------------------------
// 反例 / 异常
// ---------------------------------------------------------------------------

func TestWorkerSkipsDuplicateMessage(t *testing.T) {
	repo := &fakeRepo{claim: nil} // ClaimJob 返回 nil = 重复/退避未到
	store := newFakeStore()
	media := &fakeMedia{}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	if len(repo.claimCalls) != 1 {
		t.Fatalf("ClaimJob 调用 %d 次", len(repo.claimCalls))
	}
	marks, _, _, failCalls, _ := repo.snapshot()
	if len(marks) != 0 || failCalls != 0 {
		t.Fatal("重复消息不应写任何状态")
	}
}

func TestWorkerSkipsPoisonMessage(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, newFakeStore(), &fakeMedia{}, fake)

	runOnce(t, w, fake, []byte("{not json"))

	if len(repo.claimCalls) != 0 {
		t.Fatal("解析失败的消息不应领取任务")
	}
}

func TestWorkerRejectsNonVideoFile(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(func(f *models.File) {
		f.Purpose = models.FilePurposeAvatar
		f.ContentType = "image/png"
	})}
	store := newFakeStore()
	media := &fakeMedia{}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	_, failCode, failRetry, failCalls, _ := repo.snapshot()
	if failCalls != 1 {
		t.Fatalf("FailJob 调用 %d 次，期望 1", failCalls)
	}
	if failCode != errCodeInvalidFile {
		t.Fatalf("error_code = %q，期望 %q", failCode, errCodeInvalidFile)
	}
	if failRetry {
		t.Fatal("invalid_file 不应重试")
	}
	if media.calls() != 0 {
		t.Fatal("校验失败不应调用 ffmpeg")
	}
}

func TestWorkerRejectsTooLongVideo(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	media := &fakeMedia{info: videoInfo{Duration: 3 * time.Hour, Width: 1280, Height: 720, VideoCodec: "h264"}}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	_, failCode, failRetry, failCalls, _ := repo.snapshot()
	if failCalls != 1 || failCode != errCodeDurationExceeded || failRetry {
		t.Fatalf("期望 duration_exceeded 永久失败，实际 calls=%d code=%q retry=%v", failCalls, failCode, failRetry)
	}
	if media.calls() != 0 {
		t.Fatal("时长超限不应调用 ffmpeg")
	}
}

func TestWorkerRetriesFFmpegFailure(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	media := &fakeMedia{
		info:         videoInfo{Duration: time.Minute, Width: 1280, Height: 720, VideoCodec: "vp9"},
		transcodeErr: errors.New("ffmpeg 退出码 1"),
	}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	_, failCode, failRetry, failCalls, backoff := repo.snapshot()
	if failCalls != 1 {
		t.Fatalf("FailJob 调用 %d 次", failCalls)
	}
	if failCode != errCodeFFmpegFailed || !failRetry {
		t.Fatalf("期望 ffmpeg_failed 可重试，实际 code=%q retry=%v", failCode, failRetry)
	}
	if backoff != time.Minute {
		t.Fatalf("attempts=1 应使用第一个退避 1m，实际 %s", backoff)
	}
}

func TestWorkerMarksNoVideoStreamPermanent(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	media := &fakeMedia{probeErr: errNoVideoStream}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	_, failCode, failRetry, failCalls, _ := repo.snapshot()
	if failCalls != 1 || failCode != errCodeNoVideoStream || failRetry {
		t.Fatalf("期望 no_video_stream 永久失败，实际 calls=%d code=%q retry=%v", failCalls, failCode, failRetry)
	}
}

func TestWorkerCleansHLSWhenUploadFails(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	store.putErr = errors.New("R2 不可用")
	media := &fakeMedia{info: videoInfo{Duration: time.Minute, Width: 1280, Height: 720, VideoCodec: "vp9"}}
	fake := kafkatest.New()
	w := newTestWorker(t, repo, store, media, fake)

	runOnce(t, w, fake, jobMessageBytes(t, 42))

	_, failCode, failRetry, failCalls, _ := repo.snapshot()
	if failCalls != 1 || failCode != errCodeUploadFailed || !failRetry {
		t.Fatalf("期望 upload_failed 可重试，实际 calls=%d code=%q retry=%v", failCalls, failCode, failRetry)
	}
	store.mu.Lock()
	deleted := append([]string(nil), store.deleted...)
	store.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != "hls/7/42/" {
		t.Fatalf("应清理 HLS 前缀，实际 %v", deleted)
	}
}

// ---------------------------------------------------------------------------
// 生命周期：停机不写失败状态
// ---------------------------------------------------------------------------

func TestWorkerDoesNotFailJobDuringShutdown(t *testing.T) {
	repo := &fakeRepo{claim: testClaimed(nil)}
	store := newFakeStore()
	media := &fakeMedia{
		info:         videoInfo{Duration: time.Minute, Width: 1280, Height: 720, VideoCodec: "vp9"},
		transcodeErr: context.Canceled,
	}
	w := newTestWorker(t, repo, store, media, kafkatest.New())

	// 模拟宽限期已过：shutdownCtx 取消，正在跑的任务收到取消。
	shutdownCtx, cancelShutdown := context.WithCancel(context.Background())
	cancelShutdown()
	w.shutdownCtx = shutdownCtx

	if err := w.process(context.Background(), testClaimed(nil)); err != nil {
		t.Fatalf("停机中断不应返回错误: %v", err)
	}

	marks, _, _, failCalls, _ := repo.snapshot()
	if failCalls != 0 || len(marks) != 0 {
		t.Fatalf("停机时不应写状态，实际 fail=%d mark=%d", failCalls, len(marks))
	}
}

// ---------------------------------------------------------------------------
// 纯函数：ffmpeg 参数
// ---------------------------------------------------------------------------

func TestFFmpegArgs(t *testing.T) {
	info := videoInfo{Width: 1920, Height: 1080, VideoCodec: "vp9"}

	t.Run("copy 模式只重封装", func(t *testing.T) {
		args := ffmpegArgs("/tmp/in", "/tmp/out", info, true, 720, 6, 2)
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "-c copy") {
			t.Fatalf("copy 模式缺少 -c copy: %s", joined)
		}
		if strings.Contains(joined, "libx264") {
			t.Fatalf("copy 模式不应重编码: %s", joined)
		}
	})

	t.Run("转码模式缩放并指定 HLS", func(t *testing.T) {
		args := ffmpegArgs("/tmp/in", "/tmp/out", info, false, 720, 6, 2)
		joined := strings.Join(args, " ")
		for _, want := range []string{
			"-c:v libx264",
			"-vf scale=-2:720",
			"-c:a aac",
			"-hls_time 6",
			"-hls_segment_filename /tmp/out/seg_%05d.ts",
			"/tmp/out/index.m3u8",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("缺少 %q: %s", want, joined)
			}
		}
	})

	t.Run("窄源不放大", func(t *testing.T) {
		args := ffmpegArgs("/tmp/in", "/tmp/out", videoInfo{Width: 640, Height: 360}, false, 720, 6, 2)
		if !strings.Contains(strings.Join(args, " "), "scale=-2:360") {
			t.Fatalf("360p 源不应放大到 720p: %v", args)
		}
	})
}

func TestOutputDimensions(t *testing.T) {
	info := videoInfo{Width: 1920, Height: 1080}
	if w, h := outputDimensions(info, false, 720); w != 1280 || h != 720 {
		t.Fatalf("1920x1080 限高 720 → %dx%d", w, h)
	}
	// 奇数高度会向下取偶，宽度按比例。
	if _, h := outputDimensions(videoInfo{Width: 1000, Height: 721}, false, 720); h != 720 {
		t.Fatalf("721 应取偶为 720，实际 %d", h)
	}
	if w, h := outputDimensions(info, true, 720); w != 1920 || h != 1080 {
		t.Fatalf("copy 应保持原尺寸，实际 %dx%d", w, h)
	}
}

// TestEnsureDiskSpace 覆盖充足、不足、Statfs 失败三种。
// Statfs 失败按实现约定放行（让 ffmpeg 自己报错，而不是误判容量）。
func TestEnsureDiskSpace(t *testing.T) {
	t.Run("充足", func(t *testing.T) {
		if err := ensureDiskSpace(t.TempDir(), 1); err != nil {
			t.Fatalf("err = %v，期望通过", err)
		}
	})

	t.Run("不足", func(t *testing.T) {
		// 1 EiB 超过任何测试机剩余空间。
		if err := ensureDiskSpace(t.TempDir(), 1<<60); err == nil {
			t.Fatal("期望返回空间不足错误")
		}
	})

	t.Run("Statfs 失败放行", func(t *testing.T) {
		if err := ensureDiskSpace("/definitely/not/a/real/dir", 1<<60); err != nil {
			t.Fatalf("err = %v，Statfs 失败应放行", err)
		}
	})
}

// TestProcessKillsTimedOutFFmpeg 用真实的 exec.CommandContext 跑一个忽略
// SIGTERM 的假 ffmpeg，断言 ctx 结束后整个进程组被杀、无残留进程。
//
// 不用固定 deadline 和 shell 启动竞速：先等假 ffmpeg 写出 pid（确认它
// 已在跑），再 cancel。CommandContext 对 deadline 和 cancel 走同一条
// Cancel 路径，所以这同样覆盖 jobTimeout 到期时的进程组 kill。
func TestProcessKillsTimedOutFFmpeg(t *testing.T) {
	dir := t.TempDir()
	outDir := filepath.Join(dir, "hls")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		t.Fatalf("创建输出目录: %v", err)
	}

	pidFile := filepath.Join(dir, "ffmpeg.pid")
	script := filepath.Join(dir, "fake-ffmpeg")
	body := "#!/bin/sh\ntrap '' TERM\necho $$ > '" + pidFile + "'\nsleep 30\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("写假 ffmpeg: %v", err)
	}

	m := &ffmpegMedia{ffmpegPath: script}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- m.transcode(ctx, filepath.Join(dir, "input"), outDir, videoInfo{Width: 320, Height: 240}, true)
	}()

	// 等假 ffmpeg 真正跑起来；满负载的 -race 全量测试下 shell 启动可能超过 1s。
	var pid int
	waitUntil := time.Now().Add(10 * time.Second)
	for pid == 0 {
		if raw, err := os.ReadFile(pidFile); err == nil {
			if p, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && p > 0 {
				pid = p
				break
			}
		}
		if time.Now().After(waitUntil) {
			t.Fatal("假 ffmpeg 10s 内未写出 pid")
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("期望取消后的错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 结束后进程组未被及时杀死")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("耗时 %v，取消后进程组未被及时杀死", elapsed)
	}

	// transcodeToHLS 遇到 ctx 已结束时返回 ctx.Err()（不是 ffmpeg 的
	// "signal: killed"）；deadline 版本会被归为可重试 timeout。这里单独
	// 断言映射，避免让测试依赖固定超时。
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("ctx.Err() = %v，期望 Canceled", ctx.Err())
	}
	if code, retryable := classifyTranscodeError(context.DeadlineExceeded); code != errCodeTimeout || !retryable {
		t.Fatalf("classifyTranscodeError(DeadlineExceeded) = (%q, %v)，期望 (%q, true)", code, retryable, errCodeTimeout)
	}

	// 等信号送达后确认进程已不存在。测试机是 Linux/macOS，ESRCH 表示已回收。
	time.Sleep(100 * time.Millisecond)
	if killErr := syscall.Kill(pid, 0); !errors.Is(killErr, syscall.ESRCH) {
		t.Fatalf("ffmpeg 进程 %d 仍存在: %v", pid, killErr)
	}
}
