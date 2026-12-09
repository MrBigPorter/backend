package router_test

// 7.1 路由级验收：三组中间件链各自的超时，以及未分组路径没有超时。
//
// public/protected/upload 三组的超时值在 router.New 里写死为 options 的
// timeout/uploadTimeout，测试通过 WithRequestTimeout/WithUploadTimeout 把它们
// 缩短到 50ms/300ms，避免真等 3s/30s。
//
// upload 组前面有 RequireAuth，必须有合法 token 才能走到超时中间件，
// 所以这里和 middleware/auth_test.go 一样连 TEST_DATABASE_URL 造用户。

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"blog/db"
	"blog/models"
	"blog/pkg/token"
	"blog/router"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	routerTestSecret = "router-test-secret-at-least-32-bytes"
	routerTestSchema = "router_test"

	// 三个时间常量保证断言不会因调度抖动而摇摆：
	// 公开/受保护组 50ms，上传组 300ms。
	requestTimeout = 50 * time.Millisecond
	uploadTimeout  = 300 * time.Millisecond
	// 慢于任何一组：用来证明该组确实挂了超时。
	slowHandler = 500 * time.Millisecond
	// 在 50ms 与 300ms 之间：受保护组应超时，上传组应放行。
	betweenHandler = 150 * time.Millisecond
)

// slowPost 的 handler 只睡不写响应：
// 超时中间件只有在「deadline 已过且还没写过响应」时才会补 504。
type slowPost struct{}

func (slowPost) PostRoutes(public, protected *gin.RouterGroup) {
	public.GET("/slow-public", func(c *gin.Context) { time.Sleep(slowHandler) })
	protected.POST("/slow-protected", func(c *gin.Context) { time.Sleep(slowHandler) })
	// 同一个耗时在受保护组会超时，用来和上传组对照。
	protected.POST("/slow-protected-fast", func(c *gin.Context) { time.Sleep(betweenHandler) })
}

type slowUpload struct{}

func (slowUpload) UploadRoutes(rg *gin.RouterGroup) {
	rg.GET("/slow-upload", func(c *gin.Context) { time.Sleep(slowHandler) })
	rg.GET("/slow-upload-fast", func(c *gin.Context) { time.Sleep(betweenHandler) })
}

type slowHealth struct{}

func (slowHealth) HealthRoutes(r *gin.Engine) {
	r.GET("/healthz", func(c *gin.Context) {
		time.Sleep(betweenHandler)
		c.Status(http.StatusOK)
	})
}

// newRouterTestDB 连测试库并在独立 schema 里建 users 表：
// router 包与其它包并行跑测试，独立 schema 避免互相 TRUNCATE。
func newRouterTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过路由超时测试")
	}

	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}
	admin.Logger = logger.Discard
	if err := admin.Exec("CREATE SCHEMA IF NOT EXISTS " + routerTestSchema).Error; err != nil {
		t.Fatalf("创建测试 schema 失败: %v", err)
	}
	if sqlDB, err := admin.DB(); err == nil {
		sqlDB.Close()
	}

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", routerTestSchema)
	u.RawQuery = q.Encode()

	conn, err := db.New(u.String())
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}
	conn.Logger = logger.Discard
	// 先删表再建：schema 跨多次运行保留，旧表有行时
	// AutoMigrate 无法追加 nickname NOT NULL 列。
	if err := conn.Exec("DROP TABLE IF EXISTS users CASCADE").Error; err != nil {
		t.Fatalf("清理 users 表失败: %v", err)
	}
	if err := conn.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("迁移测试表失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("TRUNCATE TABLE users RESTART IDENTITY CASCADE")
	})
	return conn
}

func createRouterTestUser(t *testing.T, conn *gorm.DB) models.User {
	t.Helper()

	user := models.User{
		Username:     "router-tester",
		Nickname:     "router-tester",
		Email:        "router-tester@example.com",
		Password:     "x",
		TokenVersion: 1,
	}
	if err := conn.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	return user
}

func TestRouterGroupTimeouts(t *testing.T) {
	conn := newRouterTestDB(t)
	user := createRouterTestUser(t, conn)
	raw, _, err := token.Sign(routerTestSecret, user.ID, user.TokenVersion, user.Username)
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}
	bearer := "Bearer " + raw

	gin.SetMode(gin.TestMode)
	engine := router.New(router.Handlers{
		Auth:    stubAuth{},
		Post:    slowPost{},
		Comment: stubComment{},
		Upload:  slowUpload{},
		Health:  slowHealth{},
	}, conn, routerTestSecret,
		router.WithRequestTimeout(requestTimeout),
		router.WithUploadTimeout(uploadTimeout),
	)

	cases := []struct {
		name       string
		method     string
		path       string
		authHeader string
		wantStatus int
		wantCode   float64 // -1 表示不校验业务码
	}{
		{
			name:       "公开组超过 50ms 返回 504",
			method:     http.MethodGet,
			path:       "/api/v1/slow-public",
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   50400,
		},
		{
			name:       "受保护组超过 50ms 返回 504",
			method:     http.MethodPost,
			path:       "/api/v1/slow-protected",
			authHeader: bearer,
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   50400,
		},
		{
			// 150ms 在受保护组的 50ms 之后、上传组的 300ms 之前。
			name:       "同一耗时在受保护组超时",
			method:     http.MethodPost,
			path:       "/api/v1/slow-protected-fast",
			authHeader: bearer,
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   50400,
		},
		{
			name:       "同一耗时在上传组正常完成",
			method:     http.MethodGet,
			path:       "/api/v1/slow-upload-fast",
			authHeader: bearer,
			wantStatus: http.StatusOK,
			wantCode:   -1,
		},
		{
			name:       "上传组超过 300ms 返回 504",
			method:     http.MethodGet,
			path:       "/api/v1/slow-upload",
			authHeader: bearer,
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   50400,
		},
		{
			name:       "未分组的 healthz 不受任何超时影响",
			method:     http.MethodGet,
			path:       "/healthz",
			wantStatus: http.StatusOK,
			wantCode:   -1,
		},
		{
			name:       "上传组先鉴权：无 token 直接 401",
			method:     http.MethodGet,
			path:       "/api/v1/slow-upload",
			wantStatus: http.StatusUnauthorized,
			wantCode:   40100,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("状态码 = %d，想要 %d，body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantCode < 0 {
				return
			}
			body := decodeBody(t, rec)
			if body["code"] != tc.wantCode {
				t.Fatalf("业务码 = %v，想要 %v，body=%s", body["code"], tc.wantCode, rec.Body.String())
			}
		})
	}
}
