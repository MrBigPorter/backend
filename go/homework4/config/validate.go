package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"strconv"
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

// validateMail 集中校验通知邮件与 SMTP 配置。
// mail_enabled=false 时 worker 不启动，但数值和跨字段关系仍然校验：
// 打开开关时不应该才发现配置写错。
func (c *Config) validateMail() error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	if c.MailWorkers < 1 || c.MailWorkers > 8 {
		add(fmt.Errorf("mail_workers 必须在 1-8 之间，当前 %d", c.MailWorkers))
	}
	if c.MailMaxAttempts < 1 || c.MailMaxAttempts > 10 {
		add(fmt.Errorf("mail_max_attempts 必须在 1-10 之间，当前 %d", c.MailMaxAttempts))
	}

	add(checkDurationRange("mail_send_timeout", c.MailSendTimeout, time.Second, 30*time.Second))
	add(checkDurationRange("mail_stale_lock", c.MailStaleLock, time.Minute, 30*time.Minute))
	add(checkDurationRange("mail_shutdown_timeout", c.MailShutdownTimeout, 5*time.Second, time.Minute))
	add(checkDurationRange("mail_retention", c.MailRetention, 24*time.Hour, 365*24*time.Hour))

	// 回收阈值必须大于单封发送超时，否则正常发送中的行会被误判为 stale。
	if c.MailStaleLock <= c.MailSendTimeout {
		add(fmt.Errorf("mail_stale_lock 必须大于 mail_send_timeout，当前 %s <= %s",
			c.MailStaleLock, c.MailSendTimeout))
	}

	if strings.TrimSpace(c.KafkaMailTopic) == "" {
		add(errors.New("kafka_mail_topic 不能为空"))
	}
	if strings.TrimSpace(c.KafkaMailDLQTopic) == "" {
		add(errors.New("kafka_mail_dlq_topic 不能为空"))
	}
	if strings.TrimSpace(c.KafkaMailConsumerGroup) == "" {
		add(errors.New("kafka_mail_consumer_group 不能为空"))
	}
	if _, err := c.MailRetrySchedule(); err != nil {
		add(err)
	}

	// 验证链接会直接发进邮件，发出去就撤不回：
	// 空串或缺 scheme 的地址必须在这里拦住，而不是让用户收到坏链接。
	base := strings.TrimSpace(c.MailVerifyBaseURL)
	if base == "" {
		add(errors.New("mail_verify_base_url 不能为空"))
	} else if u, err := url.Parse(base); err != nil ||
		(u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		add(fmt.Errorf("mail_verify_base_url 必须是 http/https 开头的完整地址，当前 %q", base))
	}

	if c.SMTPPort < 1 || c.SMTPPort > 65535 {
		add(fmt.Errorf("smtp_port 必须在 1-65535 之间，当前 %d", c.SMTPPort))
	}
	switch c.SMTPTLSMode {
	case "none", "starttls", "tls":
	default:
		add(fmt.Errorf("smtp_tls_mode 只能是 none/starttls/tls，当前 %q", c.SMTPTLSMode))
	}

	// 只有真正发信时才要求 host/from；关闭邮件功能时允许留空。
	if c.MailEnabled {
		if strings.TrimSpace(c.SMTPHost) == "" {
			add(errors.New("smtp_host 不能为空"))
		}
		if strings.TrimSpace(c.SMTPFrom) == "" {
			add(errors.New("smtp_from 不能为空"))
		} else if _, err := mail.ParseAddress(c.SMTPFrom); err != nil {
			add(fmt.Errorf("smtp_from 不是合法邮箱地址: %w", err))
		}
	}

	return errors.Join(errs...)
}

// validateCORS 校验每个允许来源都是精确的 http/https origin。
// 不接受通配符、路径、尾斜杠或查询串：跨域匹配按字符串精确比较，
// 写法宽松会让运维误以为子域/任意路径也被放行。
func (c *Config) validateCORS() error {
	var errs []error
	for _, raw := range c.CORSAllowedOriginList() {
		if raw == "*" {
			errs = append(errs, errors.New("cors_allowed_origins 不允许通配符 *，请逐个列出完整 origin"))
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("cors_allowed_origins 项 %q 不是合法 origin: %w", raw, err))
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			errs = append(errs, fmt.Errorf("cors_allowed_origins 项 %q 必须以 http:// 或 https:// 开头", raw))
			continue
		}
		if u.Host == "" {
			errs = append(errs, fmt.Errorf("cors_allowed_origins 项 %q 缺少主机名", raw))
			continue
		}
		if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
			errs = append(errs, fmt.Errorf("cors_allowed_origins 项 %q 只能是 scheme://host[:port]，不能带路径、查询串或尾斜杠", raw))
			continue
		}
		if raw != u.Scheme+"://"+u.Host {
			errs = append(errs, fmt.Errorf("cors_allowed_origins 项 %q 不是规范的完整 origin", raw))
		}
	}
	return errors.Join(errs...)
}

// validateTrustedProxies 校验每个可信代理项都是合法 IP 或 CIDR。
// 启动阶段拦下写错的网段，避免 Gin 静默回退到不信任任何代理。
func (c *Config) validateTrustedProxies() error {
	var errs []error
	for _, raw := range c.TrustedProxyList() {
		if strings.Contains(raw, "/") {
			if _, _, err := net.ParseCIDR(raw); err != nil {
				errs = append(errs, fmt.Errorf("trusted_proxies 项 %q 不是合法 CIDR: %w", raw, err))
			}
			continue
		}
		if net.ParseIP(raw) == nil {
			errs = append(errs, fmt.Errorf("trusted_proxies 项 %q 不是合法 IP 或 CIDR", raw))
		}
	}
	return errors.Join(errs...)
}

// validateMetrics 校验指标监听地址。指标关闭时允许留空，不做校验。
func (c *Config) validateMetrics() error {
	if !c.MetricsEnabled {
		return nil
	}
	bind := strings.TrimSpace(c.MetricsBind)
	if bind == "" {
		return errors.New("metrics_bind 不能为空")
	}
	if strings.Contains(bind, "://") {
		return fmt.Errorf("metrics_bind 不能带协议前缀，当前 %q", bind)
	}
	_, port, err := net.SplitHostPort(bind)
	if err != nil {
		return fmt.Errorf("metrics_bind 必须是 host:port，当前 %q", bind)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("metrics_bind 端口必须在 1-65535 之间，当前 %q", bind)
	}
	return nil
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
