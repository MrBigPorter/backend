package handlers_test

// 本文件验收 tasks 6.1–6.5：POST /api/v1/auth/resend-verification 的
// 路由、请求体绑定、错误映射与 60 秒冷却。

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"blog/models"

	"gorm.io/gorm"
)

// countResendHandlerDeliveries 只统计带 UUID 后缀的重发投递，
// 排除注册时那封 register_verify:<uid>。
func countResendHandlerDeliveries(t *testing.T, conn *gorm.DB, userID uint) int64 {
	t.Helper()

	var n int64
	prefix := fmt.Sprintf("register_verify:%d:", userID)
	if err := conn.Model(&models.NotificationDelivery{}).
		Where("user_id = ? AND event_id LIKE ?", userID, prefix+"%").
		Count(&n).Error; err != nil {
		t.Fatalf("统计重发投递失败: %v", err)
	}
	return n
}

func backdateVerifyTokenForHandler(t *testing.T, conn *gorm.DB, userID uint, age time.Duration) {
	t.Helper()

	if err := conn.Exec(
		"UPDATE email_verification_tokens SET created_at = now() - make_interval(secs => ?) WHERE user_id = ?",
		age.Seconds(), userID,
	).Error; err != nil {
		t.Fatalf("调整 token created_at 失败: %v", err)
	}
}

// 正确凭据：200/code=0/data=null，并登记一条新投递。
func TestResendVerificationHandlerSuccess(t *testing.T) {
	engine, conn := newTestEngine(t)
	userID := mustRegisterUnverified(t, engine, conn, "alice")

	rec := postJSON(t, engine, "/api/v1/auth/resend-verification",
		`{"email":"alice@example.com","password":"secret123"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
	}
	resp := parseResponse(t, rec)
	if resp.Code != 0 {
		t.Fatalf("业务码 = %d, 期望 0", resp.Code)
	}
	if resp.Data != nil {
		t.Fatalf("data = %v, 期望 null", resp.Data)
	}
	if n := countResendHandlerDeliveries(t, conn, userID); n != 1 {
		t.Fatalf("重发投递数 = %d，期望 1", n)
	}
}

// 路由只接受 POST：GET 同路径应当 405。
func TestResendVerificationHandlerRequiresPOST(t *testing.T) {
	engine, conn := newTestEngine(t)
	mustRegisterUnverified(t, engine, conn, "alice")

	rec := sendJSON(t, engine, http.MethodGet, "/api/v1/auth/resend-verification", "", "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 状态码 = %d, 期望 405", rec.Code)
	}
}

// 凭据错误统一 401/40100；字段缺失或空值统一 400/40000。
func TestResendVerificationHandlerRejectsBadInput(t *testing.T) {
	engine, conn := newTestEngine(t)
	userID := mustRegisterUnverified(t, engine, conn, "alice")

	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   int
	}{
		{"账号不存在", `{"email":"ghost@example.com","password":"secret123"}`, http.StatusUnauthorized, 40100},
		{"密码错误", `{"email":"alice@example.com","password":"wrong-password"}`, http.StatusUnauthorized, 40100},
		{"缺少密码", `{"email":"alice@example.com"}`, http.StatusBadRequest, 40000},
		{"邮箱为空", `{"email":"","password":"secret123"}`, http.StatusBadRequest, 40000},
		{"非法 JSON", `{`, http.StatusBadRequest, 40000},
	}
	// 账号不存在与密码错误必须返回完全相同的 401 响应，
	// 否则攻击者能通过文案差异枚举已注册邮箱。
	sameCredentialMessage := ""
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postJSON(t, engine, "/api/v1/auth/resend-verification", tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d, 期望 %d，响应: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			resp := parseResponse(t, rec)
			if resp.Code != tc.wantCode {
				t.Fatalf("业务码 = %d, 期望 %d", resp.Code, tc.wantCode)
			}
			if resp.Message == "" {
				t.Fatal("message 不能为空")
			}
			if tc.wantStatus == http.StatusUnauthorized {
				if sameCredentialMessage == "" {
					sameCredentialMessage = resp.Message
				} else if resp.Message != sameCredentialMessage {
					t.Fatalf("账号不存在与密码错误的 message 不一致: %q vs %q",
						sameCredentialMessage, resp.Message)
				}
			}
		})
	}

	if n := countResendHandlerDeliveries(t, conn, userID); n != 0 {
		t.Fatalf("失败路径产生了 %d 条重发投递", n)
	}
}

// 已验证账号：200/code=0，不登记投递。
func TestResendVerificationHandlerVerifiedUserNoop(t *testing.T) {
	engine, conn := newTestEngine(t)
	userID := mustRegisterUnverified(t, engine, conn, "alice")
	if err := conn.Model(&models.User{}).Where("id = ?", userID).
		Update("email_verified_at", gorm.Expr("now()")).Error; err != nil {
		t.Fatalf("标记邮箱已验证失败: %v", err)
	}

	rec := postJSON(t, engine, "/api/v1/auth/resend-verification",
		`{"email":"alice@example.com","password":"secret123"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
	}
	if resp := parseResponse(t, rec); resp.Code != 0 {
		t.Fatalf("业务码 = %d, 期望 0", resp.Code)
	}
	if n := countResendHandlerDeliveries(t, conn, userID); n != 0 {
		t.Fatalf("已验证账号产生了 %d 条重发投递，期望 0", n)
	}
}

// 60 秒冷却：429/42900 + Retry-After；冷却过后同一请求放行。
func TestResendVerificationHandlerCooldown(t *testing.T) {
	engine, conn := newTestEngine(t)
	userID := mustRegisterUnverified(t, engine, conn, "alice")
	issueVerifyToken(t, conn, userID, time.Now().Add(time.Hour), nil)

	rec := postJSON(t, engine, "/api/v1/auth/resend-verification",
		`{"email":"alice@example.com","password":"secret123"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("状态码 = %d, 期望 429，响应: %s", rec.Code, rec.Body.String())
	}
	resp := parseResponse(t, rec)
	if resp.Code != 42900 {
		t.Fatalf("业务码 = %d, 期望 42900", resp.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, 期望 60", got)
	}
	if n := countResendHandlerDeliveries(t, conn, userID); n != 0 {
		t.Fatalf("冷却内产生了 %d 条重发投递", n)
	}

	// 把签发时间推到 2 分钟前，同一请求应当放行。
	backdateVerifyTokenForHandler(t, conn, userID, 2*time.Minute)
	rec = postJSON(t, engine, "/api/v1/auth/resend-verification",
		`{"email":"alice@example.com","password":"secret123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("冷却后状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
	}
	if n := countResendHandlerDeliveries(t, conn, userID); n != 1 {
		t.Fatalf("冷却后重发投递数 = %d，期望 1", n)
	}
}
