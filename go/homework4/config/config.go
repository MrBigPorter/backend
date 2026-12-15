package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// HTTP 服务器硬超时常量：配置校验与 internal/app 共用，避免两边数字漂移。
// 上传组最长 30s，Write/Shutdown 都留 5s 给写响应与进程收尾。
const (
	HTTPWriteTimeout    = 45 * time.Second
	HTTPShutdownTimeout = 35 * time.Second
	UploadTimeoutMargin = 5 * time.Second
)

type Config struct {
	// Env 决定加载哪个 yaml，也决定 gin 用 debug 还是 release。
	// 唯一来源是 CONFIG_ENV，不从 yaml 读，避免两个来源打架。
	Env               string        `mapstructure:"env"`
	Port              int           `mapstructure:"port"`
	DatabaseURL       string        `mapstructure:"database_url"`
	JWTSecret         string        `mapstructure:"jwt_secret"`
	LogLevel          string        `mapstructure:"log_level"`
	LogFormat         string        `mapstructure:"log_format"`
	DBMaxOpenConns    int           `mapstructure:"db_max_open_conns"`
	DBMaxIdleConns    int           `mapstructure:"db_max_idle_conns"`
	DBConnMaxLifetime time.Duration `mapstructure:"db_conn_max_lifetime"`
	DBConnMaxIdleTime time.Duration `mapstructure:"db_conn_max_idle_time"`

	// 请求超时、后台批处理与日志队列参数
	RequestTimeout     time.Duration `mapstructure:"request_timeout"`
	ViewFlushInterval  time.Duration `mapstructure:"view_flush_interval"`
	ViewFlushTimeout   time.Duration `mapstructure:"view_flush_timeout"`
	ViewFlushBatchSize int           `mapstructure:"view_flush_batch_size"`
	LikeFlushInterval  time.Duration `mapstructure:"like_flush_interval"`
	LikeFlushTimeout   time.Duration `mapstructure:"like_flush_timeout"`
	LikeFlushBatchSize int           `mapstructure:"like_flush_batch_size"`
	LogQueueSize       int           `mapstructure:"log_queue_size"`

	// Prometheus 指标独立端口；关闭后不监听
	MetricsEnabled bool   `mapstructure:"metrics_enabled"`
	MetricsBind    string `mapstructure:"metrics_bind"`

	// Redis 详情缓存；RedisAddr 为空表示不启用（上层注入 Noop）
	RedisAddr       string `mapstructure:"redis_addr"`
	RedisPassword   string `mapstructure:"redis_password"`
	RedisDB         int    `mapstructure:"redis_db"`
	CacheTTLSeconds int    `mapstructure:"cache_ttl_seconds"`

	// 公开接口限流；RateLimitEnabled 为 false 时 router 不挂中间件
	RateLimitEnabled     bool    `mapstructure:"rate_limit_enabled"`
	RateLimitRPS         float64 `mapstructure:"rate_limit_rps"`
	RateLimitBurst       int     `mapstructure:"rate_limit_burst"`
	RateLimitIdleSeconds int     `mapstructure:"rate_limit_idle_seconds"`
	RateLimitMaxEntries  int     `mapstructure:"rate_limit_max_entries"`

	// 文件上传开关；false 时 storage 注入 Disabled，上传接口返回 503
	UploadEnabled bool `mapstructure:"upload_enabled"`

	// Cloudflare R2；凭据只从环境变量注入，不写进 yaml
	R2AccountID       string `mapstructure:"r2_account_id"`
	R2Endpoint        string `mapstructure:"r2_endpoint"`
	R2Region          string `mapstructure:"r2_region"`
	R2AccessKeyID     string `mapstructure:"r2_access_key_id"`
	R2SecretAccessKey string `mapstructure:"r2_secret_access_key"`
	R2PrivateBucket   string `mapstructure:"r2_private_bucket"`
	R2PublicBucket    string `mapstructure:"r2_public_bucket"`
	R2PublicBaseURL   string `mapstructure:"r2_public_base_url"`

	// 上传 TTL 与接口超时
	UploadPresignTTL      time.Duration `mapstructure:"upload_presign_ttl"`
	UploadPresignTTLVideo time.Duration `mapstructure:"upload_presign_ttl_video"`
	UploadPendingTTL      time.Duration `mapstructure:"upload_pending_ttl"`
	UploadFileURLTTL      time.Duration `mapstructure:"upload_file_url_ttl"`
	UploadRequestTimeout  time.Duration `mapstructure:"upload_request_timeout"`

	// 四类文件上限；按 content_type 选择，不新增 purpose 值
	UploadAvatarMaxBytes   int64 `mapstructure:"upload_avatar_max_bytes"`
	UploadImageMaxBytes    int64 `mapstructure:"upload_image_max_bytes"`
	UploadVideoMaxBytes    int64 `mapstructure:"upload_video_max_bytes"`
	UploadDocumentMaxBytes int64 `mapstructure:"upload_document_max_bytes"`

	// 图片尺寸上限与每用户配额
	UploadAvatarMaxDimension int   `mapstructure:"upload_avatar_max_dimension"`
	UploadImageMaxDimension  int   `mapstructure:"upload_image_max_dimension"`
	UploadMaxPendingPerUser  int   `mapstructure:"upload_max_pending_per_user"`
	UploadUserQuotaBytes     int64 `mapstructure:"upload_user_quota_bytes"`

	// 上传接口按用户限流，独立于公开接口的 IP 限流
	UploadRateRPS   float64 `mapstructure:"upload_rate_rps"`
	UploadRateBurst int     `mapstructure:"upload_rate_burst"`

	// Kafka：outbox relay 与 worker 使用；API 进程不连 Kafka
	KafkaBrokers            string        `mapstructure:"kafka_brokers"`              // 逗号分隔，如 "kafka:9092,kafka2:9092"
	KafkaOutboxPollInterval time.Duration `mapstructure:"kafka_outbox_poll_interval"` // 多久看一次 outbox
	KafkaOutboxBatch        int           `mapstructure:"kafka_outbox_batch"`         // 每批最多领多少行

	// 转码任务：relay 回收与 worker 共用；API 不读
	KafkaTranscodeTopic    string        `mapstructure:"kafka_transcode_topic"`
	KafkaTranscodeDLQTopic string        `mapstructure:"kafka_transcode_dlq_topic"`
	TranscodeStaleLock     time.Duration `mapstructure:"transcode_stale_lock"`      // processing 超过这么久视为 worker 已死
	TranscodeSegmentURLTTL time.Duration `mapstructure:"transcode_segment_url_ttl"` // manifest 里 segment 签名 GET 的有效期（API 读取）

	// 转码 worker：只有 cmd/transcode-worker 读取，API/relay 不用
	TranscodeEnabled         bool          `mapstructure:"transcode_enabled"`
	KafkaConsumerGroup       string        `mapstructure:"kafka_consumer_group"`
	KafkaMaxPollInterval     time.Duration `mapstructure:"kafka_max_poll_interval"` // 必须 > transcode_job_timeout
	TranscodeWorkers         int           `mapstructure:"transcode_workers"`       // consumer 数量，1-8
	TranscodeMaxAttempts     int           `mapstructure:"transcode_max_attempts"`
	TranscodeJobTimeout      time.Duration `mapstructure:"transcode_job_timeout"`
	TranscodeShutdownTimeout time.Duration `mapstructure:"transcode_shutdown_timeout"`
	TranscodeFFmpegPath      string        `mapstructure:"transcode_ffmpeg_path"`
	TranscodeFFprobePath     string        `mapstructure:"transcode_ffprobe_path"`
	TranscodeMaxDuration     time.Duration `mapstructure:"transcode_max_duration"`
	TranscodeSegmentSeconds  int           `mapstructure:"transcode_segment_seconds"`
	TranscodeMaxHeight       int           `mapstructure:"transcode_max_height"`
	TranscodeFFmpegThreads   int           `mapstructure:"transcode_ffmpeg_threads"`
	TranscodeRetryBackoff    string        `mapstructure:"transcode_retry_backoff"` // 逗号分隔，如 "1m,5m,15m"

	// 通知邮件链路：API 在业务事务里写投递 + outbox，relay 发 Kafka，
	// mail-worker 消费后发 SMTP。API 进程不读 smtp_*。
	MailEnabled            bool          `mapstructure:"mail_enabled"`
	KafkaMailTopic         string        `mapstructure:"kafka_mail_topic"`
	KafkaMailDLQTopic      string        `mapstructure:"kafka_mail_dlq_topic"`
	KafkaMailConsumerGroup string        `mapstructure:"kafka_mail_consumer_group"`
	MailWorkers            int           `mapstructure:"mail_workers"` // consumer 数量，1-8
	MailMaxAttempts        int           `mapstructure:"mail_max_attempts"`
	MailRetryBackoff       string        `mapstructure:"mail_retry_backoff"` // 逗号分隔，如 "1m,5m,15m"
	MailSendTimeout        time.Duration `mapstructure:"mail_send_timeout"`
	MailStaleLock          time.Duration `mapstructure:"mail_stale_lock"` // processing 超过这么久视为 worker 已死
	MailShutdownTimeout    time.Duration `mapstructure:"mail_shutdown_timeout"`
	MailRetention          time.Duration `mapstructure:"mail_retention"`       // 终态投递记录保留期
	MailVerifyBaseURL      string        `mapstructure:"mail_verify_base_url"` // 验证链接前缀，如 https://blog.example.com

	// SMTP；密码只从环境变量注入，不写进 yaml
	SMTPHost     string `mapstructure:"smtp_host"`
	SMTPPort     int    `mapstructure:"smtp_port"`
	SMTPUsername string `mapstructure:"smtp_username"`
	SMTPPassword string `mapstructure:"smtp_password"`
	SMTPFrom     string `mapstructure:"smtp_from"`
	SMTPFromName string `mapstructure:"smtp_from_name"`
	SMTPTLSMode  string `mapstructure:"smtp_tls_mode"`

	SwaggerEnabled     bool   `mapstructure:"swagger_enabled"`
	CORSAllowedOrigins string `mapstructure:"cors_allowed_origins"`
	TrustedProxies     string `mapstructure:"trusted_proxies"`

	EventQueueSize    int `mapstructure:"event_queue_size"`
	EventQueueWorkers int `mapstructure:"event_queue_workers"`
}

func Load() (*Config, error) {
	//选择环境
	env := "dev"
	if v := os.Getenv("CONFIG_ENV"); v != "" {
		env = v
	}

	// 1.1 环境名只允许三种；非法值不继续拼文件名。
	// 否则 CONFIG_ENV=prd 会报 "config.prd not found"，看不出是环境名拼错；
	// 带路径分隔符的取值还会让配置查找跳出目录。
	switch env {
	case "dev", "test", "prod":
	default:
		return nil, fmt.Errorf("env 只能是 dev/test/prod，当前 %q", env)
	}

	v := viper.New()                 // 用实例，不用全局
	v.SetConfigName("config." + env) // config.dev / config.prod
	v.SetConfigType("yaml")

	// 配置目录允许用 CONFIG_DIR 覆盖，默认 config。
	// 写死相对路径时，只能从仓库根目录启动；换目录启动会找不到配置。
	configDir := os.Getenv("CONFIG_DIR")
	if configDir == "" {
		configDir = "config"
	}
	v.AddConfigPath(configDir)

	// 2. 默认值：yaml 里缺这个键、且没有环境变量时才用；
	//    注意配置文件本身缺失会在第 4 步直接报错，不会靠默认值继续跑。
	//    jwt_secret 的默认值只服务 dev；prod 漏配会静默继承它，靠第 6 步拦下。
	v.SetDefault("port", 8080)
	v.SetDefault("database_url", "host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable")
	v.SetDefault("jwt_secret", "dev-secret-change-me-at-least-32-bytes")
	v.SetDefault("log_level", "info")
	v.SetDefault("log_format", "text")

	//连接池
	v.SetDefault("db_max_open_conns", 25)        //MaxOpen < 1 → 启动失败
	v.SetDefault("db_max_idle_conns", 10)        //MaxIdle < 0 || MaxIdle > MaxOpen → 启动失败
	v.SetDefault("db_conn_max_lifetime", "30m")  //MaxLifetime <= 0 → 启动失败
	v.SetDefault("db_conn_max_idle_time", "10m") //MaxIdleTime <= 0 → 启动失败

	// 请求超时与后台任务参数
	v.SetDefault("request_timeout", "3s")
	v.SetDefault("view_flush_interval", "5s")
	v.SetDefault("view_flush_timeout", "2s")
	v.SetDefault("view_flush_batch_size", 500)
	v.SetDefault("like_flush_interval", "5s")
	v.SetDefault("like_flush_timeout", "2s")
	v.SetDefault("like_flush_batch_size", 500)
	v.SetDefault("log_queue_size", 1024)
	v.SetDefault("event_queue_size", 256)
	v.SetDefault("event_queue_workers", 4)

	// Prometheus 指标：默认开启，监听本机回环；主端口不暴露 /metrics
	v.SetDefault("metrics_enabled", true)
	v.SetDefault("metrics_bind", "127.0.0.1:9091")

	// Redis 详情缓存：默认不启用，开发环境在 config.dev.yaml 里指向本地容器
	v.SetDefault("redis_addr", "")
	v.SetDefault("redis_password", "")
	v.SetDefault("redis_db", 0)
	v.SetDefault("cache_ttl_seconds", 60)

	// 公开接口限流：默认开启，按 IP 每秒 5 个、突发 10 个，空闲 5 分钟回收
	v.SetDefault("rate_limit_enabled", true)
	v.SetDefault("rate_limit_rps", 5.0)
	v.SetDefault("rate_limit_burst", 10)
	v.SetDefault("rate_limit_idle_seconds", 300)
	v.SetDefault("rate_limit_max_entries", 10000)

	// 文件上传：R2 凭据/桶名默认留空，由 .env 注入；全部为空时 dev/test 降级 Disabled
	v.SetDefault("upload_enabled", true)
	v.SetDefault("r2_account_id", "")
	v.SetDefault("r2_endpoint", "")
	v.SetDefault("r2_region", "auto")
	v.SetDefault("r2_access_key_id", "")
	v.SetDefault("r2_secret_access_key", "")
	v.SetDefault("r2_private_bucket", "")
	v.SetDefault("r2_public_bucket", "")
	v.SetDefault("r2_public_base_url", "")

	v.SetDefault("upload_presign_ttl", "15m")
	// 视频文件大，慢网下 15m 不够；单列 1h，仍受 SigV4 的 7 天上限约束。
	v.SetDefault("upload_presign_ttl_video", "1h")
	v.SetDefault("upload_pending_ttl", "24h")
	v.SetDefault("upload_file_url_ttl", "15m")
	v.SetDefault("upload_request_timeout", "30s")

	v.SetDefault("upload_avatar_max_bytes", 2*1024*1024)
	v.SetDefault("upload_image_max_bytes", 10*1024*1024)
	v.SetDefault("upload_video_max_bytes", 100*1024*1024)
	v.SetDefault("upload_document_max_bytes", 25*1024*1024)
	v.SetDefault("upload_avatar_max_dimension", 1024)
	v.SetDefault("upload_image_max_dimension", 8192)
	v.SetDefault("upload_max_pending_per_user", 20)
	v.SetDefault("upload_user_quota_bytes", 1024*1024*1024)

	v.SetDefault("upload_rate_rps", 1.0)
	v.SetDefault("upload_rate_burst", 10)

	// Kafka：本机 compose 的 kafka:9092；relay 才用，API 不连
	v.SetDefault("kafka_brokers", "localhost:9092")
	v.SetDefault("kafka_outbox_poll_interval", "1s")
	v.SetDefault("kafka_outbox_batch", 100)
	v.SetDefault("kafka_transcode_topic", "video.transcode.jobs")
	v.SetDefault("kafka_transcode_dlq_topic", "video.transcode.dlq")
	v.SetDefault("transcode_stale_lock", "35m")
	v.SetDefault("transcode_segment_url_ttl", "6h")

	// 转码 worker 默认值；与 design.md「Kafka / HLS 配置」表一致。
	v.SetDefault("transcode_enabled", true)
	v.SetDefault("kafka_consumer_group", "transcode-workers")
	v.SetDefault("kafka_max_poll_interval", "40m")
	v.SetDefault("transcode_workers", 2)
	v.SetDefault("transcode_max_attempts", 3)
	v.SetDefault("transcode_job_timeout", "30m")
	v.SetDefault("transcode_shutdown_timeout", "30s")
	v.SetDefault("transcode_ffmpeg_path", "ffmpeg")
	v.SetDefault("transcode_ffprobe_path", "ffprobe")
	v.SetDefault("transcode_max_duration", "2h")
	v.SetDefault("transcode_segment_seconds", 6)
	v.SetDefault("transcode_max_height", 720)
	v.SetDefault("transcode_ffmpeg_threads", 2)
	v.SetDefault("transcode_retry_backoff", "1m,5m,15m")

	// 通知邮件：默认连本地 Mailpit（无认证），prod 由环境变量覆盖。
	// mail_max_attempts 只作为配置契约；当前投递行登记时使用迁移里的默认值 4。
	v.SetDefault("mail_enabled", true)
	v.SetDefault("kafka_mail_topic", "notification.email")
	v.SetDefault("kafka_mail_dlq_topic", "notification.email.dlq")
	v.SetDefault("kafka_mail_consumer_group", "mail-workers")
	v.SetDefault("mail_workers", 2)
	v.SetDefault("mail_max_attempts", 4)
	v.SetDefault("mail_retry_backoff", "1m,5m,15m")
	v.SetDefault("mail_send_timeout", "10s")
	v.SetDefault("mail_stale_lock", "2m")
	v.SetDefault("mail_shutdown_timeout", "15s")
	v.SetDefault("mail_retention", "720h")
	v.SetDefault("mail_verify_base_url", "http://localhost:8080")

	v.SetDefault("smtp_host", "localhost")
	v.SetDefault("smtp_port", 1025)
	v.SetDefault("smtp_username", "")
	v.SetDefault("smtp_password", "")
	v.SetDefault("smtp_from", "no-reply@blog.local")
	v.SetDefault("smtp_from_name", "博客")
	v.SetDefault("smtp_tls_mode", "none")

	v.SetDefault("swagger_enabled", env != "prod")
	v.SetDefault("cors_allowed_origins", "")
	v.SetDefault("trusted_proxies", "")

	// 3. 环境变量覆盖：DATABASE_URL 对应 database_url
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	// 4. 读文件
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	// 5. 填结构体
	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	// yaml 里没有 env 键，Unmarshal 不会填；以 CONFIG_ENV 为唯一来源手动赋值。
	cfg.Env = env

	// 6. 启动校验：配置错误在连库和监听之前失败。
	//    以前 port 写错要等 r.Run 才报，database_url 为空要等创建连接池才报。
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, fmt.Errorf("port 必须在 1-65535 之间，当前 %d", cfg.Port)
	}

	// 数据库连接池
	if cfg.DBMaxOpenConns < 1 {
		return nil, fmt.Errorf("db_max_open_conns 必须大于 0，当前 %d", cfg.DBMaxOpenConns)
	}
	if cfg.DBMaxIdleConns < 0 || cfg.DBMaxIdleConns > cfg.DBMaxOpenConns {
		return nil, fmt.Errorf("db_max_idle_conns 必须在 0-%d 之间，当前 %d", cfg.DBMaxOpenConns, cfg.DBMaxIdleConns)
	}
	if cfg.DBConnMaxLifetime <= 0 {
		return nil, fmt.Errorf("db_conn_max_lifetime 必须大于 0，当前 %s", cfg.DBConnMaxLifetime)
	}
	if cfg.DBConnMaxIdleTime <= 0 {
		return nil, fmt.Errorf("db_conn_max_idle_time 必须大于 0，当前 %s", cfg.DBConnMaxIdleTime)
	}

	// 请求超时与后台任务参数
	if cfg.RequestTimeout <= 0 || cfg.RequestTimeout >= 10*time.Second {
		// 35s 优雅关闭等待、45s HTTP WriteTimeout 都远大于 10s，10s 校验已覆盖。
		return nil, fmt.Errorf("request_timeout 必须在 (0, 10s) 之间，当前 %s", cfg.RequestTimeout)
	}
	if cfg.ViewFlushInterval <= 0 {
		return nil, fmt.Errorf("view_flush_interval 必须大于 0，当前 %s", cfg.ViewFlushInterval)
	}
	if cfg.ViewFlushTimeout <= 0 {
		return nil, fmt.Errorf("view_flush_timeout 必须大于 0，当前 %s", cfg.ViewFlushTimeout)
	}
	if cfg.ViewFlushBatchSize <= 0 {
		return nil, fmt.Errorf("view_flush_batch_size 必须大于 0，当前 %d", cfg.ViewFlushBatchSize)
	}
	if cfg.LikeFlushInterval <= 0 {
		return nil, fmt.Errorf("like_flush_interval 必须大于 0，当前 %s", cfg.LikeFlushInterval)
	}
	if cfg.LikeFlushTimeout <= 0 {
		return nil, fmt.Errorf("like_flush_timeout 必须大于 0，当前 %s", cfg.LikeFlushTimeout)
	}
	if cfg.LikeFlushBatchSize <= 0 {
		return nil, fmt.Errorf("like_flush_batch_size 必须大于 0，当前 %d", cfg.LikeFlushBatchSize)
	}
	if cfg.LogQueueSize <= 0 {
		return nil, fmt.Errorf("log_queue_size 必须大于 0，当前 %d", cfg.LogQueueSize)
	}

	if cfg.EventQueueSize <= 0 {
		return nil, fmt.Errorf("event_queue_size 必须大于 0，当前 %d", cfg.EventQueueSize)
	}
	if cfg.EventQueueWorkers <= 0 {
		return nil, fmt.Errorf("event_queue_workers 必须大于 0，当前 %d", cfg.EventQueueWorkers)
	}

	// Redis 缓存：地址为空合法（禁用缓存），但 TTL 和 DB 编号必须有效
	if cfg.CacheTTLSeconds <= 0 {
		return nil, fmt.Errorf("cache_ttl_seconds 必须大于 0，当前 %d", cfg.CacheTTLSeconds)
	}
	if cfg.RedisDB < 0 {
		return nil, fmt.Errorf("redis_db 不能为负数，当前 %d", cfg.RedisDB)
	}

	// 限流：即使关闭开关也校验，避免配置写错后打开开关才暴露
	if cfg.RateLimitRPS <= 0 {
		return nil, fmt.Errorf("rate_limit_rps 必须大于 0，当前 %g", cfg.RateLimitRPS)
	}
	if cfg.RateLimitBurst <= 0 {
		return nil, fmt.Errorf("rate_limit_burst 必须大于 0，当前 %d", cfg.RateLimitBurst)
	}
	if cfg.RateLimitIdleSeconds <= 0 {
		return nil, fmt.Errorf("rate_limit_idle_seconds 必须大于 0，当前 %d", cfg.RateLimitIdleSeconds)
	}
	if cfg.RateLimitMaxEntries <= 0 {
		return nil, fmt.Errorf("rate_limit_max_entries 必须大于 0，当前 %d", cfg.RateLimitMaxEntries)
	}

	// 文件上传：数值与跨字段校验集中在 validateUpload（validate.go），一次报全。
	// R2 字段全空/部分缺失的降级放到存储装配阶段，这里只校验数值。
	if err := cfg.validateUpload(); err != nil {
		return nil, err
	}

	// Kafka：空地址等于永远连不上，启动期直接拒绝。
	if len(cfg.KafkaBrokerList()) == 0 {
		return nil, errors.New("kafka_brokers 不能为空")
	}
	if cfg.KafkaOutboxPollInterval <= 0 {
		return nil, fmt.Errorf("kafka_outbox_poll_interval 必须大于 0，当前 %s", cfg.KafkaOutboxPollInterval)
	}
	if cfg.KafkaOutboxBatch < 1 || cfg.KafkaOutboxBatch > 1000 {
		return nil, fmt.Errorf("kafka_outbox_batch 必须在 1-1000 之间，当前 %d", cfg.KafkaOutboxBatch)
	}
	if strings.TrimSpace(cfg.KafkaTranscodeTopic) == "" {
		return nil, errors.New("kafka_transcode_topic 不能为空")
	}
	if strings.TrimSpace(cfg.KafkaTranscodeDLQTopic) == "" {
		return nil, errors.New("kafka_transcode_dlq_topic 不能为空")
	}
	// 必须明显大于单任务超时（默认 30m），否则正常转码会被误回收。
	if cfg.TranscodeStaleLock < time.Minute {
		return nil, fmt.Errorf("transcode_stale_lock 至少 1m，当前 %s", cfg.TranscodeStaleLock)
	}
	if cfg.TranscodeStaleLock <= cfg.TranscodeJobTimeout {
		return nil, fmt.Errorf("transcode_stale_lock 必须大于 transcode_job_timeout，当前 %s <= %s",
			cfg.TranscodeStaleLock, cfg.TranscodeJobTimeout)
	}

	// 转码 worker 的数值与交叉校验；一次报全，和 validateUpload 同一套路。
	if err := cfg.validateTranscode(); err != nil {
		return nil, err
	}

	// 通知邮件与 SMTP 配置；mail_enabled=false 时只跳过 host/from 必填。
	if err := cfg.validateMail(); err != nil {
		return nil, err
	}

	// 跨域来源与可信代理都是启动期安全边界，写错必须 fail fast。
	if err := cfg.validateCORS(); err != nil {
		return nil, err
	}
	if err := cfg.validateTrustedProxies(); err != nil {
		return nil, err
	}
	if err := cfg.validateMetrics(); err != nil {
		return nil, err
	}

	// prod 的 yaml 里 database_url 是空字符串，会覆盖上面的默认值；
	// 不注入 DATABASE_URL 时以前要到 db.New 才失败。TrimSpace 兼顾纯空白。
	if strings.TrimSpace(cfg.DatabaseURL) == "" {
		return nil, errors.New("database_url 不能为空")
	}

	if cfg.JWTSecret == "" {
		return nil, errors.New("jwt_secret 不能为空")
	}

	// prod 漏配 jwt_secret 时会落到开发默认值，签名密钥因此公开可猜；
	// 必须在启动阶段拒绝，不能只靠文档提醒。
	const defaultJWTSecret = "dev-secret-change-me-at-least-32-bytes"
	if cfg.Env == "prod" && cfg.JWTSecret == defaultJWTSecret {
		return nil, errors.New("jwt_secret 不能使用开发默认值")
	}

	return &cfg, nil

}

// KafkaBrokerList 把逗号分隔的地址拆成列表。
// 不用 []string 字段是因为环境变量只能传字符串，viper 不会自动按逗号拆。
func (c *Config) KafkaBrokerList() []string {
	parts := strings.Split(c.KafkaBrokers, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// CORSAllowedOriginList 把逗号分隔的允许来源拆成精确匹配列表。
// 空值与重复项直接忽略；格式合法性由 validateCORS 在启动阶段校验。
func (c *Config) CORSAllowedOriginList() []string {
	parts := strings.Split(c.CORSAllowedOrigins, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// TrustedProxyList 把逗号分隔的 IP/CIDR 拆成列表。
// 空值与重复项直接忽略；格式合法性由 validateTrustedProxies 在启动阶段校验。
func (c *Config) TrustedProxyList() []string {
	parts := strings.Split(c.TrustedProxies, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// TranscodeRetrySchedule 把 "1m,5m,15m" 解析成重试间隔。
// 第 N 次失败用第 N 个间隔；不够长时沿用最后一个，避免越界。
func (c *Config) TranscodeRetrySchedule() ([]time.Duration, error) {
	parts := strings.Split(c.TranscodeRetryBackoff, ",")
	out := make([]time.Duration, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("transcode_retry_backoff 中的 %q 不是合法时长: %w", s, err)
		}
		if d <= 0 {
			return nil, fmt.Errorf("transcode_retry_backoff 必须大于 0，当前 %q", s)
		}
		out = append(out, d)
	}
	if len(out) == 0 {
		return nil, errors.New("transcode_retry_backoff 不能为空")
	}
	return out, nil
}

// MailRetrySchedule 把 mail_retry_backoff 解析成重试间隔。
// 规则同 TranscodeRetrySchedule：第 N 次失败用第 N 个间隔，不够长沿用最后一个。
func (c *Config) MailRetrySchedule() ([]time.Duration, error) {
	parts := strings.Split(c.MailRetryBackoff, ",")
	out := make([]time.Duration, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("mail_retry_backoff 中的 %q 不是合法时长: %w", s, err)
		}
		if d <= 0 {
			return nil, fmt.Errorf("mail_retry_backoff 必须大于 0，当前 %q", s)
		}
		out = append(out, d)
	}
	if len(out) == 0 {
		return nil, errors.New("mail_retry_backoff 不能为空")
	}
	return out, nil
}
