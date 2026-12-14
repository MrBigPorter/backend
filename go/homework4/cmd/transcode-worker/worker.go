package main

// 本文件是转码 worker 的核心：拉消息 → 条件领取 → 下载 → ffprobe/ffmpeg
// → 上传 HLS → 写回状态。失败按「可重试/终态」分流，停机时不写失败状态，
// 留给 relay 的 stale 回收。
//
// 投递语义是 at-least-once：同一条消息可能来多次。ClaimJob 的条件 UPDATE
// 会把重复消息挡掉（返回 nil），worker 直接提交 offset。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"blog/internal/workerobs"
	"blog/models"
	"blog/pkg/kafka"
	"blog/repository"
)

// 错误码写进 video_transcodes.error_code，runbook 按它排查：
//
//	invalid_file    文件不存在/类型不对/状态不是 ready —— 永久
//	ffprobe_failed  ffprobe 跑不起来或输出解析失败 —— 可重试（可能是临时环境问题）
//	no_video_stream 没有视频流 —— 永久
//	duration_exceeded 超过 transcode_max_duration —— 永久
//	ffmpeg_failed   ffmpeg 非零退出 —— 可重试
//	timeout         单任务超时 —— 可重试
//	empty_output    没有生成合法 HLS —— 永久
//	download_failed 从 R2 下载失败 —— 可重试
//	disk_full       临时盘不够 —— 可重试
//	upload_failed   上传 HLS 失败 —— 可重试
const (
	errCodeInvalidFile      = "invalid_file"
	errCodeFFprobeFailed    = "ffprobe_failed"
	errCodeNoVideoStream    = "no_video_stream"
	errCodeDurationExceeded = "duration_exceeded"
	errCodeFFmpegFailed     = "ffmpeg_failed"
	errCodeTimeout          = "timeout"
	errCodeEmptyOutput      = "empty_output"
	errCodeDownloadFailed   = "download_failed"
	errCodeDiskFull         = "disk_full"
	errCodeUploadFailed     = "upload_failed"
)

const (
	hlsManifestName  = "index.m3u8"
	hlsSegmentPrefix = "seg_"
	// 临时盘预留倍数：输入文件 + 输出切片 + 系统余量。
	diskSpaceFactor = 3
)

// hlsSegmentPattern 白名单：只接受 ffmpeg 生成的 seg_00000.ts 形式。
var hlsSegmentPattern = regexp.MustCompile(`^seg_[0-9]{5}\.ts$`)

// jobMessage 是任务消息体。消息只带 ID，具体内容以数据库为准：
// 拿到旧消息、文件已删除时，ClaimJob/校验会把任务判为 invalid_file。
type jobMessage struct {
	JobID   uint   `json:"job_id"`
	FileID  uint   `json:"file_id"`
	Attempt int    `json:"attempt"`
	Reason  string `json:"reason,omitempty"`
}

// objectStore 是 worker 需要的存储子集，避免把整个 storage.Store 塞进测试 fake。
type objectStore interface {
	GetObject(ctx context.Context, bucket, key string) (io.ReadCloser, error)
	PutObject(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error
	DeletePrefix(ctx context.Context, bucket, prefix string) error
}

// jobRepository 是 worker 需要的仓库子集；repository.TranscodeRepository 满足它。
type jobRepository interface {
	ClaimJob(ctx context.Context, fileID uint, workerID string) (*repository.ClaimedJob, error)
	MarkReady(ctx context.Context, jobID uint, workerID string, result repository.TranscodeResult) error
	FailJob(ctx context.Context, jobID uint, workerID, errCode string, retryable bool, backoff time.Duration) (bool, error)
}

// transcodeError 携带「错误码 + 是否值得重试」，让 process 不必猜。
type transcodeError struct {
	code      string
	retryable bool
	err       error
}

func (e *transcodeError) Error() string {
	return fmt.Sprintf("%s: %v", e.code, e.err)
}

func (e *transcodeError) Unwrap() error { return e.err }

func transcodeErr(code string, retryable bool, err error) error {
	return &transcodeError{code: code, retryable: retryable, err: err}
}

// worker 是单个 consumer 的处理循环。一个进程起 N 个 worker，
// 同组消费，Kafka 自动把分区分给它们。
type worker struct {
	repo     jobRepository
	store    objectStore
	media    mediaProcessor
	consumer kafka.Consumer
	log      *slog.Logger

	workerID string

	jobTimeout   time.Duration
	maxDuration  time.Duration
	maxHeight    int
	retryBackoff []time.Duration
	// persistTimeout 是状态写回（MarkReady/FailJob）的独立超时。
	// 必须在写库前才创建 ctx：WithTimeout 从创建时刻开始计时，
	// 提前创建会让超过该时长的转码任务永远写不回结果。
	persistTimeout time.Duration

	// shutdownCtx 在停机宽限期结束后取消，用来杀掉正在跑的 ffmpeg。
	shutdownCtx context.Context

	// obs 可为空（单测直接构造 worker 时）；非空时记录标准 worker 指标。
	obs *workerobs.Metrics
}

func (w *worker) recordOutcome(outcome string) {
	if w.obs != nil {
		w.obs.RecordOutcome(outcome)
	}
}

func (w *worker) recordLoopError(stage string) {
	if w.obs != nil {
		w.obs.RecordLoopError(stage)
	}
}

func (w *worker) startAttempt() func() {
	if w.obs == nil {
		return func() {}
	}
	start := time.Now()
	w.obs.InflightInc()
	return func() {
		w.obs.InflightDec()
		w.obs.ObserveProcessing(time.Since(start).Seconds())
	}
}

// run 是消费循环：拉一批 → 逐条处理并提交 → 继续。
// runCtx 取消时立刻停止拉取；正在处理的任务由 shutdownCtx 控制。
func (w *worker) run(runCtx context.Context) {
	w.log.Info("转码 worker 启动", "worker_id", w.workerID)

	for {
		records, err := w.consumer.Poll(runCtx)
		if err != nil {
			if runCtx.Err() != nil {
				return
			}
			//出错了 → continue → 又 Poll → 又立刻出错 → continue → ...一秒能转几千圈
			w.recordLoopError(workerobs.StagePoll)
			w.log.Error("拉取消息失败",
				"event", "poll_failed",
				"stage", workerobs.StagePoll,
				"worker_id", w.workerID,
				"err", err,
			)
			//所以睡 1 秒。 出错 → 记一条日志 → 等 1s → 再试
			sleepCtx(runCtx, time.Second)
			continue
		}
		if len(records) == 0 {
			// 真实 consumer 的 Poll 会阻塞；fake 不会，睡一下避免空转。
			sleepCtx(runCtx, 100*time.Millisecond)
			continue
		}

		for _, rec := range records {
			if err := w.handle(runCtx, rec); err != nil {
				if runCtx.Err() != nil {
					return
				}
				// 不提交：这条消息下次还会投递。本批剩余记录留给下一轮。
				w.log.Error("处理消息失败，稍后重投",
					"event", "message_failed",
					"worker_id", w.workerID,
					"err", err,
				)
				sleepCtx(runCtx, time.Second)
				break
			}
			// 单条提交：处理完一条推进一条 offset，崩溃只会重放未完成的部分。
			if err := w.consumer.Commit(runCtx, []kafka.Record{rec}); err != nil {
				if runCtx.Err() != nil {
					return
				}
				w.recordLoopError(workerobs.StageCommit)
				w.log.Error("提交 offset 失败",
					"event", "commit_failed",
					"stage", workerobs.StageCommit,
					"worker_id", w.workerID,
					"err", err,
				)
				sleepCtx(runCtx, time.Second)
				break
			}
		}
	}

}

// handle 处理一条消息。返回 nil 表示「可以提交 offset」：
// 包括重复消息、退避未到、毒消息（解析失败）这些「处理了但无需做事」的情况。
func (w *worker) handle(ctx context.Context, rec kafka.Record) error {
	done := w.startAttempt()
	defer done()

	var msg jobMessage
	if err := json.Unmarshal(rec.Value, &msg); err != nil {
		// 消息体不是我们写的格式：重试也没用，记日志后跳过。
		w.recordOutcome(workerobs.OutcomeSkipped)
		w.recordLoopError(workerobs.StageParse)
		w.log.Error("任务消息解析失败，跳过",
			"event", "message_parse_failed",
			"outcome", workerobs.OutcomeSkipped,
			"stage", workerobs.StageParse,
			"worker_id", w.workerID,
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
			"err", err,
		)
		return nil
	}
	if msg.FileID == 0 {
		w.recordOutcome(workerobs.OutcomeSkipped)
		w.recordLoopError(workerobs.StageParse)
		w.log.Error("任务消息缺少 file_id，跳过",
			"event", "message_invalid",
			"outcome", workerobs.OutcomeSkipped,
			"stage", workerobs.StageParse,
			"worker_id", w.workerID,
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
		)
		return nil
	}

	claimed, err := w.repo.ClaimJob(ctx, msg.FileID, w.workerID)
	if err != nil {
		w.recordLoopError(workerobs.StageClaim)
		w.log.Error("领取转码任务失败",
			"event", "claim_failed",
			"stage", workerobs.StageClaim,
			"worker_id", w.workerID,
			"job_id", msg.JobID,
			"file_id", msg.FileID,
			"attempt", msg.Attempt,
			"err", err,
		)
		return err
	}
	if claimed == nil {
		// 重复消息、退避未到或次数耗尽：不用处理，直接提交。
		w.recordOutcome(workerobs.OutcomeDuplicate)
		w.log.Info("转码任务无需处理，跳过",
			"event", "transcode_claim_skipped",
			"outcome", workerobs.OutcomeDuplicate,
			"worker_id", w.workerID,
			"job_id", msg.JobID,
			"file_id", msg.FileID,
			"attempt", msg.Attempt,
			"topic", rec.Topic,
			"partition", rec.Partition,
			"offset", rec.Offset,
		)
		return nil
	}
	return w.process(ctx, claimed)
}

// persistContext 为一次状态写回创建独立超时，默认 10s（测试可注入更短值）。
func (w *worker) persistContext() (context.Context, context.CancelFunc) {
	timeout := w.persistTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return context.WithTimeout(context.Background(), timeout)
}

// process 处理一条已领到的任务。
func (w *worker) process(runCtx context.Context, claimed *repository.ClaimedJob) error {
	job := claimed.Job
	log := w.log.With("worker_id", w.workerID, "job_id", job.ID, "file_id", job.FileID, "attempt", job.Attempts)
	log.Info("开始转码任务", "event", "transcode_started")

	// 单任务超时从「停机宽限上下文」派生：正常时受 jobTimeout 限制，
	// 停机宽限到期时 shutdownCtx 取消，ffmpeg 一起被杀。
	taskCtx, cancel := context.WithTimeout(w.shutdownCtx, w.jobTimeout)
	defer cancel()

	result, err := w.transcodeToHLS(taskCtx, claimed)
	if err != nil {
		// 停机（或停机宽限到期）导致的中断不算任务失败：
		// 不写 failed、不浪费一次 attempts，交给 relay 的 stale 回收。
		if w.shutdownCtx.Err() != nil || runCtx.Err() != nil {
			log.Warn("停机中断任务，留给 stale 回收", "event", "transcode_interrupted")
			return nil
		}

		w.recordLoopError(workerobs.StageProcess)
		code, retryable := classifyTranscodeError(err)
		backoff := w.backoffFor(job.Attempts)
		// 状态写回用独立短超时：任务上下文可能已超时/取消，
		// 但「记录结果/失败原因」仍应尽量完成。写库前才创建，
		// 避免把下载/转码耗时算进超时。
		persistCtx, cancelPersist := w.persistContext()
		retried, failErr := w.repo.FailJob(persistCtx, job.ID, w.workerID, code, retryable, backoff)
		cancelPersist()
		if failErr != nil {
			w.recordLoopError(workerobs.StageMark)
			log.Error("写回转码失败状态失败",
				"event", "transcode_fail_persist_failed",
				"stage", workerobs.StageMark,
				"error_code", code,
				"err", failErr,
			)
			return failErr
		}

		outcome := workerobs.OutcomeRetry
		if !retried {
			if retryable {
				outcome = workerobs.OutcomeDLQ
			} else {
				outcome = workerobs.OutcomeFailed
			}
		}
		w.recordOutcome(outcome)
		if retried {
			log.Warn("转码失败，安排重试",
				"event", "transcode_failed",
				"outcome", outcome,
				"error_code", code,
				"backoff", backoff,
			)
		} else {
			log.Error("转码失败，进入终态",
				"event", "transcode_failed",
				"outcome", outcome,
				"error_code", code,
			)
		}
		return nil
	}

	persistCtx, cancelPersist := w.persistContext()
	err = w.repo.MarkReady(persistCtx, job.ID, w.workerID, *result)
	cancelPersist()
	if err != nil {
		w.recordLoopError(workerobs.StageMark)
		log.Error("写回转码结果失败",
			"event", "transcode_ready_failed",
			"stage", workerobs.StageMark,
			"err", err,
		)
		return err
	}
	w.recordOutcome(workerobs.OutcomeSuccess)
	log.Info("转码完成",
		"event", "transcode_ready",
		"outcome", workerobs.OutcomeSuccess,
		"duration_ms", result.DurationMS,
		"width", result.Width,
		"height", result.Height,
		"output_bytes", result.OutputBytes,
	)
	return nil
}

// transcodeToHLS 是纯处理链：校验 → 下载 → 探测 → 转码 → 上传。
// 不碰数据库，失败时返回带错误码的 *transcodeError。
func (w *worker) transcodeToHLS(ctx context.Context, claimed *repository.ClaimedJob) (*repository.TranscodeResult, error) {
	file := claimed.File
	if err := w.validateFile(file); err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "transcode-*")
	if err != nil {
		return nil, transcodeErr(errCodeDiskFull, true, fmt.Errorf("创建临时目录: %w", err))
	}
	defer os.RemoveAll(tmpDir)

	// 临时盘检查：输入 + HLS 输出 + 余量。不够就别开始，免得跑到一半写满盘。
	if err := ensureDiskSpace(tmpDir, file.SizeBytes*diskSpaceFactor); err != nil {
		return nil, transcodeErr(errCodeDiskFull, true, err)
	}

	inPath := filepath.Join(tmpDir, "input")
	if err := w.download(ctx, file, inPath); err != nil {
		return nil, transcodeErr(errCodeDownloadFailed, true, err)
	}

	info, err := w.media.probe(ctx, inPath)
	if err != nil {
		if errors.Is(err, errNoVideoStream) {
			return nil, transcodeErr(errCodeNoVideoStream, false, err)
		}
		return nil, transcodeErr(errCodeFFprobeFailed, true, err)
	}
	if w.maxDuration > 0 && info.Duration > w.maxDuration {
		return nil, transcodeErr(errCodeDurationExceeded, false,
			fmt.Errorf("时长 %s 超过上限 %s", info.Duration, w.maxDuration))
	}

	// H.264 + AAC 直接 remux：不重编码，快且无损。
	copyOnly := info.VideoCodec == "h264" && (info.AudioCodec == "" || info.AudioCodec == "aac")

	outDir := filepath.Join(tmpDir, "hls")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		return nil, transcodeErr(errCodeDiskFull, true, fmt.Errorf("创建输出目录: %w", err))
	}

	if err := w.media.transcode(ctx, inPath, outDir, info, copyOnly); err != nil {
		if ctx.Err() != nil {
			// 被取消/超时的 ffmpeg 也会返回错误，交给上层按 timeout/停机处理。
			return nil, ctx.Err()
		}
		return nil, transcodeErr(errCodeFFmpegFailed, true, err)
	}

	result, err := w.uploadHLS(ctx, file, outDir, info, copyOnly)
	if err != nil {
		// 尽力清掉已上传的部分切片，避免留下半套 HLS。
		w.cleanupHLS(file)
		var te *transcodeError
		if errors.As(err, &te) {
			return nil, err
		}
		return nil, transcodeErr(errCodeUploadFailed, true, err)
	}
	return result, nil
}

// validateFile 在花时间下载之前先把明显不可转码的文件挡掉。
func (w *worker) validateFile(file models.File) error {
	if file.ID == 0 {
		return transcodeErr(errCodeInvalidFile, false, errors.New("文件不存在或已删除"))
	}
	if file.Purpose != models.FilePurposeAttachment {
		return transcodeErr(errCodeInvalidFile, false,
			fmt.Errorf("purpose=%s 不是 attachment", file.Purpose))
	}
	if file.Status != models.FileStatusReady {
		return transcodeErr(errCodeInvalidFile, false,
			fmt.Errorf("status=%s 不是 ready", file.Status))
	}
	switch file.ContentType {
	case "video/mp4", "video/webm":
	default:
		return transcodeErr(errCodeInvalidFile, false,
			fmt.Errorf("content_type=%s 不是支持的视频类型", file.ContentType))
	}
	return nil
}

// download 把原视频流式写到本地文件，内存占用与文件大小无关。
func (w *worker) download(ctx context.Context, file models.File, dst string) error {
	body, err := w.store.GetObject(ctx, file.FinalBucket, file.FinalKey)
	if err != nil {
		return fmt.Errorf("读取对象 %s: %w", file.FinalKey, err)
	}
	defer body.Close()

	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("创建本地文件: %w", err)
	}
	defer out.Close()

	n, err := io.Copy(out, body)
	if err != nil {
		return fmt.Errorf("下载对象: %w", err)
	}
	if n == 0 {
		return errors.New("下载到空文件")
	}
	return nil
}

// uploadHLS 先传 segment，最后传 manifest：
// manifest 是播放器入口，它出现时所有切片必须已经可读。
func (w *worker) uploadHLS(ctx context.Context, file models.File, outDir string, info videoInfo, copyOnly bool) (*repository.TranscodeResult, error) {
	segments, err := listHLSSegments(outDir)
	if err != nil {
		return nil, transcodeErr(errCodeEmptyOutput, false, err)
	}
	if _, err := os.Stat(filepath.Join(outDir, hlsManifestName)); err != nil {
		return nil, transcodeErr(errCodeEmptyOutput, false, fmt.Errorf("缺少 %s", hlsManifestName))
	}

	prefix := fmt.Sprintf("hls/%d/%d/", file.UserID, file.ID)
	var outputBytes int64

	for _, name := range segments {
		size, err := w.putFile(ctx, file.FinalBucket, prefix+name, filepath.Join(outDir, name), "video/mp2t")
		if err != nil {
			return nil, transcodeErr(errCodeUploadFailed, true, fmt.Errorf("上传切片 %s: %w", name, err))
		}
		outputBytes += size
	}

	manifestSize, err := w.putFile(ctx, file.FinalBucket, prefix+hlsManifestName,
		filepath.Join(outDir, hlsManifestName), "application/vnd.apple.mpegurl")
	if err != nil {
		return nil, transcodeErr(errCodeUploadFailed, true, fmt.Errorf("上传 manifest: %w", err))
	}
	outputBytes += manifestSize

	width, height := outputDimensions(info, copyOnly, w.maxHeight)
	return &repository.TranscodeResult{
		HLSPrefix:   strings.TrimSuffix(prefix, "/"),
		PlaylistKey: prefix + hlsManifestName,
		DurationMS:  info.Duration.Milliseconds(),
		Width:       width,
		Height:      height,
		OutputBytes: outputBytes,
	}, nil
}

// putFile 上传一个本地文件，返回字节数（用于统计 output_bytes）。
func (w *worker) putFile(ctx context.Context, bucket, key, path, contentType string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err := w.store.PutObject(ctx, bucket, key, f, stat.Size(), contentType); err != nil {
		return 0, err
	}
	return stat.Size(), nil
}

// cleanupHLS 尽力删除已上传的 HLS 前缀；失败只记日志，不覆盖原始错误。
func (w *worker) cleanupHLS(file models.File) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	prefix := fmt.Sprintf("hls/%d/%d/", file.UserID, file.ID)
	if err := w.store.DeletePrefix(ctx, file.FinalBucket, prefix); err != nil {
		w.log.Warn("清理 HLS 前缀失败", "worker_id", w.workerID, "file_id", file.ID, "err", err)
	}
}

// backoffFor 按已尝试次数选退避间隔：第 1 次失败用第 1 个间隔，
// 超出计划长度时沿用最后一个。
func (w *worker) backoffFor(attempts int) time.Duration {
	if len(w.retryBackoff) == 0 {
		return time.Minute
	}
	idx := attempts - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(w.retryBackoff) {
		idx = len(w.retryBackoff) - 1
	}
	return w.retryBackoff[idx]
}

// classifyTranscodeError 把错误映射成错误码与可重试标志。
func classifyTranscodeError(err error) (string, bool) {
	if errors.Is(err, context.DeadlineExceeded) {
		return errCodeTimeout, true
	}
	var te *transcodeError
	if errors.As(err, &te) {
		return te.code, te.retryable
	}
	// 没分类的错误（数据库之外的基本没有）按可重试处理，别把任务直接判死。
	return errCodeFFmpegFailed, true
}

// listHLSSegments 只接受 ffmpeg 生成的白名单文件名，按编号排序。
// 上传顺序稳定，播放器最早请求的 seg_00000 会最先就位。
func listHLSSegments(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取 HLS 输出目录: %w", err)
	}

	var segments []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if hlsSegmentPattern.MatchString(e.Name()) {
			segments = append(segments, e.Name())
		}
	}
	if len(segments) == 0 {
		return nil, errors.New("没有生成任何 HLS 切片")
	}
	sort.Strings(segments)
	return segments, nil
}

// ensureDiskSpace 检查 dir 所在文件系统还剩多少可用字节。
// Statfs 在极少数平台不可用时选择放行：宁可让 ffmpeg 自己报错，
// 也不要因为统计信息拿不到而误判失败。
func ensureDiskSpace(dir string, need int64) error {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return nil
	}
	avail := int64(stat.Bavail) * int64(stat.Bsize)
	if avail < need {
		return fmt.Errorf("临时盘可用 %d 字节，需要 %d 字节", avail, need)
	}
	return nil
}

// sleepCtx 是可被取消的等待，停机能立刻退出。
func sleepCtx(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
