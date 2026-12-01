package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	Port        int    `mapstructure:"port"`
	DatabaseURL string `mapstructure:"database_url"`
	JWTSecret   string `mapstructure:"jwt_secret"`
	LogLevel    string `mapstructure:"log_level"`
	LogFormat   string `mapstructure:"log_format"`
}

func Load() (*Config, error) {
	//选择环境
	env := "dev"
	if v := os.Getenv("CONFIG_ENV"); v != "" {
		env = v
	}

	v := viper.New()                 // 用实例，不用全局
	v.SetConfigName("config." + env) // config.dev / config.prod
	v.SetConfigType("yaml")
	v.AddConfigPath("config") // 相对工作目录

	// 2. 默认值：yaml 里缺这个键、且没有环境变量时才用；
	//    注意配置文件本身缺失会在第 4 步直接报错，不会靠默认值继续跑
	v.SetDefault("port", 8080)
	v.SetDefault("database_url", "host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable")
	v.SetDefault("jwt_secret", "dev-secret-change-me-at-least-32-bytes")
	v.SetDefault("log_level", "info")
	v.SetDefault("log_format", "text")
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

	// 6. 基本校验
	if cfg.JWTSecret == "" {
		return nil, errors.New("jwt_secret 不能为空")
	}

	return &cfg, nil

}
