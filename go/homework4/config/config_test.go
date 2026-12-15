package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	devJWTSecret  = "dev-secret-change-me-at-least-32-bytes"
	prodJWTSecret = "prod-secret-for-test-at-least-32-bytes"
)

// writeConfig 把 yaml 写进临时配置目录，文件名由环境决定。
func writeConfig(t *testing.T, dir, env, body string) {
	t.Helper()

	name := filepath.Join(dir, "config."+env+".yaml")
	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		t.Fatalf("写配置文件失败: %v", err)
	}
}

// loadWith 通过 CONFIG_ENV / CONFIG_DIR 驱动 Load，避免依赖仓库里的真实配置。
func loadWith(t *testing.T, configEnv, dir string) (*Config, error) {
	t.Helper()

	t.Setenv("CONFIG_ENV", configEnv)
	t.Setenv("CONFIG_DIR", dir)
	// CI 在 job 级设置了 DATABASE_URL，viper 会用它覆盖 yaml 里的空字符串；
	// 置空后 viper 视为未设置（AllowEmptyEnv 默认 false），空地址用例才测得准。
	t.Setenv("DATABASE_URL", "")
	return Load()
}

func TestLoadValidation(t *testing.T) {
	cases := []struct {
		name    string
		env     string
		body    string
		wantErr string // 空串表示期望成功；否则是错误信息里应出现的关键字
	}{
		{
			name: "合法 dev",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
`,
		},
		{
			name: "合法 test",
			env:  "test",
			body: `
port: 18080
database_url: "host=localhost port=5433 user=blog password=blog dbname=blog_test sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
`,
		},
		{
			name:    "非法环境名",
			env:     "prd",
			body:    `port: 8080`,
			wantErr: "env",
		},
		{
			name: "端口为 0",
			env:  "dev",
			body: `
port: 0
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
`,
			wantErr: "port",
		},
		{
			name: "端口超过 65535",
			env:  "dev",
			body: `
port: 65536
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
`,
			wantErr: "port",
		},
		{
			name: "数据库地址为空",
			env:  "dev",
			body: `
port: 8080
database_url: ""
jwt_secret: "` + devJWTSecret + `"
`,
			wantErr: "database_url",
		},
		{
			name: "数据库地址只有空白",
			env:  "dev",
			body: `
port: 8080
database_url: "    "
jwt_secret: "` + devJWTSecret + `"
`,
			wantErr: "database_url",
		},
		{
			name: "prod 使用默认开发密钥",
			env:  "prod",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
`,
			wantErr: "jwt_secret",
		},
		{
			name: "prod 密钥为空",
			env:  "prod",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: ""
`,
			wantErr: "jwt_secret",
		},
		{
			name: "连接池上限为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
db_max_open_conns: 0
`,
			wantErr: "db_max_open_conns",
		},
		{
			name: "空闲连接超过上限",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
db_max_open_conns: 5
db_max_idle_conns: 6
`,
			wantErr: "db_max_idle_conns",
		},
		{
			name: "空闲连接为负数",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
db_max_idle_conns: -1
`,
			wantErr: "db_max_idle_conns",
		},
		{
			name: "连接寿命为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
db_conn_max_lifetime: "0s"
`,
			wantErr: "db_conn_max_lifetime",
		},
		{
			name: "连接空闲超时为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
db_conn_max_idle_time: "0s"
`,
			wantErr: "db_conn_max_idle_time",
		},
		{
			name: "请求超时为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
request_timeout: "0s"
`,
			wantErr: "request_timeout",
		},
		{
			name: "请求超时等于关闭等待时间",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
request_timeout: "10s"
`,
			wantErr: "request_timeout",
		},
		{
			name: "浏览量 flush 周期为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
view_flush_interval: "0s"
`,
			wantErr: "view_flush_interval",
		},
		{
			name: "浏览量 flush 超时为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
view_flush_timeout: "0s"
`,
			wantErr: "view_flush_timeout",
		},
		{
			name: "flush 批量为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
view_flush_batch_size: 0
`,
			wantErr: "view_flush_batch_size",
		},
		{
			name: "点赞 flush 周期为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
like_flush_interval: "0s"
`,
			wantErr: "like_flush_interval",
		},
		{
			name: "点赞 flush 超时为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
like_flush_timeout: "0s"
`,
			wantErr: "like_flush_timeout",
		},
		{
			name: "点赞 flush 批量为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
like_flush_batch_size: 0
`,
			wantErr: "like_flush_batch_size",
		},
		{
			name: "日志队列容量为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
log_queue_size: 0
`,
			wantErr: "log_queue_size",
		},
		{
			name: "事件队列容量为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
event_queue_size: 0
`,
			wantErr: "event_queue_size",
		},
		{
			name: "事件队列 worker 数为负数",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
event_queue_workers: -1
`,
			wantErr: "event_queue_workers",
		},
		{
			name: "缓存 TTL 为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
cache_ttl_seconds: 0
`,
			wantErr: "cache_ttl_seconds",
		},
		{
			name: "Redis DB 为负数",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
redis_db: -1
`,
			wantErr: "redis_db",
		},
		{
			name: "限流 RPS 为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
rate_limit_rps: 0
`,
			wantErr: "rate_limit_rps",
		},
		{
			name: "限流桶容量为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
rate_limit_burst: 0
`,
			wantErr: "rate_limit_burst",
		},
		{
			name: "限流空闲回收时间为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
rate_limit_idle_seconds: 0
`,
			wantErr: "rate_limit_idle_seconds",
		},
		{
			name: "限流最大条目为 0",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
rate_limit_max_entries: 0
`,
			wantErr: "rate_limit_max_entries",
		},
		{
			name: "限流最大条目为负数",
			env:  "dev",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + devJWTSecret + `"
rate_limit_max_entries: -1
`,
			wantErr: "rate_limit_max_entries",
		},
		{
			name: "合法 prod",
			env:  "prod",
			body: `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "` + prodJWTSecret + `"
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, tc.env, tc.body)

			cfg, err := loadWith(t, tc.env, dir)

			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("期望加载成功，实际报错: %v", err)
				}
				if cfg.Env != tc.env {
					t.Fatalf("Env = %q，期望 %q", cfg.Env, tc.env)
				}
				return
			}

			if err == nil {
				t.Fatalf("期望报错包含 %q，实际加载成功: %+v", tc.wantErr, cfg)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoadMissingConfigFile(t *testing.T) {
	dir := t.TempDir() // 故意不放任何配置文件

	_, err := loadWith(t, "dev", dir)
	if err == nil {
		t.Fatal("配置文件不存在时应该报错")
	}
	if !strings.Contains(err.Error(), "config") {
		t.Fatalf("错误信息 = %q，期望提到 config", err.Error())
	}
}

// 连接池参数在 yaml 里缺省时应落到默认值，否则每次部署都要手写一遍。
func TestLoadPoolDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.DBMaxOpenConns != 25 {
		t.Fatalf("DBMaxOpenConns = %d，期望 25", cfg.DBMaxOpenConns)
	}
	if cfg.DBMaxIdleConns != 10 {
		t.Fatalf("DBMaxIdleConns = %d，期望 10", cfg.DBMaxIdleConns)
	}
	if cfg.DBConnMaxLifetime != 30*time.Minute {
		t.Fatalf("DBConnMaxLifetime = %s，期望 30m", cfg.DBConnMaxLifetime)
	}
	if cfg.DBConnMaxIdleTime != 10*time.Minute {
		t.Fatalf("DBConnMaxIdleTime = %s，期望 10m", cfg.DBConnMaxIdleTime)
	}
}

// 环境变量要能覆盖默认值，且 "30m" 这种时长字符串能被解析。
func TestLoadPoolEnvOverride(t *testing.T) {
	t.Setenv("DB_MAX_OPEN_CONNS", "7")
	t.Setenv("DB_MAX_IDLE_CONNS", "3")
	t.Setenv("DB_CONN_MAX_LIFETIME", "45s")
	t.Setenv("DB_CONN_MAX_IDLE_TIME", "90s")

	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.DBMaxOpenConns != 7 {
		t.Fatalf("DBMaxOpenConns = %d，期望 7", cfg.DBMaxOpenConns)
	}
	if cfg.DBMaxIdleConns != 3 {
		t.Fatalf("DBMaxIdleConns = %d，期望 3", cfg.DBMaxIdleConns)
	}
	if cfg.DBConnMaxLifetime != 45*time.Second {
		t.Fatalf("DBConnMaxLifetime = %s，期望 45s", cfg.DBConnMaxLifetime)
	}
	if cfg.DBConnMaxIdleTime != 90*time.Second {
		t.Fatalf("DBConnMaxIdleTime = %s，期望 90s", cfg.DBConnMaxIdleTime)
	}
}

// 请求超时与后台批处理参数缺省时也要有默认值。
func TestLoadTaskDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.RequestTimeout != 3*time.Second {
		t.Fatalf("RequestTimeout = %s，期望 3s", cfg.RequestTimeout)
	}
	if cfg.ViewFlushInterval != 5*time.Second {
		t.Fatalf("ViewFlushInterval = %s，期望 5s", cfg.ViewFlushInterval)
	}
	if cfg.ViewFlushTimeout != 2*time.Second {
		t.Fatalf("ViewFlushTimeout = %s，期望 2s", cfg.ViewFlushTimeout)
	}
	if cfg.ViewFlushBatchSize != 500 {
		t.Fatalf("ViewFlushBatchSize = %d，期望 500", cfg.ViewFlushBatchSize)
	}
	if cfg.LikeFlushInterval != 5*time.Second {
		t.Fatalf("LikeFlushInterval = %s，期望 5s", cfg.LikeFlushInterval)
	}
	if cfg.LikeFlushTimeout != 2*time.Second {
		t.Fatalf("LikeFlushTimeout = %s，期望 2s", cfg.LikeFlushTimeout)
	}
	if cfg.LikeFlushBatchSize != 500 {
		t.Fatalf("LikeFlushBatchSize = %d，期望 500", cfg.LikeFlushBatchSize)
	}
	if cfg.LogQueueSize != 1024 {
		t.Fatalf("LogQueueSize = %d，期望 1024", cfg.LogQueueSize)
	}
	if cfg.EventQueueSize != 256 {
		t.Fatalf("EventQueueSize = %d，期望 256", cfg.EventQueueSize)
	}
	if cfg.EventQueueWorkers != 4 {
		t.Fatalf("EventQueueWorkers = %d，期望 4", cfg.EventQueueWorkers)
	}
}

// 五个新参数都要能被环境变量覆盖。
func TestLoadTaskEnvOverride(t *testing.T) {
	t.Setenv("REQUEST_TIMEOUT", "2s")
	t.Setenv("VIEW_FLUSH_INTERVAL", "7s")
	t.Setenv("VIEW_FLUSH_TIMEOUT", "1500ms")
	t.Setenv("VIEW_FLUSH_BATCH_SIZE", "20")
	t.Setenv("LIKE_FLUSH_INTERVAL", "6s")
	t.Setenv("LIKE_FLUSH_TIMEOUT", "1800ms")
	t.Setenv("LIKE_FLUSH_BATCH_SIZE", "30")
	t.Setenv("LOG_QUEUE_SIZE", "8")
	t.Setenv("EVENT_QUEUE_SIZE", "32")
	t.Setenv("EVENT_QUEUE_WORKERS", "2")

	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.RequestTimeout != 2*time.Second {
		t.Fatalf("RequestTimeout = %s，期望 2s", cfg.RequestTimeout)
	}
	if cfg.ViewFlushInterval != 7*time.Second {
		t.Fatalf("ViewFlushInterval = %s，期望 7s", cfg.ViewFlushInterval)
	}
	if cfg.ViewFlushTimeout != 1500*time.Millisecond {
		t.Fatalf("ViewFlushTimeout = %s，期望 1500ms", cfg.ViewFlushTimeout)
	}
	if cfg.ViewFlushBatchSize != 20 {
		t.Fatalf("ViewFlushBatchSize = %d，期望 20", cfg.ViewFlushBatchSize)
	}
	if cfg.LikeFlushInterval != 6*time.Second {
		t.Fatalf("LikeFlushInterval = %s，期望 6s", cfg.LikeFlushInterval)
	}
	if cfg.LikeFlushTimeout != 1800*time.Millisecond {
		t.Fatalf("LikeFlushTimeout = %s，期望 1800ms", cfg.LikeFlushTimeout)
	}
	if cfg.LikeFlushBatchSize != 30 {
		t.Fatalf("LikeFlushBatchSize = %d，期望 30", cfg.LikeFlushBatchSize)
	}
	if cfg.LogQueueSize != 8 {
		t.Fatalf("LogQueueSize = %d，期望 8", cfg.LogQueueSize)
	}
	if cfg.EventQueueSize != 32 {
		t.Fatalf("EventQueueSize = %d，期望 32", cfg.EventQueueSize)
	}
	if cfg.EventQueueWorkers != 2 {
		t.Fatalf("EventQueueWorkers = %d，期望 2", cfg.EventQueueWorkers)
	}
}

// 缓存未配置时：地址为空（禁用），TTL 落到默认 60s，DB 编号 0。
func TestLoadCacheDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.RedisAddr != "" {
		t.Fatalf("RedisAddr = %q，期望空（禁用缓存）", cfg.RedisAddr)
	}
	if cfg.RedisPassword != "" {
		t.Fatalf("RedisPassword = %q，期望空", cfg.RedisPassword)
	}
	if cfg.RedisDB != 0 {
		t.Fatalf("RedisDB = %d，期望 0", cfg.RedisDB)
	}
	if cfg.CacheTTLSeconds != 60 {
		t.Fatalf("CacheTTLSeconds = %d，期望 60", cfg.CacheTTLSeconds)
	}
}

// 四个缓存参数都要能被环境变量覆盖。
func TestLoadCacheEnvOverride(t *testing.T) {
	t.Setenv("REDIS_ADDR", "redis.internal:6379")
	t.Setenv("REDIS_PASSWORD", "secret")
	t.Setenv("REDIS_DB", "3")
	t.Setenv("CACHE_TTL_SECONDS", "120")

	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.RedisAddr != "redis.internal:6379" {
		t.Fatalf("RedisAddr = %q", cfg.RedisAddr)
	}
	if cfg.RedisPassword != "secret" {
		t.Fatalf("RedisPassword = %q", cfg.RedisPassword)
	}
	if cfg.RedisDB != 3 {
		t.Fatalf("RedisDB = %d，期望 3", cfg.RedisDB)
	}
	if cfg.CacheTTLSeconds != 120 {
		t.Fatalf("CacheTTLSeconds = %d，期望 120", cfg.CacheTTLSeconds)
	}
}

// 五个限流参数缺省时落到默认值：开启、每秒 5 个、突发 10、空闲 5 分钟、最多 10000 条。
func TestLoadRateLimitDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if !cfg.RateLimitEnabled {
		t.Fatal("RateLimitEnabled = false，期望默认开启")
	}
	if cfg.RateLimitRPS != 5 {
		t.Fatalf("RateLimitRPS = %g，期望 5", cfg.RateLimitRPS)
	}
	if cfg.RateLimitBurst != 10 {
		t.Fatalf("RateLimitBurst = %d，期望 10", cfg.RateLimitBurst)
	}
	if cfg.RateLimitIdleSeconds != 300 {
		t.Fatalf("RateLimitIdleSeconds = %d，期望 300", cfg.RateLimitIdleSeconds)
	}
	if cfg.RateLimitMaxEntries != 10000 {
		t.Fatalf("RateLimitMaxEntries = %d，期望 10000", cfg.RateLimitMaxEntries)
	}
}

// 上传配置缺省值：开关开启、R2 留空、TTL/上限按规划默认。
func TestLoadUploadDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if !cfg.UploadEnabled {
		t.Fatal("UploadEnabled = false，期望默认开启")
	}
	if cfg.R2Region != "auto" {
		t.Fatalf("R2Region = %q，期望 auto", cfg.R2Region)
	}
	if cfg.R2AccessKeyID != "" || cfg.R2SecretAccessKey != "" {
		t.Fatal("R2 凭据默认应为空，只从环境变量注入")
	}
	if cfg.UploadPresignTTL != 15*time.Minute {
		t.Fatalf("UploadPresignTTL = %s，期望 15m", cfg.UploadPresignTTL)
	}
	if cfg.UploadPresignTTLVideo != time.Hour {
		t.Fatalf("UploadPresignTTLVideo = %s，期望 1h", cfg.UploadPresignTTLVideo)
	}
	if cfg.UploadPendingTTL != 24*time.Hour {
		t.Fatalf("UploadPendingTTL = %s，期望 24h", cfg.UploadPendingTTL)
	}
	if cfg.UploadFileURLTTL != 15*time.Minute {
		t.Fatalf("UploadFileURLTTL = %s，期望 15m", cfg.UploadFileURLTTL)
	}
	if cfg.UploadRequestTimeout != 30*time.Second {
		t.Fatalf("UploadRequestTimeout = %s，期望 30s", cfg.UploadRequestTimeout)
	}
	if cfg.UploadAvatarMaxBytes != 2*1024*1024 {
		t.Fatalf("UploadAvatarMaxBytes = %d，期望 2 MiB", cfg.UploadAvatarMaxBytes)
	}
	if cfg.UploadImageMaxBytes != 10*1024*1024 {
		t.Fatalf("UploadImageMaxBytes = %d，期望 10 MiB", cfg.UploadImageMaxBytes)
	}
	if cfg.UploadVideoMaxBytes != 100*1024*1024 {
		t.Fatalf("UploadVideoMaxBytes = %d，期望 100 MiB", cfg.UploadVideoMaxBytes)
	}
	if cfg.UploadDocumentMaxBytes != 25*1024*1024 {
		t.Fatalf("UploadDocumentMaxBytes = %d，期望 25 MiB", cfg.UploadDocumentMaxBytes)
	}
	if cfg.UploadAvatarMaxDimension != 1024 || cfg.UploadImageMaxDimension != 8192 {
		t.Fatalf("图片尺寸上限 = %d/%d，期望 1024/8192",
			cfg.UploadAvatarMaxDimension, cfg.UploadImageMaxDimension)
	}
	if cfg.UploadMaxPendingPerUser != 20 {
		t.Fatalf("UploadMaxPendingPerUser = %d，期望 20", cfg.UploadMaxPendingPerUser)
	}
	if cfg.UploadUserQuotaBytes != 1024*1024*1024 {
		t.Fatalf("UploadUserQuotaBytes = %d，期望 1 GiB", cfg.UploadUserQuotaBytes)
	}
	if cfg.UploadRateRPS != 1 || cfg.UploadRateBurst != 10 {
		t.Fatalf("上传限流 = %g/%d，期望 1/10", cfg.UploadRateRPS, cfg.UploadRateBurst)
	}
}

// 上传配置都要能被环境变量覆盖，包括 R2 凭据与布尔开关。
func TestLoadUploadEnvOverride(t *testing.T) {
	t.Setenv("UPLOAD_ENABLED", "false")
	t.Setenv("R2_ACCOUNT_ID", "acc")
	t.Setenv("R2_ENDPOINT", "https://acc.r2.cloudflarestorage.com")
	t.Setenv("R2_REGION", "auto")
	t.Setenv("R2_ACCESS_KEY_ID", "key")
	t.Setenv("R2_SECRET_ACCESS_KEY", "secret")
	t.Setenv("R2_PRIVATE_BUCKET", "blog-private")
	t.Setenv("R2_PUBLIC_BUCKET", "blog-public")
	t.Setenv("R2_PUBLIC_BASE_URL", "https://cdn.example.com")
	t.Setenv("UPLOAD_PRESIGN_TTL", "10m")
	t.Setenv("UPLOAD_PRESIGN_TTL_VIDEO", "45m")
	t.Setenv("UPLOAD_PENDING_TTL", "2h")
	t.Setenv("UPLOAD_FILE_URL_TTL", "5m")
	t.Setenv("UPLOAD_REQUEST_TIMEOUT", "20s")
	t.Setenv("UPLOAD_AVATAR_MAX_BYTES", "1048576")
	t.Setenv("UPLOAD_IMAGE_MAX_BYTES", "5242880")
	t.Setenv("UPLOAD_VIDEO_MAX_BYTES", "52428800")
	t.Setenv("UPLOAD_DOCUMENT_MAX_BYTES", "10485760")
	t.Setenv("UPLOAD_AVATAR_MAX_DIMENSION", "512")
	t.Setenv("UPLOAD_IMAGE_MAX_DIMENSION", "4096")
	t.Setenv("UPLOAD_MAX_PENDING_PER_USER", "5")
	t.Setenv("UPLOAD_USER_QUOTA_BYTES", "536870912")
	t.Setenv("UPLOAD_RATE_RPS", "2")
	t.Setenv("UPLOAD_RATE_BURST", "4")

	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.UploadEnabled {
		t.Fatal("UploadEnabled = true，期望被环境变量覆盖为 false")
	}
	if cfg.R2AccessKeyID != "key" || cfg.R2SecretAccessKey != "secret" {
		t.Fatalf("R2 凭据 = %q/%q，期望被环境变量覆盖", cfg.R2AccessKeyID, cfg.R2SecretAccessKey)
	}
	if cfg.R2PrivateBucket != "blog-private" || cfg.R2PublicBucket != "blog-public" {
		t.Fatalf("R2 桶名 = %q/%q", cfg.R2PrivateBucket, cfg.R2PublicBucket)
	}
	if cfg.R2PublicBaseURL != "https://cdn.example.com" {
		t.Fatalf("R2PublicBaseURL = %q", cfg.R2PublicBaseURL)
	}
	if cfg.UploadPresignTTL != 10*time.Minute || cfg.UploadPendingTTL != 2*time.Hour {
		t.Fatalf("TTL = %s/%s，期望 10m/2h", cfg.UploadPresignTTL, cfg.UploadPendingTTL)
	}
	if cfg.UploadPresignTTLVideo != 45*time.Minute {
		t.Fatalf("UploadPresignTTLVideo = %s，期望 45m", cfg.UploadPresignTTLVideo)
	}
	if cfg.UploadFileURLTTL != 5*time.Minute || cfg.UploadRequestTimeout != 20*time.Second {
		t.Fatalf("URL TTL/请求超时 = %s/%s，期望 5m/20s",
			cfg.UploadFileURLTTL, cfg.UploadRequestTimeout)
	}
	if cfg.UploadAvatarMaxBytes != 1024*1024 || cfg.UploadImageMaxBytes != 5*1024*1024 {
		t.Fatalf("图片上限 = %d/%d", cfg.UploadAvatarMaxBytes, cfg.UploadImageMaxBytes)
	}
	if cfg.UploadVideoMaxBytes != 50*1024*1024 || cfg.UploadDocumentMaxBytes != 10*1024*1024 {
		t.Fatalf("视频/文档上限 = %d/%d", cfg.UploadVideoMaxBytes, cfg.UploadDocumentMaxBytes)
	}
	if cfg.UploadAvatarMaxDimension != 512 || cfg.UploadImageMaxDimension != 4096 {
		t.Fatalf("尺寸上限 = %d/%d", cfg.UploadAvatarMaxDimension, cfg.UploadImageMaxDimension)
	}
	if cfg.UploadMaxPendingPerUser != 5 || cfg.UploadUserQuotaBytes != 512*1024*1024 {
		t.Fatalf("pending/配额 = %d/%d", cfg.UploadMaxPendingPerUser, cfg.UploadUserQuotaBytes)
	}
	if cfg.UploadRateRPS != 2 || cfg.UploadRateBurst != 4 {
		t.Fatalf("上传限流 = %g/%d，期望 2/4", cfg.UploadRateRPS, cfg.UploadRateBurst)
	}
}

// 上传配置写错时在启动阶段失败，而不是等到第一次 presign。
func TestLoadUploadValidation(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"presign TTL 太短", `upload_presign_ttl: "30s"`, "upload_presign_ttl"},
		{"presign TTL 太长", `upload_presign_ttl: "2h"`, "upload_presign_ttl"},
		{"视频 presign TTL 太短", `upload_presign_ttl_video: "30s"`, "upload_presign_ttl_video"},
		{"视频 presign TTL 太长", `upload_presign_ttl_video: "2h"`, "upload_presign_ttl_video"},
		{"pending TTL 太短", `upload_pending_ttl: "30m"`, "upload_pending_ttl"},
		{"pending TTL 太长", `upload_pending_ttl: "8d"`, "upload_pending_ttl"},
		{"文件 URL TTL 太短", `upload_file_url_ttl: "30s"`, "upload_file_url_ttl"},
		{"上传请求超时太短", `upload_request_timeout: "4s"`, "upload_request_timeout"},
		{"上传请求超时太长", `upload_request_timeout: "61s"`, "upload_request_timeout"},
		{"上传请求超时加余量后超过关闭等待", `upload_request_timeout: "31s"`, "upload_request_timeout"},
		{"上传请求超时加余量后超过 WriteTimeout", `upload_request_timeout: "45s"`, "upload_request_timeout"},
		{"头像上限超过图片", `
upload_avatar_max_bytes: 2097152
upload_image_max_bytes: 1048576`, "upload_avatar_max_bytes"},
		{"图片上限超过视频", `
upload_image_max_bytes: 10485760
upload_video_max_bytes: 5242880`, "upload_image_max_bytes"},
		{"头像尺寸超过图片", `
upload_avatar_max_dimension: 2048
upload_image_max_dimension: 1024`, "upload_avatar_max_dimension"},
		{"未完成上传上限为 0", `upload_max_pending_per_user: 0`, "upload_max_pending_per_user"},
		{"用户配额为 0", `upload_user_quota_bytes: 0`, "upload_user_quota_bytes"},
		{"上传限流 RPS 为 0", `upload_rate_rps: 0`, "upload_rate_rps"},
		{"上传限流桶为 0", `upload_rate_burst: 0`, "upload_rate_burst"},
		{"公开桶域名非 https", `r2_public_base_url: "http://cdn.example.com"`, "r2_public_base_url"},
		{"公开桶域名带尾斜杠", `r2_public_base_url: "https://cdn.example.com/"`, "r2_public_base_url"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`+tc.body)

			_, err := loadWith(t, "dev", dir)
			if err == nil {
				t.Fatalf("期望报错包含 %q，实际加载成功", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), tc.wantErr)
			}
		})
	}
}

// 多个字段同时写错时一次报全，不用改一个重启一次。
func TestLoadUploadReportsAllErrors(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
upload_presign_ttl: "2h"
upload_rate_burst: 0
r2_public_base_url: "http://cdn.example.com"
`)

	_, err := loadWith(t, "dev", dir)
	if err == nil {
		t.Fatal("期望加载失败，实际成功")
	}
	for _, want := range []string{"upload_presign_ttl", "upload_rate_burst", "r2_public_base_url"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), want)
		}
	}
}

// 五个限流参数都要能被环境变量覆盖，包括布尔开关。
func TestLoadRateLimitEnvOverride(t *testing.T) {
	t.Setenv("RATE_LIMIT_ENABLED", "false")
	t.Setenv("RATE_LIMIT_RPS", "2.5")
	t.Setenv("RATE_LIMIT_BURST", "20")
	t.Setenv("RATE_LIMIT_IDLE_SECONDS", "60")
	t.Setenv("RATE_LIMIT_MAX_ENTRIES", "500")

	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.RateLimitEnabled {
		t.Fatal("RateLimitEnabled = true，期望被环境变量覆盖为 false")
	}
	if cfg.RateLimitRPS != 2.5 {
		t.Fatalf("RateLimitRPS = %g，期望 2.5", cfg.RateLimitRPS)
	}
	if cfg.RateLimitBurst != 20 {
		t.Fatalf("RateLimitBurst = %d，期望 20", cfg.RateLimitBurst)
	}
	if cfg.RateLimitIdleSeconds != 60 {
		t.Fatalf("RateLimitIdleSeconds = %d，期望 60", cfg.RateLimitIdleSeconds)
	}
	if cfg.RateLimitMaxEntries != 500 {
		t.Fatalf("RateLimitMaxEntries = %d，期望 500", cfg.RateLimitMaxEntries)
	}
}

// 转码/Kafka 配置的默认值与 design.md「Kafka / HLS 配置」表一致。
func TestLoadTranscodeDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}

	if cfg.KafkaBrokers != "localhost:9092" {
		t.Fatalf("KafkaBrokers = %q，期望 localhost:9092", cfg.KafkaBrokers)
	}
	if cfg.KafkaOutboxPollInterval != time.Second || cfg.KafkaOutboxBatch != 100 {
		t.Fatalf("outbox 轮询 = %s/%d，期望 1s/100",
			cfg.KafkaOutboxPollInterval, cfg.KafkaOutboxBatch)
	}
	if cfg.KafkaTranscodeTopic != "video.transcode.jobs" || cfg.KafkaTranscodeDLQTopic != "video.transcode.dlq" {
		t.Fatalf("topic = %q/%q", cfg.KafkaTranscodeTopic, cfg.KafkaTranscodeDLQTopic)
	}
	if cfg.TranscodeStaleLock != 35*time.Minute || cfg.TranscodeSegmentURLTTL != 6*time.Hour {
		t.Fatalf("stale lock/segment TTL = %s/%s，期望 35m/6h",
			cfg.TranscodeStaleLock, cfg.TranscodeSegmentURLTTL)
	}
	if !cfg.TranscodeEnabled {
		t.Fatal("TranscodeEnabled = false，期望默认开启")
	}
	if cfg.KafkaConsumerGroup != "transcode-workers" {
		t.Fatalf("KafkaConsumerGroup = %q，期望 transcode-workers", cfg.KafkaConsumerGroup)
	}
	if cfg.KafkaMaxPollInterval != 40*time.Minute {
		t.Fatalf("KafkaMaxPollInterval = %s，期望 40m", cfg.KafkaMaxPollInterval)
	}
	if cfg.TranscodeWorkers != 2 || cfg.TranscodeMaxAttempts != 3 {
		t.Fatalf("workers/attempts = %d/%d，期望 2/3", cfg.TranscodeWorkers, cfg.TranscodeMaxAttempts)
	}
	if cfg.TranscodeJobTimeout != 30*time.Minute || cfg.TranscodeShutdownTimeout != 30*time.Second {
		t.Fatalf("job/shutdown 超时 = %s/%s，期望 30m/30s",
			cfg.TranscodeJobTimeout, cfg.TranscodeShutdownTimeout)
	}
	if cfg.TranscodeFFmpegPath != "ffmpeg" || cfg.TranscodeFFprobePath != "ffprobe" {
		t.Fatalf("ffmpeg/ffprobe = %q/%q", cfg.TranscodeFFmpegPath, cfg.TranscodeFFprobePath)
	}
	if cfg.TranscodeMaxDuration != 2*time.Hour {
		t.Fatalf("TranscodeMaxDuration = %s，期望 2h", cfg.TranscodeMaxDuration)
	}
	if cfg.TranscodeSegmentSeconds != 6 || cfg.TranscodeMaxHeight != 720 || cfg.TranscodeFFmpegThreads != 2 {
		t.Fatalf("segment/height/threads = %d/%d/%d，期望 6/720/2",
			cfg.TranscodeSegmentSeconds, cfg.TranscodeMaxHeight, cfg.TranscodeFFmpegThreads)
	}
	if cfg.TranscodeRetryBackoff != "1m,5m,15m" {
		t.Fatalf("TranscodeRetryBackoff = %q，期望 1m,5m,15m", cfg.TranscodeRetryBackoff)
	}
}

// 转码/Kafka 配置都要能被环境变量覆盖。
func TestLoadTranscodeEnvOverride(t *testing.T) {
	t.Setenv("KAFKA_BROKERS", "kafka:9092,kafka2:9092")
	t.Setenv("KAFKA_OUTBOX_POLL_INTERVAL", "2s")
	t.Setenv("KAFKA_OUTBOX_BATCH", "50")
	t.Setenv("KAFKA_TRANSCODE_TOPIC", "test.jobs")
	t.Setenv("KAFKA_TRANSCODE_DLQ_TOPIC", "test.dlq")
	t.Setenv("TRANSCODE_STALE_LOCK", "25m")
	t.Setenv("TRANSCODE_SEGMENT_URL_TTL", "2h")
	t.Setenv("TRANSCODE_ENABLED", "false")
	t.Setenv("KAFKA_CONSUMER_GROUP", "test-workers")
	t.Setenv("KAFKA_MAX_POLL_INTERVAL", "50m")
	t.Setenv("TRANSCODE_WORKERS", "4")
	t.Setenv("TRANSCODE_MAX_ATTEMPTS", "5")
	t.Setenv("TRANSCODE_JOB_TIMEOUT", "20m")
	t.Setenv("TRANSCODE_SHUTDOWN_TIMEOUT", "45s")
	t.Setenv("TRANSCODE_FFMPEG_PATH", "/opt/ffmpeg")
	t.Setenv("TRANSCODE_FFPROBE_PATH", "/opt/ffprobe")
	t.Setenv("TRANSCODE_MAX_DURATION", "1h")
	t.Setenv("TRANSCODE_SEGMENT_SECONDS", "8")
	t.Setenv("TRANSCODE_MAX_HEIGHT", "480")
	t.Setenv("TRANSCODE_FFMPEG_THREADS", "4")
	t.Setenv("TRANSCODE_RETRY_BACKOFF", "30s,2m")

	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}

	if cfg.KafkaBrokers != "kafka:9092,kafka2:9092" {
		t.Fatalf("KafkaBrokers = %q", cfg.KafkaBrokers)
	}
	if cfg.KafkaOutboxPollInterval != 2*time.Second || cfg.KafkaOutboxBatch != 50 {
		t.Fatalf("outbox 轮询 = %s/%d，期望 2s/50", cfg.KafkaOutboxPollInterval, cfg.KafkaOutboxBatch)
	}
	if cfg.KafkaTranscodeTopic != "test.jobs" || cfg.KafkaTranscodeDLQTopic != "test.dlq" {
		t.Fatalf("topic = %q/%q", cfg.KafkaTranscodeTopic, cfg.KafkaTranscodeDLQTopic)
	}
	if cfg.TranscodeStaleLock != 25*time.Minute || cfg.TranscodeSegmentURLTTL != 2*time.Hour {
		t.Fatalf("stale lock/segment TTL = %s/%s，期望 25m/2h",
			cfg.TranscodeStaleLock, cfg.TranscodeSegmentURLTTL)
	}
	if cfg.TranscodeEnabled {
		t.Fatal("TranscodeEnabled = true，期望被环境变量覆盖为 false")
	}
	if cfg.KafkaConsumerGroup != "test-workers" || cfg.KafkaMaxPollInterval != 50*time.Minute {
		t.Fatalf("group/max poll = %q/%s", cfg.KafkaConsumerGroup, cfg.KafkaMaxPollInterval)
	}
	if cfg.TranscodeWorkers != 4 || cfg.TranscodeMaxAttempts != 5 {
		t.Fatalf("workers/attempts = %d/%d，期望 4/5", cfg.TranscodeWorkers, cfg.TranscodeMaxAttempts)
	}
	if cfg.TranscodeJobTimeout != 20*time.Minute || cfg.TranscodeShutdownTimeout != 45*time.Second {
		t.Fatalf("job/shutdown 超时 = %s/%s，期望 20m/45s",
			cfg.TranscodeJobTimeout, cfg.TranscodeShutdownTimeout)
	}
	if cfg.TranscodeFFmpegPath != "/opt/ffmpeg" || cfg.TranscodeFFprobePath != "/opt/ffprobe" {
		t.Fatalf("ffmpeg/ffprobe = %q/%q", cfg.TranscodeFFmpegPath, cfg.TranscodeFFprobePath)
	}
	if cfg.TranscodeMaxDuration != time.Hour {
		t.Fatalf("TranscodeMaxDuration = %s，期望 1h", cfg.TranscodeMaxDuration)
	}
	if cfg.TranscodeSegmentSeconds != 8 || cfg.TranscodeMaxHeight != 480 || cfg.TranscodeFFmpegThreads != 4 {
		t.Fatalf("segment/height/threads = %d/%d/%d，期望 8/480/4",
			cfg.TranscodeSegmentSeconds, cfg.TranscodeMaxHeight, cfg.TranscodeFFmpegThreads)
	}
	if cfg.TranscodeRetryBackoff != "30s,2m" {
		t.Fatalf("TranscodeRetryBackoff = %q，期望 30s,2m", cfg.TranscodeRetryBackoff)
	}
}

// 转码/Kafka 配置越界或交叉关系不成立时，启动阶段一次报全。
func TestLoadTranscodeValidation(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"worker 数太少", `transcode_workers: 0`, "transcode_workers"},
		{"worker 数太多", `transcode_workers: 9`, "transcode_workers"},
		{"重试次数为 0", `transcode_max_attempts: 0`, "transcode_max_attempts"},
		{"重试次数太多", `transcode_max_attempts: 11`, "transcode_max_attempts"},
		{"任务超时太短", `transcode_job_timeout: "30s"`, "transcode_job_timeout"},
		{"任务超时太长", `transcode_job_timeout: "2h"`, "transcode_job_timeout"},
		{"停机宽限太短", `transcode_shutdown_timeout: "1s"`, "transcode_shutdown_timeout"},
		{"停机宽限太长", `transcode_shutdown_timeout: "2m"`, "transcode_shutdown_timeout"},
		{"最长时长太短", `transcode_max_duration: "30s"`, "transcode_max_duration"},
		{"最长时长太长", `transcode_max_duration: "7h"`, "transcode_max_duration"},
		{"切片 URL TTL 太短", `transcode_segment_url_ttl: "1m"`, "transcode_segment_url_ttl"},
		{"切片 URL TTL 太长", `transcode_segment_url_ttl: "7h"`, "transcode_segment_url_ttl"},
		{"切片时长为 1", `transcode_segment_seconds: 1`, "transcode_segment_seconds"},
		{"切片时长为 11", `transcode_segment_seconds: 11`, "transcode_segment_seconds"},
		{"高度太低", `transcode_max_height: 100`, "transcode_max_height"},
		{"高度太高", `transcode_max_height: 4000`, "transcode_max_height"},
		{"线程数为 0", `transcode_ffmpeg_threads: 0`, "transcode_ffmpeg_threads"},
		{"线程数太多", `transcode_ffmpeg_threads: 9`, "transcode_ffmpeg_threads"},
		{"poll 间隔不大于任务超时", `kafka_max_poll_interval: "10m"`, "kafka_max_poll_interval"},
		{"ffmpeg 路径为空", `transcode_ffmpeg_path: ""`, "transcode_ffmpeg_path"},
		{"ffprobe 路径为空", `transcode_ffprobe_path: ""`, "transcode_ffprobe_path"},
		{"consumer group 为空", `kafka_consumer_group: ""`, "kafka_consumer_group"},
		{"重试退避为 0", `transcode_retry_backoff: "0s"`, "transcode_retry_backoff"},
		{"stale lock 小于 1m", `transcode_stale_lock: "30s"`, "transcode_stale_lock"},
		{"stale lock 不大于任务超时", `transcode_stale_lock: "30m"`, "transcode_stale_lock"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`+tc.body)

			_, err := loadWith(t, "dev", dir)
			if err == nil {
				t.Fatalf("期望报错包含 %q，实际加载成功", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoadMailDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}

	if !cfg.MailEnabled {
		t.Fatal("MailEnabled = false，期望默认开启")
	}
	if cfg.KafkaMailTopic != "notification.email" || cfg.KafkaMailDLQTopic != "notification.email.dlq" {
		t.Fatalf("mail topic = %q/%q", cfg.KafkaMailTopic, cfg.KafkaMailDLQTopic)
	}
	if cfg.KafkaMailConsumerGroup != "mail-workers" {
		t.Fatalf("mail consumer group = %q", cfg.KafkaMailConsumerGroup)
	}
	if cfg.MailWorkers != 2 || cfg.MailMaxAttempts != 4 {
		t.Fatalf("mail workers/attempts = %d/%d，期望 2/4", cfg.MailWorkers, cfg.MailMaxAttempts)
	}
	if cfg.MailRetryBackoff != "1m,5m,15m" {
		t.Fatalf("mail backoff = %q", cfg.MailRetryBackoff)
	}
	if cfg.MailSendTimeout != 10*time.Second || cfg.MailStaleLock != 2*time.Minute {
		t.Fatalf("send/stale = %s/%s，期望 10s/2m", cfg.MailSendTimeout, cfg.MailStaleLock)
	}
	if cfg.MailShutdownTimeout != 15*time.Second || cfg.MailRetention != 720*time.Hour {
		t.Fatalf("shutdown/retention = %s/%s，期望 15s/720h",
			cfg.MailShutdownTimeout, cfg.MailRetention)
	}
	if cfg.MailVerifyBaseURL != "http://localhost:8080" {
		t.Fatalf("mail verify base url = %q，期望 http://localhost:8080", cfg.MailVerifyBaseURL)
	}
	if cfg.SMTPHost != "localhost" || cfg.SMTPPort != 1025 {
		t.Fatalf("smtp address = %s:%d，期望 localhost:1025", cfg.SMTPHost, cfg.SMTPPort)
	}
	if cfg.SMTPFrom != "no-reply@blog.local" || cfg.SMTPFromName != "博客" {
		t.Fatalf("smtp from = %q/%q", cfg.SMTPFrom, cfg.SMTPFromName)
	}
	if cfg.SMTPTLSMode != "none" {
		t.Fatalf("smtp tls mode = %q，期望 none", cfg.SMTPTLSMode)
	}
}

func TestLoadMailEnvOverride(t *testing.T) {
	t.Setenv("MAIL_ENABLED", "false")
	t.Setenv("KAFKA_MAIL_TOPIC", "test.mail")
	t.Setenv("KAFKA_MAIL_DLQ_TOPIC", "test.mail.dlq")
	t.Setenv("KAFKA_MAIL_CONSUMER_GROUP", "test-mail-workers")
	t.Setenv("MAIL_WORKERS", "3")
	t.Setenv("MAIL_MAX_ATTEMPTS", "5")
	t.Setenv("MAIL_RETRY_BACKOFF", "2m,10m")
	t.Setenv("MAIL_SEND_TIMEOUT", "5s")
	t.Setenv("MAIL_STALE_LOCK", "5m")
	t.Setenv("MAIL_SHUTDOWN_TIMEOUT", "20s")
	t.Setenv("MAIL_RETENTION", "48h")
	t.Setenv("MAIL_VERIFY_BASE_URL", "https://blog.example.com")
	t.Setenv("SMTP_HOST", "mailpit")
	t.Setenv("SMTP_PORT", "2525")
	t.Setenv("SMTP_USERNAME", "user")
	t.Setenv("SMTP_PASSWORD", "secret")
	t.Setenv("SMTP_FROM", "noreply@example.com")
	t.Setenv("SMTP_FROM_NAME", "Test Blog")
	t.Setenv("SMTP_TLS_MODE", "starttls")

	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}

	if cfg.MailEnabled {
		t.Fatal("MailEnabled = true，期望被环境变量覆盖为 false")
	}
	if cfg.KafkaMailTopic != "test.mail" || cfg.KafkaMailDLQTopic != "test.mail.dlq" {
		t.Fatalf("mail topic = %q/%q", cfg.KafkaMailTopic, cfg.KafkaMailDLQTopic)
	}
	if cfg.KafkaMailConsumerGroup != "test-mail-workers" {
		t.Fatalf("mail consumer group = %q", cfg.KafkaMailConsumerGroup)
	}
	if cfg.MailWorkers != 3 || cfg.MailMaxAttempts != 5 {
		t.Fatalf("mail workers/attempts = %d/%d，期望 3/5", cfg.MailWorkers, cfg.MailMaxAttempts)
	}
	if cfg.MailRetryBackoff != "2m,10m" {
		t.Fatalf("mail backoff = %q", cfg.MailRetryBackoff)
	}
	if cfg.MailSendTimeout != 5*time.Second || cfg.MailStaleLock != 5*time.Minute {
		t.Fatalf("send/stale = %s/%s，期望 5s/5m", cfg.MailSendTimeout, cfg.MailStaleLock)
	}
	if cfg.MailShutdownTimeout != 20*time.Second || cfg.MailRetention != 48*time.Hour {
		t.Fatalf("shutdown/retention = %s/%s，期望 20s/48h",
			cfg.MailShutdownTimeout, cfg.MailRetention)
	}
	if cfg.MailVerifyBaseURL != "https://blog.example.com" {
		t.Fatalf("mail verify base url = %q", cfg.MailVerifyBaseURL)
	}
	if cfg.SMTPHost != "mailpit" || cfg.SMTPPort != 2525 {
		t.Fatalf("smtp address = %s:%d，期望 mailpit:2525", cfg.SMTPHost, cfg.SMTPPort)
	}
	if cfg.SMTPUsername != "user" || cfg.SMTPPassword != "secret" {
		t.Fatal("smtp 凭据没有被环境变量覆盖")
	}
	if cfg.SMTPFrom != "noreply@example.com" || cfg.SMTPFromName != "Test Blog" {
		t.Fatalf("smtp from = %q/%q", cfg.SMTPFrom, cfg.SMTPFromName)
	}
	if cfg.SMTPTLSMode != "starttls" {
		t.Fatalf("smtp tls mode = %q", cfg.SMTPTLSMode)
	}
}

func TestLoadMailValidation(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"workers 越界", `mail_workers: 0`, "mail_workers"},
		{"attempts 越界", `mail_max_attempts: 11`, "mail_max_attempts"},
		{"发送超时越界", `mail_send_timeout: 0s`, "mail_send_timeout"},
		{"stale 过短", `mail_stale_lock: 5s`, "mail_stale_lock"},
		{"保留期过短", `mail_retention: 1h`, "mail_retention"},
		{"topic 为空", `kafka_mail_topic: ""`, "kafka_mail_topic"},
		{"dlq 为空", `kafka_mail_dlq_topic: ""`, "kafka_mail_dlq_topic"},
		{"消费组为空", `kafka_mail_consumer_group: ""`, "kafka_mail_consumer_group"},
		{"退避非法", `mail_retry_backoff: "abc"`, "mail_retry_backoff"},
		{"验证链接前缀为空", `mail_verify_base_url: ""`, "mail_verify_base_url"},
		{"验证链接缺 scheme", `mail_verify_base_url: "localhost:8080"`, "mail_verify_base_url"},
		{"验证链接 scheme 非法", `mail_verify_base_url: "ftp://blog.local"`, "mail_verify_base_url"},
		{"端口越界", `smtp_port: 0`, "smtp_port"},
		{"TLS 模式非法", `smtp_tls_mode: "ssl"`, "smtp_tls_mode"},
		{"启用但 host 为空", `smtp_host: ""`, "smtp_host"},
		{"启用但 from 为空", `smtp_from: ""`, "smtp_from"},
		{"启用但 from 非法", `smtp_from: "not-an-email"`, "smtp_from"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`+tc.body)

			_, err := loadWith(t, "dev", dir)
			if err == nil {
				t.Fatalf("期望报错包含 %q，实际加载成功", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), tc.wantErr)
			}
		})
	}
}

// 关闭邮件功能时允许 SMTP 留空：worker 启动后直接退出，不建连接。
func TestLoadMailDisabledAllowsBlankSMTP(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
mail_enabled: false
smtp_host: ""
smtp_from: ""
`)

	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("关闭邮件功能时不应报错: %v", err)
	}
	if cfg.MailEnabled {
		t.Fatal("MailEnabled = true")
	}
}

func TestCORSAllowedOriginList(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"空串", "", nil},
		{"只有空白和逗号", " , ,  ", nil},
		{"单个来源", "https://app.example.com", []string{"https://app.example.com"}},
		{"多个来源去空白去重", " https://app.example.com , http://localhost:3000 ,, https://app.example.com ", []string{"https://app.example.com", "http://localhost:3000"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := (&Config{CORSAllowedOrigins: tc.raw}).CORSAllowedOriginList()
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("CORSAllowedOriginList() = %q，期望 %q", got, tc.want)
			}
		})
	}
}

func TestTrustedProxyList(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"空串", "", nil},
		{"只有空白和逗号", " , ,  ", nil},
		{"IP 与 CIDR 混合去空白去重", " 127.0.0.1/32 , 10.0.0.1 ,, ::1 , 127.0.0.1/32 ", []string{"127.0.0.1/32", "10.0.0.1", "::1"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := (&Config{TrustedProxies: tc.raw}).TrustedProxyList()
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("TrustedProxyList() = %q，期望 %q", got, tc.want)
			}
		})
	}
}

func TestValidateCORSRejectsInvalidOrigins(t *testing.T) {
	// 合法写法先确认不被误杀。
	for _, raw := range []string{"", "https://app.example.com", "http://localhost:3000", "https://app.example.com,http://localhost:3000"} {
		if err := (&Config{CORSAllowedOrigins: raw}).validateCORS(); err != nil {
			t.Fatalf("合法配置 %q 不应报错: %v", raw, err)
		}
	}

	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{"通配符", "*", "通配符"},
		{"缺少 scheme", "app.example.com", "http:// 或 https://"},
		{"scheme 非法", "ftp://app.example.com", "http:// 或 https://"},
		{"缺少主机名", "https://", "缺少主机名"},
		{"带路径", "https://app.example.com/path", "不能带路径"},
		{"尾斜杠", "https://app.example.com/", "不能带路径"},
		{"带查询串", "https://app.example.com?x=1", "不能带路径"},
		{"带片段", "https://app.example.com#frag", "不能带路径"},
		{"带用户信息", "https://user:pass@app.example.com", "不能带路径"},
		{"大写 scheme 不规范", "HTTPS://app.example.com", "不是规范"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := (&Config{CORSAllowedOrigins: tc.raw}).validateCORS()
			if err == nil {
				t.Fatalf("配置 %q 应报错", tc.raw)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), tc.wantErr)
			}
		})
	}

	// 确认 Load 真的调用了校验：非法值让加载直接失败。
	t.Run("Load 接入", func(t *testing.T) {
		dir := t.TempDir()
		writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
cors_allowed_origins: "*"
`)
		_, err := loadWith(t, "dev", dir)
		if err == nil || !strings.Contains(err.Error(), "cors_allowed_origins") {
			t.Fatalf("期望 cors_allowed_origins 校验错误，实际 %v", err)
		}
	})
}

func TestValidateTrustedProxies(t *testing.T) {
	for _, raw := range []string{"", "127.0.0.1/32", "10.0.0.0/8,::1,192.168.1.10", "127.0.0.1, 10.0.0.1/32"} {
		if err := (&Config{TrustedProxies: raw}).validateTrustedProxies(); err != nil {
			t.Fatalf("合法配置 %q 不应报错: %v", raw, err)
		}
	}

	cases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{"CIDR 前缀越界", "127.0.0.1/99", "trusted_proxies"},
		{"CIDR 前缀越界二", "10.0.0.0/33", "trusted_proxies"},
		{"非法文本", "not-an-ip", "trusted_proxies"},
		{"混合中有一项非法", "127.0.0.1/32,bogus", "trusted_proxies"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := (&Config{TrustedProxies: tc.raw}).validateTrustedProxies()
			if err == nil {
				t.Fatalf("配置 %q 应报错", tc.raw)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("Load 接入", func(t *testing.T) {
		dir := t.TempDir()
		writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
trusted_proxies: "127.0.0.1/99"
`)
		_, err := loadWith(t, "dev", dir)
		if err == nil || !strings.Contains(err.Error(), "trusted_proxies") {
			t.Fatalf("期望 trusted_proxies 校验错误，实际 %v", err)
		}
	})
}

// swagger_enabled 默认随环境变化：dev/test 开启、prod 关闭，且可被环境变量覆盖。
func TestLoadSwaggerEnabledDefaults(t *testing.T) {
	t.Run("dev 默认开启", func(t *testing.T) {
		dir := t.TempDir()
		writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)
		cfg, err := loadWith(t, "dev", dir)
		if err != nil {
			t.Fatalf("加载失败: %v", err)
		}
		if !cfg.SwaggerEnabled {
			t.Fatal("dev 默认 SwaggerEnabled = false，期望 true")
		}
	})

	t.Run("test 默认开启", func(t *testing.T) {
		dir := t.TempDir()
		writeConfig(t, dir, "test", `
port: 18080
database_url: "host=localhost port=5433 user=blog dbname=blog_test sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)
		cfg, err := loadWith(t, "test", dir)
		if err != nil {
			t.Fatalf("加载失败: %v", err)
		}
		if !cfg.SwaggerEnabled {
			t.Fatal("test 默认 SwaggerEnabled = false，期望 true")
		}
	})

	t.Run("prod 默认关闭", func(t *testing.T) {
		dir := t.TempDir()
		writeConfig(t, dir, "prod", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+prodJWTSecret+`"
`)
		cfg, err := loadWith(t, "prod", dir)
		if err != nil {
			t.Fatalf("加载失败: %v", err)
		}
		if cfg.SwaggerEnabled {
			t.Fatal("prod 默认 SwaggerEnabled = true，期望 false")
		}
	})

	t.Run("环境变量覆盖 yaml", func(t *testing.T) {
		t.Setenv("SWAGGER_ENABLED", "true")
		dir := t.TempDir()
		writeConfig(t, dir, "prod", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+prodJWTSecret+`"
swagger_enabled: false
`)
		cfg, err := loadWith(t, "prod", dir)
		if err != nil {
			t.Fatalf("加载失败: %v", err)
		}
		if !cfg.SwaggerEnabled {
			t.Fatal("环境变量 SWAGGER_ENABLED=true 未覆盖 yaml")
		}
	})

	t.Run("环境变量关闭 dev", func(t *testing.T) {
		t.Setenv("SWAGGER_ENABLED", "false")
		dir := t.TempDir()
		writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
swagger_enabled: true
`)
		cfg, err := loadWith(t, "dev", dir)
		if err != nil {
			t.Fatalf("加载失败: %v", err)
		}
		if cfg.SwaggerEnabled {
			t.Fatal("环境变量 SWAGGER_ENABLED=false 未覆盖 yaml")
		}
	})
}

func TestMailRetrySchedule(t *testing.T) {
	cfg := &Config{MailRetryBackoff: "1m, 5m ,15m"}
	got, err := cfg.MailRetrySchedule()
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	want := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}
	if len(got) != len(want) {
		t.Fatalf("间隔数量 = %d，期望 %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 个间隔 = %s，期望 %s", i, got[i], want[i])
		}
	}

	for _, raw := range []string{"", "abc", "1m,0s"} {
		if _, err := (&Config{MailRetryBackoff: raw}).MailRetrySchedule(); err == nil {
			t.Fatalf("退避 %q 应报错", raw)
		}
	}
}

func TestLoadMetricsDefaults(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
`)
	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if !cfg.MetricsEnabled {
		t.Fatal("MetricsEnabled 默认 = false，期望 true")
	}
	if cfg.MetricsBind != "127.0.0.1:9091" {
		t.Fatalf("MetricsBind 默认 = %q，期望 127.0.0.1:9091", cfg.MetricsBind)
	}
}

func TestLoadMetricsEnvOverride(t *testing.T) {
	t.Setenv("METRICS_ENABLED", "false")
	dir := t.TempDir()
	writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
metrics_bind: ""
`)
	cfg, err := loadWith(t, "dev", dir)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.MetricsEnabled {
		t.Fatal("环境变量 METRICS_ENABLED=false 未生效")
	}
	if cfg.MetricsBind != "" {
		t.Fatalf("MetricsBind = %q，期望空串", cfg.MetricsBind)
	}
}

func TestValidateMetricsBindRejectsInvalid(t *testing.T) {
	for _, bind := range []string{"127.0.0.1:9091", ":9091", "0.0.0.0:9091", "localhost:9100"} {
		if err := (&Config{MetricsEnabled: true, MetricsBind: bind}).validateMetrics(); err != nil {
			t.Fatalf("合法地址 %q 不应报错: %v", bind, err)
		}
	}

	if err := (&Config{MetricsEnabled: false, MetricsBind: ""}).validateMetrics(); err != nil {
		t.Fatalf("关闭指标时允许空地址: %v", err)
	}

	cases := []struct {
		name    string
		bind    string
		wantErr string
	}{
		{"空地址", "", "不能为空"},
		{"缺端口", "9091", "host:port"},
		{"端口为 0", "127.0.0.1:0", "1-65535"},
		{"端口越界", "127.0.0.1:65536", "1-65535"},
		{"端口非数字", "127.0.0.1:abc", "1-65535"},
		{"带协议前缀", "http://127.0.0.1:9091", "协议前缀"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := (&Config{MetricsEnabled: true, MetricsBind: tc.bind}).validateMetrics()
			if err == nil {
				t.Fatalf("地址 %q 应报错", tc.bind)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("错误信息 = %q，期望包含 %q", err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("Load 接入", func(t *testing.T) {
		dir := t.TempDir()
		writeConfig(t, dir, "dev", `
port: 8080
database_url: "host=localhost port=5433 user=blog dbname=blog sslmode=disable"
jwt_secret: "`+devJWTSecret+`"
metrics_bind: "http://127.0.0.1:9091"
`)
		_, err := loadWith(t, "dev", dir)
		if err == nil || !strings.Contains(err.Error(), "metrics_bind") {
			t.Fatalf("期望 metrics_bind 校验错误，实际 %v", err)
		}
	})
}
