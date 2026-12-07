package config

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// number 覆盖配置里的整数与浮点字段，让同类校验只写一次。
type number interface {
	~int | ~int64 | ~float64
}

func checkPositive[T number](name string, v T) error {
	if v <= 0 {
		return fmt.Errorf("%s 必须大于 0，当前 %v", name, v)
	}
	return nil
}

func checkNotGreater[T number](nameA string, a T, nameB string, b T) error {
	if a > b {
		return fmt.Errorf("%s 不能大于 %s，当前 %v > %v", nameA, nameB, a, b)
	}
	return nil
}

func checkDurationRange(name string, v, min, max time.Duration) error {
	if v < min || v > max {
		return fmt.Errorf("%s 必须在 %s-%s 之间，当前 %s", name, min, max, v)
	}
	return nil
}

func checkPublicBaseURL(raw string) error {
	if raw == "" {
		return nil
	}
	if !strings.HasPrefix(raw, "https://") {
		return fmt.Errorf("r2_public_base_url 必须以 https:// 开头，当前 %q", raw)
	}
	if strings.HasSuffix(raw, "/") {
		return fmt.Errorf("r2_public_base_url 末尾不能带 /，当前 %q", raw)
	}
	return nil
}

// validateUpload 集中校验上传配置。
// 用 errors.Join 一次报告全部非法项：改配置时不用“修一个、重启、再报下一个”。
// R2 字段全空/部分缺失的降级属于存储装配决策，不在这里判断。
func (c *Config) validateUpload() error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	add(checkDurationRange("upload_presign_ttl", c.UploadPresignTTL, time.Minute, time.Hour))
	add(checkDurationRange("upload_presign_ttl_video", c.UploadPresignTTLVideo, time.Minute, time.Hour))
	add(checkDurationRange("upload_pending_ttl", c.UploadPendingTTL, time.Hour, 7*24*time.Hour))
	add(checkDurationRange("upload_file_url_ttl", c.UploadFileURLTTL, time.Minute, time.Hour))
	add(checkDurationRange("upload_request_timeout", c.UploadRequestTimeout, 5*time.Second, 60*time.Second))
	add(checkUploadTimeoutBudget(c.UploadRequestTimeout))

	add(checkPositive("upload_avatar_max_bytes", c.UploadAvatarMaxBytes))
	add(checkPositive("upload_image_max_bytes", c.UploadImageMaxBytes))
	add(checkPositive("upload_video_max_bytes", c.UploadVideoMaxBytes))
	add(checkPositive("upload_document_max_bytes", c.UploadDocumentMaxBytes))
	add(checkNotGreater("upload_avatar_max_bytes", c.UploadAvatarMaxBytes,
		"upload_image_max_bytes", c.UploadImageMaxBytes))
	add(checkNotGreater("upload_image_max_bytes", c.UploadImageMaxBytes,
		"upload_video_max_bytes", c.UploadVideoMaxBytes))

	add(checkPositive("upload_avatar_max_dimension", c.UploadAvatarMaxDimension))
	add(checkPositive("upload_image_max_dimension", c.UploadImageMaxDimension))
	add(checkNotGreater("upload_avatar_max_dimension", c.UploadAvatarMaxDimension,
		"upload_image_max_dimension", c.UploadImageMaxDimension))

	add(checkPositive("upload_max_pending_per_user", c.UploadMaxPendingPerUser))
	add(checkPositive("upload_user_quota_bytes", c.UploadUserQuotaBytes))
	add(checkPositive("upload_rate_rps", c.UploadRateRPS))
	add(checkPositive("upload_rate_burst", c.UploadRateBurst))

	add(checkPublicBaseURL(c.R2PublicBaseURL))

	return errors.Join(errs...)
}

// validateTranscode 集中校验转码 worker 配置。
// transcode_enabled=false 时 worker 不启动，参数可以留默认值，但仍校验跨字段
// 关系（stale lock > job timeout），因为 relay 的回收逻辑一直在跑。
func (c *Config) validateTranscode() error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	if c.TranscodeWorkers < 1 || c.TranscodeWorkers > 8 {
		add(fmt.Errorf("transcode_workers 必须在 1-8 之间，当前 %d", c.TranscodeWorkers))
	}
	if c.TranscodeMaxAttempts < 1 || c.TranscodeMaxAttempts > 10 {
		add(fmt.Errorf("transcode_max_attempts 必须在 1-10 之间，当前 %d", c.TranscodeMaxAttempts))
	}

	add(checkDurationRange("transcode_job_timeout", c.TranscodeJobTimeout, time.Minute, time.Hour))
	add(checkDurationRange("transcode_shutdown_timeout", c.TranscodeShutdownTimeout, 5*time.Second, time.Minute))
	add(checkDurationRange("transcode_max_duration", c.TranscodeMaxDuration, time.Minute, 6*time.Hour))
	add(checkDurationRange("transcode_segment_url_ttl", c.TranscodeSegmentURLTTL, 5*time.Minute, 6*time.Hour))

	if c.TranscodeSegmentSeconds < 2 || c.TranscodeSegmentSeconds > 10 {
		add(fmt.Errorf("transcode_segment_seconds 必须在 2-10 之间，当前 %d", c.TranscodeSegmentSeconds))
	}
	if c.TranscodeMaxHeight < 240 || c.TranscodeMaxHeight > 2160 {
		add(fmt.Errorf("transcode_max_height 必须在 240-2160 之间，当前 %d", c.TranscodeMaxHeight))
	}
	if c.TranscodeFFmpegThreads < 1 || c.TranscodeFFmpegThreads > 8 {
		add(fmt.Errorf("transcode_ffmpeg_threads 必须在 1-8 之间，当前 %d", c.TranscodeFFmpegThreads))
	}

	// max.poll 必须大于单任务超时：否则成员在处理长任务时被踢出组，
	// 分区重分给别人，同一文件被两个 worker 同时转码。
	if c.KafkaMaxPollInterval <= c.TranscodeJobTimeout {
		add(fmt.Errorf("kafka_max_poll_interval 必须大于 transcode_job_timeout，当前 %s <= %s",
			c.KafkaMaxPollInterval, c.TranscodeJobTimeout))
	}

	if strings.TrimSpace(c.TranscodeFFmpegPath) == "" {
		add(errors.New("transcode_ffmpeg_path 不能为空"))
	}
	if strings.TrimSpace(c.TranscodeFFprobePath) == "" {
		add(errors.New("transcode_ffprobe_path 不能为空"))
	}
	if strings.TrimSpace(c.KafkaConsumerGroup) == "" {
		add(errors.New("kafka_consumer_group 不能为空"))
	}

	if _, err := c.TranscodeRetrySchedule(); err != nil {
		add(err)
	}

	return errors.Join(errs...)
}

// checkUploadTimeoutBudget 保证上传组超时不会顶到 HTTP 层硬超时：
// handler 到点后还要写响应，进程关闭时也要等在途请求收尾，两头都留 margin。
func checkUploadTimeoutBudget(d time.Duration) error {
	if d+UploadTimeoutMargin > HTTPWriteTimeout {
		return fmt.Errorf("upload_request_timeout 加 %s 余量后不能超过 HTTP WriteTimeout %s，当前 %s",
			UploadTimeoutMargin, HTTPWriteTimeout, d)
	}
	if d+UploadTimeoutMargin > HTTPShutdownTimeout {
		return fmt.Errorf("upload_request_timeout 加 %s 余量后不能超过优雅关闭等待 %s，当前 %s",
			UploadTimeoutMargin, HTTPShutdownTimeout, d)
	}
	return nil
}
