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
