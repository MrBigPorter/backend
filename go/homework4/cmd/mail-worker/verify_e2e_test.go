package main

// 本文件验收 tasks 8.2：注册 → worker 签发 token 并渲染验证信 → 从邮件取链接
// → 调验证接口 → 登录成功。全程用真实 repository + 测试库，只有 SMTP 用 fake。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"blog/db"
	"blog/handlers"
	"blog/migrations"
	"blog/models"
	"blog/pkg/cache"
	"blog/pkg/kafka"
	"blog/pkg/mailer/mailertest"
	"blog/pkg/token"
	"blog/repository"
	"blog/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const verifyE2ESchema = "mail_worker_e2e"

// newVerifyE2EDB 建独立 schema 并跑全量迁移，避免和 service/handlers 测试互相污染。
func newVerifyE2EDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过端到端验证测试")
	}

	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}
	if err := admin.Exec("DROP SCHEMA IF EXISTS " + verifyE2ESchema + " CASCADE").Error; err != nil {
		t.Fatalf("清理 schema 失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + verifyE2ESchema).Error; err != nil {
		t.Fatalf("创建 schema 失败: %v", err)
	}
	// admin 只是用来建 schema 的，用完就关，避免占连接。
	if sqlDB, err := admin.DB(); err == nil {
		_ = sqlDB.Close()
	}

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", verifyE2ESchema)
	u.RawQuery = q.Encode()
	if err := migrations.Up(u.String()); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}

	conn, err := db.New(u.String())
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := conn.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return conn
}

func postJSONTo(t *testing.T, client *http.Client, url, body string) (int, map[string]any) {
	t.Helper()

	resp, err := client.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s 失败: %v", url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，原始内容: %s", err, raw)
	}
	return resp.StatusCode, parsed
}

func TestRegisterVerifyLoginEndToEnd(t *testing.T) {
	conn := newVerifyE2EDB(t)

	userRepo := repository.NewUserRepository(conn)
	verifier := repository.NewVerificationRepository(conn)
	authSvc := service.NewAuthService(userRepo, "e2e-secret", verifier, cache.Noop{})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	handlers.NewAuthHandler(authSvc).AuthRoutes(router.Group("/api/v1"))
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	client := srv.Client()
	const email = "e2e_verify@example.com"
	const password = "secret123"

	// 1. 注册：默认未验证，同时登记一封 register_verify 投递。
	status, body := postJSONTo(t, client, srv.URL+"/api/v1/register",
		fmt.Sprintf(`{"username":"e2e_verify","email":%q,"password":%q}`, email, password))
	if status != http.StatusCreated {
		t.Fatalf("注册状态码 = %d，期望 201，响应: %+v", status, body)
	}
	userID := uint(body["data"].(map[string]any)["id"].(float64))

	var delivery models.NotificationDelivery
	if err := conn.Where("event_id = ? AND event_type = ?",
		fmt.Sprintf("register_verify:%d", userID), models.NotificationEventRegisterVerify).
		Take(&delivery).Error; err != nil {
		t.Fatalf("没有查到注册验证投递: %v", err)
	}

	// 2. 用真实 worker 处理这条投递：签发 token、渲染、发到 fake。
	fake := mailertest.New()
	shutdownCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	w := &worker{
		repo:           repository.NewNotificationRepository(conn, "notification.email", "notification.email.dlq"),
		verifier:       verifier,
		mailer:         fake,
		log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		workerID:       "e2e-worker",
		verifyBaseURL:  srv.URL,
		sendTimeout:    2 * time.Second,
		persistTimeout: 2 * time.Second,
		retryBackoff:   []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute},
		shutdownCtx:    shutdownCtx,
	}

	msg, err := json.Marshal(mailMessage{DeliveryID: delivery.ID})
	if err != nil {
		t.Fatalf("构造消息失败: %v", err)
	}
	if err := w.handle(shutdownCtx, kafka.Record{Value: msg}); err != nil {
		t.Fatalf("worker 处理投递失败: %v", err)
	}

	sent := fake.Sent()
	if len(sent) != 1 {
		t.Fatalf("fake 收到 %d 封邮件，期望 1 封", len(sent))
	}
	if sent[0].To != email || sent[0].Subject == "" {
		t.Fatalf("邮件收件人/主题不对: to=%q subject=%q", sent[0].To, sent[0].Subject)
	}
	plain := extractToken(t, sent[0].Text)
	if !strings.Contains(sent[0].Text, srv.URL+"/api/v1/auth/verify-email?token="+plain) {
		t.Fatalf("邮件正文没有完整验证链接: %q", sent[0].Text)
	}

	// 3. 明文只应出现在邮件里；库里只有哈希。
	var storedHash string
	if err := conn.Model(&models.EmailVerificationToken{}).
		Where("user_id = ?", userID).
		Order("id DESC").Limit(1).
		Pluck("token_hash", &storedHash).Error; err != nil {
		t.Fatalf("查询 token 哈希失败: %v", err)
	}
	if storedHash != token.Hash(plain) {
		t.Fatalf("库中哈希与邮件 token 不匹配: got=%s want=%s", storedHash, token.Hash(plain))
	}
	if storedHash == plain {
		t.Fatal("库里存了明文 token")
	}

	// 4. 点邮件里的链接完成验证。
	resp, err := client.Get(srv.URL + "/api/v1/auth/verify-email?token=" + plain)
	if err != nil {
		t.Fatalf("调用验证接口失败: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("验证状态码 = %d，期望 200，响应: %s", resp.StatusCode, raw)
	}

	var verifiedAt *time.Time
	if err := conn.Model(&models.User{}).Where("id = ?", userID).
		Pluck("email_verified_at", &verifiedAt).Error; err != nil {
		t.Fatalf("查询验证时间失败: %v", err)
	}
	if verifiedAt == nil {
		t.Fatal("验证接口返回 200，但 users.email_verified_at 仍为空")
	}

	// 5. 验证后登录必须成功，并且拿到 JWT。
	status, body = postJSONTo(t, client, srv.URL+"/api/v1/login",
		fmt.Sprintf(`{"account":%q,"password":%q}`, email, password))
	if status != http.StatusOK {
		t.Fatalf("登录状态码 = %d，期望 200，响应: %+v", status, body)
	}
	data, _ := body["data"].(map[string]any)
	if tok, _ := data["token"].(string); tok == "" {
		t.Fatalf("登录响应缺少 token: %+v", body)
	}
}
