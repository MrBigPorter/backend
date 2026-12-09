// package middleware_test：外部测试包，只通过 RequireAuth 的导出 API 验证行为。
package middleware_test

import (
	"blog/db"
	"blog/middleware"
	"blog/models"
	applogger "blog/pkg/logger"
	"blog/pkg/response"
	"blog/pkg/token"
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	testSecret = "middleware-test-secret-at-least-32-bytes"
	// 401 文案必须全局一致，测试里单独抽出来，方便逐字节比对。
	invalidTokenMsg = "登录已失效，请重新登录"
)

// apiResponse 对应 pkg/response 的统一返回结构。
type apiResponse struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
}

// newTestDB 连测试库，并放进独立 schema：
// `go test ./...` 会并行跑 service / handlers 包，它们各自 TRUNCATE 自己的表，
// 用独立 schema 就不会互相清数据。
func newTestDB(tb testing.TB) *gorm.DB {
	tb.Helper()

	return newTestDBWithLogger(tb, nil)
}

// newTestDBWithLogger 可选传入应用 logger：schema 作用域内的连接会把 SQL 日志写进它。
func newTestDBWithLogger(tb testing.TB, l *slog.Logger) *gorm.DB {
	tb.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		tb.Skip("TEST_DATABASE_URL 未设置，跳过中间件测试")
	}

	const schema = "middleware_test"

	admin, err := db.New(dsn)
	if err != nil {
		tb.Fatalf("连接测试数据库失败: %v", err)
	}
	admin.Logger = logger.Discard
	if err := admin.Exec("CREATE SCHEMA IF NOT EXISTS " + schema).Error; err != nil {
		tb.Fatalf("创建测试 schema 失败: %v", err)
	}
	if sqlDB, err := admin.DB(); err == nil {
		sqlDB.Close()
	}

	u, err := url.Parse(dsn)
	if err != nil {
		tb.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	var opts []db.Option
	if l != nil {
		opts = append(opts, db.WithSlogLogger(l, slog.LevelInfo))
	}
	conn, err := db.New(u.String(), opts...)
	if err != nil {
		tb.Fatalf("连接测试数据库失败: %v", err)
	}
	if l == nil {
		// 压测时 GORM 默认会打印每条 SQL，几万行会淹没基准结果。
		conn.Logger = logger.Discard
	}
	// 先删表再建：schema 会跨多次运行保留，旧表里可能还有行；
	// AutoMigrate 对非空表加 nickname NOT NULL 列会直接失败。
	// 测试只需要一张干净的 users 表，不走正式迁移。
	if err := conn.Exec("DROP TABLE IF EXISTS users CASCADE").Error; err != nil {
		tb.Fatalf("清理 users 表失败: %v", err)
	}
	if err := conn.AutoMigrate(&models.User{}); err != nil {
		tb.Fatalf("迁移测试表失败: %v", err)
	}
	tb.Cleanup(func() {
		// 某个用例可能已经关掉连接池，清理失败忽略即可。
		conn.Exec("TRUNCATE TABLE users RESTART IDENTITY CASCADE")
		// 每个用例都会新建连接池；不关的话，整包用例会和并行包一起
		// 耗尽 Postgres 的 max_connections。
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	})

	return conn
}

// createUser 直接写库造普通用户，密码字段只是占位，鉴权不校验密码。
func createUser(tb testing.TB, conn *gorm.DB, username string, version uint) models.User {
	tb.Helper()

	return createUserWithRole(tb, conn, username, version, models.RoleUser)
}

// createUserWithRole 造指定角色的用户；RequireAdmin 测试需要区分 user/admin。
func createUserWithRole(tb testing.TB, conn *gorm.DB, username string, version uint, role string) models.User {
	tb.Helper()

	user := models.User{
		Username:     username,
		Nickname:     username,
		Email:        username + "@example.com",
		Password:     "x",
		TokenVersion: version,
		Role:         role,
	}
	if err := conn.Create(&user).Error; err != nil {
		tb.Fatalf("创建测试用户失败: %v", err)
	}
	return user
}

// protectedEngine 挂上被测中间件和一个最小 handler：
// handler 把上下文里的身份回显出来，用来确认注入成功。
func protectedEngine(conn *gorm.DB, secret string) *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.RequireAuth(conn, secret))
	r.GET("/me", func(c *gin.Context) {
		// 用真实响应包，和业务 handler 保持一致，测试里就能按统一结构断言。
		response.Ok(c, gin.H{
			"user_id":  c.GetUint("user_id"),
			"username": c.GetString("username"),
			"role":     c.GetString("role"),
		})
	})
	return r
}

// doGet 发一次 GET /me 请求；authHeader 为空表示不带 Authorization 头。
func doGet(t *testing.T, engine *gin.Engine, authHeader string) (*httptest.ResponseRecorder, apiResponse) {
	t.Helper()

	return doGetPath(t, engine, "/me", authHeader)
}

// doGetPath 发一次指定路径的 GET 请求。
func doGetPath(t *testing.T, engine *gin.Engine, path, authHeader string) (*httptest.ResponseRecorder, apiResponse) {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	var resp apiResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，原始内容: %s", err, rec.Body.String())
	}
	return rec, resp
}

// adminEngine 挂 RequireAuth + RequireAdmin，模拟受保护的管理员路由组。
func adminEngine(conn *gorm.DB, secret string) *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.RequireAuth(conn, secret))
	r.Use(middleware.RequireAdmin())
	r.GET("/admin", func(c *gin.Context) {
		response.Ok(c, gin.H{"role": c.GetString("role")})
	})
	return r
}

// expiredToken 用同一把密钥签一个已经过期的 token。
// token.Sign 固定签 24 小时，过期场景只能手工构造 claims。
func expiredToken(t *testing.T, userID, version uint) string {
	t.Helper()

	claims := token.Claims{
		UserID:   userID,
		Username: "porter",
		Version:  version,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "blog",
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		},
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(testSecret))
	if err != nil {
		t.Fatalf("签发过期 token 失败: %v", err)
	}
	return raw
}

func TestRequireAuthPass(t *testing.T) {
	conn := newTestDB(t)
	user := createUser(t, conn, "porter", 1)
	raw, _, err := token.Sign(testSecret, user.ID, user.TokenVersion, user.Username)
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}

	rec, resp := doGet(t, protectedEngine(conn, testSecret), "Bearer "+raw)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
	}
	if resp.Data["user_id"] != float64(user.ID) {
		t.Fatalf("user_id = %v, 期望 %d", resp.Data["user_id"], user.ID)
	}
	if resp.Data["username"] != user.Username {
		t.Fatalf("username = %v, 期望 %q", resp.Data["username"], user.Username)
	}
	if resp.Data["role"] != models.RoleUser {
		t.Fatalf("role = %v, 期望 %q", resp.Data["role"], models.RoleUser)
	}
}

func TestRequireAdmin(t *testing.T) {
	conn := newTestDB(t)
	user := createUser(t, conn, "user", 1)
	admin := createUserWithRole(t, conn, "admin", 1, models.RoleAdmin)

	userToken, _, err := token.Sign(testSecret, user.ID, user.TokenVersion, user.Username)
	if err != nil {
		t.Fatalf("签发普通用户 token 失败: %v", err)
	}
	adminToken, _, err := token.Sign(testSecret, admin.ID, admin.TokenVersion, admin.Username)
	if err != nil {
		t.Fatalf("签发管理员 token 失败: %v", err)
	}

	engine := adminEngine(conn, testSecret)

	t.Run("普通用户 403", func(t *testing.T) {
		rec, resp := doGetPath(t, engine, "/admin", "Bearer "+userToken)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("状态码 = %d, 期望 403，响应: %s", rec.Code, rec.Body.String())
		}
		if resp.Code != 40300 {
			t.Fatalf("业务码 = %d, 期望 40300", resp.Code)
		}
		if resp.Message != "需要管理员权限" {
			t.Fatalf("message = %q", resp.Message)
		}
	})

	t.Run("管理员放行", func(t *testing.T) {
		rec, resp := doGetPath(t, engine, "/admin", "Bearer "+adminToken)

		if rec.Code != http.StatusOK {
			t.Fatalf("状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
		}
		if resp.Data["role"] != models.RoleAdmin {
			t.Fatalf("role = %v, 期望 %q", resp.Data["role"], models.RoleAdmin)
		}
	})

	t.Run("没有 token 仍然 401", func(t *testing.T) {
		rec, resp := doGetPath(t, engine, "/admin", "")

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("状态码 = %d, 期望 401", rec.Code)
		}
		if resp.Code != 40100 {
			t.Fatalf("业务码 = %d, 期望 40100", resp.Code)
		}
	})

	t.Run("角色变更下一个请求立即生效", func(t *testing.T) {
		// 普通用户先被拦。
		if rec, _ := doGetPath(t, engine, "/admin", "Bearer "+userToken); rec.Code != http.StatusForbidden {
			t.Fatalf("提升前状态码 = %d, 期望 403", rec.Code)
		}

		// 直接改库提升为管理员，token 不变，下一个请求应放行。
		if err := conn.Model(&models.User{}).Where("id = ?", user.ID).
			Update("role", models.RoleAdmin).Error; err != nil {
			t.Fatalf("提升角色失败: %v", err)
		}
		if rec, _ := doGetPath(t, engine, "/admin", "Bearer "+userToken); rec.Code != http.StatusOK {
			t.Fatalf("提升后状态码 = %d, 期望 200", rec.Code)
		}

		// 再降权，同一个 token 立即变回 403。
		if err := conn.Model(&models.User{}).Where("id = ?", user.ID).
			Update("role", models.RoleUser).Error; err != nil {
			t.Fatalf("降权失败: %v", err)
		}
		if rec, _ := doGetPath(t, engine, "/admin", "Bearer "+userToken); rec.Code != http.StatusForbidden {
			t.Fatalf("降权后状态码 = %d, 期望 403", rec.Code)
		}
	})
}

// RequireAdmin 单独使用时没有身份来源，必须拒绝，不能默认放行。
func TestRequireAdminWithoutRole(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.RequireAdmin())
	r.GET("/admin", func(c *gin.Context) {
		response.Ok(c, nil)
	})

	rec, resp := doGetPath(t, r, "/admin", "")

	if rec.Code != http.StatusForbidden {
		t.Fatalf("状态码 = %d, 期望 403，响应: %s", rec.Code, rec.Body.String())
	}
	if resp.Code != 40300 {
		t.Fatalf("业务码 = %d, 期望 40300", resp.Code)
	}
}

// 带固定 X-Request-ID 请求：鉴权查询的 SQL 日志必须跟着同一个 request_id。
func TestRequireAuthSQLLogCarriesRequestID(t *testing.T) {
	var buf bytes.Buffer
	l, err := applogger.New(applogger.Options{Level: slog.LevelInfo, Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	conn := newTestDBWithLogger(t, l)
	user := createUser(t, conn, "porter", 1)
	raw, _, err := token.Sign(testSecret, user.ID, user.TokenVersion, user.Username)
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}
	buf.Reset() // 丢掉建表、造用户阶段的 SQL 日志

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.RequestID())
	engine.Use(middleware.AccessLog(l, nil))
	engine.Use(middleware.RequireAuth(conn, testSecret))
	engine.GET("/me", func(c *gin.Context) {
		response.Ok(c, nil)
	})

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("X-Request-ID", "trace-5-7-auth")
	req.Header.Set("Authorization", "Bearer "+raw)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200，响应: %s", rec.Code, rec.Body.String())
	}

	var sqlLine string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "SQL executed") {
			sqlLine = line
			break
		}
	}
	if sqlLine == "" {
		t.Fatalf("没有 SQL 日志: %s", buf.String())
	}
	if !strings.Contains(sqlLine, "request_id=trace-5-7-auth") {
		t.Fatalf("SQL 日志没有带上请求的 request_id: %s", sqlLine)
	}
}

// 所有“登录失效”场景：401、code=40100、message 固定，且响应体逐字节相同。
func TestRequireAuthRejects(t *testing.T) {
	conn := newTestDB(t)
	validUser := createUser(t, conn, "porter", 1)

	goodToken, _, err := token.Sign(testSecret, validUser.ID, validUser.TokenVersion, validUser.Username)
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}
	wrongSecretToken, _, err := token.Sign("another-secret-at-least-32-bytes-long", validUser.ID, validUser.TokenVersion, validUser.Username)
	if err != nil {
		t.Fatalf("签发错密钥 token 失败: %v", err)
	}
	oldVersionToken, _, err := token.Sign(testSecret, validUser.ID, 0, validUser.Username)
	if err != nil {
		t.Fatalf("签发旧版本 token 失败: %v", err)
	}
	deletedUserToken, _, err := token.Sign(testSecret, 9999, 0, "ghost")
	if err != nil {
		t.Fatalf("签发已删用户 token 失败: %v", err)
	}

	cases := []struct {
		name   string
		header string
	}{
		{"缺少 Authorization 头", ""},
		{"不是 Bearer 格式", "Basic " + goodToken},
		{"只有 Bearer 没有 token", "Bearer"},
		{"token 被篡改", "Bearer " + goodToken + "x"},
		{"错误密钥签发", "Bearer " + wrongSecretToken},
		{"已过期", "Bearer " + expiredToken(t, validUser.ID, validUser.TokenVersion)},
		{"版本已旧（被新登录挤掉）", "Bearer " + oldVersionToken},
		{"用户已删除", "Bearer " + deletedUserToken},
	}

	engine := protectedEngine(conn, testSecret)
	var first string

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, resp := doGet(t, engine, tc.header)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("状态码 = %d, 期望 401，响应: %s", rec.Code, rec.Body.String())
			}
			if resp.Code != 40100 {
				t.Fatalf("业务码 = %d, 期望 40100", resp.Code)
			}
			if resp.Message != invalidTokenMsg {
				t.Fatalf("message = %q, 期望 %q", resp.Message, invalidTokenMsg)
			}

			body := rec.Body.String()
			if first == "" {
				first = body
				return
			}
			if body != first {
				t.Fatalf("401 响应不一致:\n第一个: %s\n当前:   %s", first, body)
			}
		})
	}
}

// TestRequireAuthLatency 串行发 1000 次请求，记录单请求耗时的 P50/P99。
// 基准测试给的是并发吞吐，这里给的是用户感知的延迟分位数。
// 阈值放得很宽（P99 < 5ms），只拦截异常退化，不追求 CI 里复现精确数字。
func TestRequireAuthLatency(t *testing.T) {
	conn := newTestDB(t)
	user := createUser(t, conn, "porter", 1)
	raw, _, err := token.Sign(testSecret, user.ID, user.TokenVersion, user.Username)
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}
	engine := protectedEngine(conn, testSecret)

	const n = 1000
	durations := make([]time.Duration, 0, n)

	for i := 0; i < n; i++ {
		req := httptest.NewRequest(http.MethodGet, "/me", nil)
		req.Header.Set("Authorization", "Bearer "+raw)
		rec := httptest.NewRecorder()

		start := time.Now()
		engine.ServeHTTP(rec, req)
		durations = append(durations, time.Since(start))

		if rec.Code != http.StatusOK {
			t.Fatalf("第 %d 次请求状态码 = %d, 期望 200", i+1, rec.Code)
		}
	}

	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p50 := durations[len(durations)*50/100]
	p99 := durations[len(durations)*99/100]
	t.Logf("串行 %d 次：P50=%v P99=%v max=%v", n, p50, p99, durations[n-1])

	if p99 > 5*time.Millisecond {
		t.Fatalf("P99 = %v, 超过 5ms 预期", p99)
	}
}

// 数据库不可用必须 503，不能伪装成 401：客户端会误以为 token 失效而清掉登录态。
func TestRequireAuthDatabaseError(t *testing.T) {
	conn := newTestDB(t)
	user := createUser(t, conn, "porter", 1)
	raw, _, err := token.Sign(testSecret, user.ID, user.TokenVersion, user.Username)
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}

	engine := protectedEngine(conn, testSecret)

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试连接失败: %v", err)
	}

	rec, resp := doGet(t, engine, "Bearer "+raw)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d, 期望 503，响应: %s", rec.Code, rec.Body.String())
	}
	if resp.Code != 50301 {
		t.Fatalf("业务码 = %d, 期望 50301", resp.Code)
	}
	if resp.Message != "服务暂时不可用，请稍后重试" {
		t.Fatalf("message = %q, 期望固定文案", resp.Message)
	}
}
