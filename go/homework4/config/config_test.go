package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
