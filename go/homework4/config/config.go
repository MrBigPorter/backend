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
	v.SetDefault("db_max_open_conns", 25)        //MaxOpen < 1 → 启动失败
	v.SetDefault("db_max_idle_conns", 10)        //MaxIdle < 0 || MaxIdle > MaxOpen → 启动失败
	v.SetDefault("db_conn_max_lifetime", "30m")  //MaxLifetime <= 0 → 启动失败
	v.SetDefault("db_conn_max_idle_time", "10m") //MaxIdleTime <= 0 → 启动失败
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
