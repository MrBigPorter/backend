package models_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/models"

	"gorm.io/gorm/schema"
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

// TestPostTagsMany2ManyMapping 断言 Post.Tags 映射到 post_tags 关联表，
// 关联列是 post_id 与 tag_id，与迁移 000010 一致。
func TestPostTagsMany2ManyMapping(t *testing.T) {
	s, err := schema.Parse(&models.Post{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("解析 Post 模型失败: %v", err)
	}

	rel, ok := s.Relationships.Relations["Tags"]
	if !ok {
		t.Fatal("Post 缺少 Tags 关联")
	}
	if rel.Type != schema.Many2Many {
		t.Fatalf("Tags 关联类型 = %v，期望 many2many", rel.Type)
	}
	if rel.JoinTable == nil || rel.JoinTable.Table != "post_tags" {
		t.Fatalf("Tags 关联表 = %+v，期望 post_tags", rel.JoinTable)
	}

	var joinCols []string
	for _, f := range rel.JoinTable.Fields {
		if f.DBName == "" { // GORM 额外插入的 gorm:"-" 字段，不对应列
			continue
		}
		joinCols = append(joinCols, f.DBName)
	}
	want := map[string]bool{"post_id": true, "tag_id": true}
	if len(joinCols) != 2 || !want[joinCols[0]] || !want[joinCols[1]] {
		t.Fatalf("post_tags 关联列 = %v，期望 [post_id tag_id]", joinCols)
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
