package app

import (
	"context"
	"strings"
	"testing"

	"blog/config"
)

// Run 在配置阶段失败时应该返回错误，而不是 os.Exit。
func TestRunReturnsConfigError(t *testing.T) {
	t.Setenv("CONFIG_ENV", "prd") // 只允许 dev/test/prod

	err := Run(context.Background())
	if err == nil {
		t.Fatal("Run() = nil, want config error")
	}
	if !strings.Contains(err.Error(), "env") {
		t.Fatalf("Run() error = %v, want env validation error", err)
	}
}

func TestNewLoggerRejectsBadSettings(t *testing.T) {
	tests := []struct {
		name   string
		level  string
		format string
		want   string
	}{
		{name: "bad level", level: "verbose", format: "text", want: "解析 LOG_LEVEL 失败"},
		{name: "bad format", level: "info", format: "yaml", want: "解析 LOG_FORMAT 失败"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := newLogger(&config.Config{LogLevel: tt.level, LogFormat: tt.format})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("newLogger() error = %v, want contains %q", err, tt.want)
			}
		})
	}
}
