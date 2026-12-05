package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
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
	LogQueueSize       int           `mapstructure:"log_queue_size"`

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
	UploadPresignTTL     time.Duration `mapstructure:"upload_presign_ttl"`
	UploadPendingTTL     time.Duration `mapstructure:"upload_pending_ttl"`
	UploadFileURLTTL     time.Duration `mapstructure:"upload_file_url_ttl"`
	UploadRequestTimeout time.Duration `mapstructure:"upload_request_timeout"`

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
	v.SetDefault("log_queue_size", 1024)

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
		// 10s 是优雅关闭等待时间；15s 的 HTTP WriteTimeout 更宽松，10s 校验已覆盖。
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
	if cfg.LogQueueSize <= 0 {
		return nil, fmt.Errorf("log_queue_size 必须大于 0，当前 %d", cfg.LogQueueSize)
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

	// 文件上传：TTL 与超时范围。R2 字段的“部分缺失/全空”降级放到存储装配阶段，
	// 这里只校验数值，保证配置写错在连库前失败。
	if cfg.UploadPresignTTL < time.Minute || cfg.UploadPresignTTL > time.Hour {
		return nil, fmt.Errorf("upload_presign_ttl 必须在 1m-1h 之间，当前 %s", cfg.UploadPresignTTL)
	}
	if cfg.UploadPendingTTL < time.Hour || cfg.UploadPendingTTL > 7*24*time.Hour {
		return nil, fmt.Errorf("upload_pending_ttl 必须在 1h-7d 之间，当前 %s", cfg.UploadPendingTTL)
	}
	if cfg.UploadFileURLTTL < time.Minute || cfg.UploadFileURLTTL > time.Hour {
		return nil, fmt.Errorf("upload_file_url_ttl 必须在 1m-1h 之间，当前 %s", cfg.UploadFileURLTTL)
	}
	if cfg.UploadRequestTimeout < 5*time.Second || cfg.UploadRequestTimeout > 60*time.Second {
		return nil, fmt.Errorf("upload_request_timeout 必须在 5-60s 之间，当前 %s", cfg.UploadRequestTimeout)
	}

	// 四类上限必须为正，且按头像 ≤ 通用图片 ≤ 视频递增；
	// 文档可以落在中间，不参与这条顺序。
	if cfg.UploadAvatarMaxBytes <= 0 {
		return nil, fmt.Errorf("upload_avatar_max_bytes 必须大于 0，当前 %d", cfg.UploadAvatarMaxBytes)
	}
	if cfg.UploadImageMaxBytes <= 0 {
		return nil, fmt.Errorf("upload_image_max_bytes 必须大于 0，当前 %d", cfg.UploadImageMaxBytes)
	}
	if cfg.UploadVideoMaxBytes <= 0 {
		return nil, fmt.Errorf("upload_video_max_bytes 必须大于 0，当前 %d", cfg.UploadVideoMaxBytes)
	}
	if cfg.UploadDocumentMaxBytes <= 0 {
		return nil, fmt.Errorf("upload_document_max_bytes 必须大于 0，当前 %d", cfg.UploadDocumentMaxBytes)
	}
	if cfg.UploadAvatarMaxBytes > cfg.UploadImageMaxBytes {
		return nil, fmt.Errorf("upload_avatar_max_bytes 不能大于 upload_image_max_bytes，当前 %d > %d",
			cfg.UploadAvatarMaxBytes, cfg.UploadImageMaxBytes)
	}
	if cfg.UploadImageMaxBytes > cfg.UploadVideoMaxBytes {
		return nil, fmt.Errorf("upload_image_max_bytes 不能大于 upload_video_max_bytes，当前 %d > %d",
			cfg.UploadImageMaxBytes, cfg.UploadVideoMaxBytes)
	}

	if cfg.UploadAvatarMaxDimension <= 0 {
		return nil, fmt.Errorf("upload_avatar_max_dimension 必须大于 0，当前 %d", cfg.UploadAvatarMaxDimension)
	}
	if cfg.UploadImageMaxDimension <= 0 {
		return nil, fmt.Errorf("upload_image_max_dimension 必须大于 0，当前 %d", cfg.UploadImageMaxDimension)
	}
	if cfg.UploadAvatarMaxDimension > cfg.UploadImageMaxDimension {
		return nil, fmt.Errorf("upload_avatar_max_dimension 不能大于 upload_image_max_dimension，当前 %d > %d",
			cfg.UploadAvatarMaxDimension, cfg.UploadImageMaxDimension)
	}
	if cfg.UploadMaxPendingPerUser <= 0 {
		return nil, fmt.Errorf("upload_max_pending_per_user 必须大于 0，当前 %d", cfg.UploadMaxPendingPerUser)
	}
	if cfg.UploadUserQuotaBytes <= 0 {
		return nil, fmt.Errorf("upload_user_quota_bytes 必须大于 0，当前 %d", cfg.UploadUserQuotaBytes)
	}
	if cfg.UploadRateRPS <= 0 {
		return nil, fmt.Errorf("upload_rate_rps 必须大于 0，当前 %g", cfg.UploadRateRPS)
	}
	if cfg.UploadRateBurst <= 0 {
		return nil, fmt.Errorf("upload_rate_burst 必须大于 0，当前 %d", cfg.UploadRateBurst)
	}

	// 公开桶域名只用于拼头像 URL：必须 https，且末尾不能带 /，否则会拼出双斜杠。
	if cfg.R2PublicBaseURL != "" {
		if !strings.HasPrefix(cfg.R2PublicBaseURL, "https://") {
			return nil, fmt.Errorf("r2_public_base_url 必须以 https:// 开头，当前 %q", cfg.R2PublicBaseURL)
		}
		if strings.HasSuffix(cfg.R2PublicBaseURL, "/") {
			return nil, fmt.Errorf("r2_public_base_url 末尾不能带 /，当前 %q", cfg.R2PublicBaseURL)
		}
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
