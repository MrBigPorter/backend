package handlers_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/token"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// mustRegisterUnverified 注册一个用户并返回用户 ID；注册后的账号未验证。
func mustRegisterUnverified(t *testing.T, engine *gin.Engine, conn *gorm.DB, username string) uint {
	t.Helper()

	postJSON(t, engine, "/api/v1/register",
		`{"username":"`+username+`","email":"`+username+`@example.com","password":"secret123"}`)

	var user models.User
	if err := conn.First(&user, "username = ?", username).Error; err != nil {
		t.Fatalf("查询用户 %s 失败: %v", username, err)
	}
	return user.ID
}

// issueVerifyToken 直接插一行 token，返回明文。
func issueVerifyToken(t *testing.T, conn *gorm.DB, userID uint, expiresAt time.Time, usedAt *time.Time) string {
	t.Helper()

	plain, hash, err := token.New()
	if err != nil {
		t.Fatalf("生成 token 失败: %v", err)
	}
	row := models.EmailVerificationToken{
		UserID:    userID,
		TokenHash: hash,
		ExpiresAt: expiresAt,
		UsedAt:    usedAt,
	}
	if err := conn.Create(&row).Error; err != nil {
		t.Fatalf("插入 token 失败: %v", err)
	}
	return plain
}

// 点邮件链接：200/code=0，随后登录门禁解除。
func TestVerifyEmailHandlerSuccess(t *testing.T) {
	engine, conn := newTestEngine(t)
	userID := mustRegisterUnverified(t, engine, conn, "alice")
	plain := issueVerifyToken(t, conn, userID, time.Now().Add(24*time.Hour), nil)

	rec := sendJSON(t, engine, http.MethodGet,
		"/api/v1/auth/verify-email?token="+url.QueryEscape(plain), "", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
	}
	resp := parseResponse(t, rec)
	if resp.Code != 0 {
		t.Fatalf("业务码 = %d, 期望 0", resp.Code)
	}
	if strings.Contains(rec.Body.String(), plain) {
		t.Fatal("响应回显了 token")
	}
	// 响应也不能回显库里的哈希：哈希同样是可重放的凭据材料。
	var tokenRow models.EmailVerificationToken
	if err := conn.First(&tokenRow, "user_id = ?", userID).Error; err != nil {
		t.Fatalf("查询 token 行失败: %v", err)
	}
	if strings.Contains(rec.Body.String(), tokenRow.TokenHash) {
		t.Fatal("响应回显了 token 哈希")
	}

	var user models.User
	if err := conn.First(&user, userID).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if user.EmailVerifiedAt == nil {
		t.Fatal("验证成功后 email_verified_at 仍为空")
	}

	// 验证后登录应当放行，证明门禁真的解除了。
	login := postJSON(t, engine, "/api/v1/login", `{"account":"alice","password":"secret123"}`)
	if login.Code != http.StatusOK {
		t.Fatalf("验证后登录状态码 = %d, 期望 200，响应: %s", login.Code, login.Body.String())
	}
}

// 缺失、乱码、过期、已使用：统一 400/40000 + 统一文案，且用户仍未验证。
func TestVerifyEmailHandlerRejectsInvalidTokens(t *testing.T) {
	cases := []struct {
		name string
		path func(t *testing.T, conn *gorm.DB, userID uint) string
	}{
		{
			name: "缺失",
			path: func(t *testing.T, conn *gorm.DB, userID uint) string {
				return "/api/v1/auth/verify-email"
			},
		},
		{
			name: "乱码",
			path: func(t *testing.T, conn *gorm.DB, userID uint) string {
				return "/api/v1/auth/verify-email?token=not-a-real-token"
			},
		},
		{
			name: "已过期",
			path: func(t *testing.T, conn *gorm.DB, userID uint) string {
				plain := issueVerifyToken(t, conn, userID, time.Now().Add(-time.Minute), nil)
				return "/api/v1/auth/verify-email?token=" + url.QueryEscape(plain)
			},
		},
		{
			name: "已使用",
			path: func(t *testing.T, conn *gorm.DB, userID uint) string {
				usedAt := time.Now().Add(-time.Minute)
				plain := issueVerifyToken(t, conn, userID, time.Now().Add(time.Hour), &usedAt)
				return "/api/v1/auth/verify-email?token=" + url.QueryEscape(plain)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, conn := newTestEngine(t)
			userID := mustRegisterUnverified(t, engine, conn, "alice")
			path := tc.path(t, conn, userID)

			rec := sendJSON(t, engine, http.MethodGet, path, "", "")

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("状态码 = %d, 期望 400，响应: %s", rec.Code, rec.Body.String())
			}
			resp := parseResponse(t, rec)
			if resp.Code != 40000 {
				t.Fatalf("业务码 = %d, 期望 40000", resp.Code)
			}
			if resp.Message != "验证链接无效或已过期" {
				t.Fatalf("message = %q，期望统一文案", resp.Message)
			}

			var user models.User
			if err := conn.First(&user, userID).Error; err != nil {
				t.Fatalf("查询用户失败: %v", err)
			}
			if user.EmailVerifiedAt != nil {
				t.Fatal("验证失败不应改写 email_verified_at")
			}
		})
	}
}

// 访问日志只记 path：query 里的 token 不能落日志。
func TestVerifyEmailHandlerLogsDoNotLeakToken(t *testing.T) {
	engine, conn, buf := newTestEngineWithLogCapture(t, false)
	userID := mustRegisterUnverified(t, engine, conn, "alice")
	plain := issueVerifyToken(t, conn, userID, time.Now().Add(24*time.Hour), nil)

	rec := sendJSON(t, engine, http.MethodGet,
		"/api/v1/auth/verify-email?token="+url.QueryEscape(plain), "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
	}

	logs := buf.String()
	if strings.Contains(logs, plain) {
		t.Fatalf("日志泄漏了明文 token:\n%s", logs)
	}
	if !strings.Contains(logs, "/api/v1/auth/verify-email") {
		t.Fatalf("访问日志缺少 path:\n%s", logs)
	}
}
