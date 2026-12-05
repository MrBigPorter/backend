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
	if cfg.LogQueueSize != 1024 {
		t.Fatalf("LogQueueSize = %d，期望 1024", cfg.LogQueueSize)
	}
}

// 五个新参数都要能被环境变量覆盖。
func TestLoadTaskEnvOverride(t *testing.T) {
	t.Setenv("REQUEST_TIMEOUT", "2s")
	t.Setenv("VIEW_FLUSH_INTERVAL", "7s")
	t.Setenv("VIEW_FLUSH_TIMEOUT", "1500ms")
	t.Setenv("VIEW_FLUSH_BATCH_SIZE", "20")
	t.Setenv("LOG_QUEUE_SIZE", "8")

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
	if cfg.LogQueueSize != 8 {
		t.Fatalf("LogQueueSize = %d，期望 8", cfg.LogQueueSize)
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

// 四个限流参数缺省时落到默认值：开启、每秒 5 个、突发 10、空闲 5 分钟。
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
}

// 四个限流参数都要能被环境变量覆盖，包括布尔开关。
func TestLoadRateLimitEnvOverride(t *testing.T) {
	t.Setenv("RATE_LIMIT_ENABLED", "false")
	t.Setenv("RATE_LIMIT_RPS", "2.5")
	t.Setenv("RATE_LIMIT_BURST", "20")
	t.Setenv("RATE_LIMIT_IDLE_SECONDS", "60")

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
}
