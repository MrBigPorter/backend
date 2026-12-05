package storage

import (
	"fmt"
	"strings"
)

// Options 是装配存储实现时需要的配置快照。
// 放在 storage 包而不是直接依赖 config，避免存储层反向依赖应用配置。
type Options struct {
	Env string
	// Enabled 对应 upload_enabled；false 时无条件返回 Disabled。
	Enabled bool

	AccountID       string
	Endpoint        string
	Region          string
	AccessKeyID     string
	SecretAccessKey string
	PrivateBucket   string
	PublicBucket    string
	PublicBaseURL   string
}

// New 按配置选择实现：
//
//   - upload_enabled=false：Disabled
//   - R2 字段全空：dev/test 返回 Disabled，prod 返回错误
//   - R2 字段部分缺失：所有环境都返回错误
//   - 配置完整：R2
func New(opts Options) (Store, error) {
	if !opts.Enabled {
		return Disabled{}, nil
	}

	configured := 0
	for _, v := range []string{
		opts.AccountID, opts.Endpoint, opts.AccessKeyID, opts.SecretAccessKey,
		opts.PrivateBucket, opts.PublicBucket, opts.PublicBaseURL,
	} {
		if strings.TrimSpace(v) != "" {
			configured++
		}
	}

	if configured == 0 {
		if opts.Env == "prod" {
			return nil, fmt.Errorf("storage: upload_enabled=true 但 R2 配置为空")
		}
		return Disabled{}, nil
	}

	var missing []string
	if strings.TrimSpace(opts.AccountID) == "" && strings.TrimSpace(opts.Endpoint) == "" {
		missing = append(missing, "r2_account_id 或 r2_endpoint")
	}
	if strings.TrimSpace(opts.AccessKeyID) == "" {
		missing = append(missing, "r2_access_key_id")
	}
	if strings.TrimSpace(opts.SecretAccessKey) == "" {
		missing = append(missing, "r2_secret_access_key")
	}
	if strings.TrimSpace(opts.PrivateBucket) == "" {
		missing = append(missing, "r2_private_bucket")
	}
	if strings.TrimSpace(opts.PublicBucket) == "" {
		missing = append(missing, "r2_public_bucket")
	}
	if strings.TrimSpace(opts.PublicBaseURL) == "" {
		missing = append(missing, "r2_public_base_url")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("storage: R2 配置不完整，缺少 %s", strings.Join(missing, ", "))
	}

	return NewR2(R2Config{
		AccountID:       opts.AccountID,
		Endpoint:        opts.Endpoint,
		Region:          opts.Region,
		AccessKeyID:     opts.AccessKeyID,
		SecretAccessKey: opts.SecretAccessKey,
	})
}
