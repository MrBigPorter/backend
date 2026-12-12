package models_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"blog/models"
)

func TestUserJSONOmitsSensitiveFields(t *testing.T) {
	avatarID := uint(9)
	verifiedAt := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	raw, err := json.Marshal(models.User{
		Password:        "secret-hash",
		TokenVersion:    3,
		Role:            models.RoleAdmin,
		AvatarFileID:    &avatarID,
		EmailVerifiedAt: &verifiedAt,
	})
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}

	out := string(raw)
	for _, forbidden := range []string{
		"Password", "password",
		"TokenVersion", "token_version",
		"secret-hash",
		"Role", "role", "admin",
		"AvatarFileID", "avatar_file_id",
		"EmailVerifiedAt", "email_verified_at",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("JSON 不应包含 %q: %s", forbidden, out)
		}
	}
}

func TestEmailVerificationTokenJSONOmitsTokenHash(t *testing.T) {
	usedAt := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	raw, err := json.Marshal(models.EmailVerificationToken{
		UserID:    7,
		TokenHash: strings.Repeat("a", 64),
		UsedAt:    &usedAt,
	})
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}

	out := string(raw)
	for _, forbidden := range []string{"TokenHash", "token_hash", strings.Repeat("a", 64)} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("JSON 不应包含 %q: %s", forbidden, out)
		}
	}
}

func TestUserPublicTableName(t *testing.T) {
	if got := (models.UserPublic{}).TableName(); got != "users" {
		t.Fatalf("TableName() = %q, 期望 %q", got, "users")
	}
}

func TestDisplayModelsOnlyExposePublicAuthor(t *testing.T) {
	tests := []struct {
		name     string
		value    any
		username string
	}{
		{
			name:     "post",
			value:    models.Post{User: models.UserPublic{ID: 1, Username: "alice"}},
			username: "alice",
		},
		{
			name:     "comment",
			value:    models.Comment{User: models.UserPublic{ID: 2, Username: "bob"}},
			username: "bob",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(tt.value)
			if err != nil {
				t.Fatalf("序列化失败: %v", err)
			}

			out := string(raw)
			if !strings.Contains(out, `"username":"`+tt.username+`"`) {
				t.Fatalf("JSON 缺少公开作者名: %s", out)
			}
			for _, forbidden := range []string{
				`"password"`, `"Password"`,
				`"email"`, `"Email"`,
			} {
				if strings.Contains(out, forbidden) {
					t.Fatalf("JSON 不应包含 %q: %s", forbidden, out)
				}
			}
		})
	}
}
