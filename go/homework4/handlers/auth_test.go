// package handlers_test 而不是 package handlers：
// 测试要 import blog/router，而 router 又 import blog/handlers。
// 如果用内部测试包，就形成 handlers(test) → router → handlers 的循环依赖，编译不过。
// 外部测试包（_test 后缀）是独立包，只通过导出 API 访问被测代码，正好绕开这个环。
package handlers_test

import (
	"blog/db"
	"blog/handlers"
	"blog/migrations"
	"blog/models"
	"blog/pkg/cache"
	"blog/pkg/storage"
	"blog/repository"
	"blog/router"
	"blog/service"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// apiResponse 对应 pkg/response 的统一返回结构，只在本测试里用。
type apiResponse struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
}

// newTestEngine 组装一条和 main 一模一样的链路：
// 测试库 → service → handler → router。
// 返回 *gin.Engine 和 *gorm.DB，后者给需要制造数据库故障的用例使用。
//
// 隔离说明：`go test ./...` 会并行跑不同包，service 包的集成测试也用同一个
// blog_test 库并 TRUNCATE comments/posts/users，两个包同时跑会互相删数据。
// 所以这里把 handler 测试的表放进独立 schema，彼此看不见。
// 建表走 migrations.Up，和线上用同一套 SQL。
func newTestEngine(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	return newTestEngineWithOptions(t, nil, true)
}

// newTestEngineWithCache 允许用例注入缓存；store 为 nil 时保持 Noop，
// 和原有的“每次请求都查库”行为一致。
func newTestEngineWithCache(t *testing.T, store cache.Store) (*gin.Engine, *gorm.DB) {
	t.Helper()
	return newTestEngineWithOptions(t, store, true)
}

// newTestEngineWithFilesDisabled 模拟 upload_enabled=false：上传接口与头像绑定
// 都应返回 503，改昵称、解绑头像等不依赖对象存储的操作照常可用。
func newTestEngineWithFilesDisabled(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	return newTestEngineWithOptions(t, nil, false)
}

func newTestEngineWithOptions(t *testing.T, store cache.Store, filesEnabled bool) (*gin.Engine, *gorm.DB) {
	t.Helper()
	return newTestEngineWithRouterOptions(t, store, filesEnabled)
}

// newTestEngineWithRouterOptions 在标准测试链路上追加 router.Option。
// 9.7 用它注入写进内存 buffer 的 logger，检查 request_id 是否贯穿响应头和日志。
func newTestEngineWithRouterOptions(t *testing.T, store cache.Store, filesEnabled bool, opts ...router.Option) (*gin.Engine, *gorm.DB) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过 handler 测试")
	}

	const schema = "handlers_test"

	// 先用默认 schema 建出独立 schema，再带着 search_path 重新连。
	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}
	// 先删旧 schema：之前 AutoMigrate 可能留下旧结构，不能和迁移 SQL 混用。
	if err := admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error; err != nil {
		t.Fatalf("清理测试 schema 失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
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
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	if err := migrations.Up(u.String()); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}

	conn, err := db.New(u.String())
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}

	// 每个用例从空表开始，避免互相污染。
	if err := conn.Exec("TRUNCATE TABLE files, comments, posts, users, tags RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清空测试表失败: %v", err)
	}
	t.Cleanup(func() {
		// 连接可能已被某个用例关掉，这里失败也无所谓，忽略错误。
		conn.Exec("TRUNCATE TABLE files, comments, posts, users, tags RESTART IDENTITY CASCADE")
		// 每个用例都会新建连接池；全量几十个用例不关的话，会把
		// Postgres 的 max_connections 耗尽（service 包同样处理）。
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	})

	gin.SetMode(gin.TestMode) // 关掉 debug 日志，测试输出干净

	// 健康检查直接用 GORM 底层的连接池，和 main 的装配方式一致。
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}

	svc := service.NewAuthService(
		repository.NewUserRepository(conn),
		"test-secret",
		repository.NewVerificationRepository(conn),
		cache.Noop{},
	)
	// 用户资料接口还要用 UserService（改昵称+头像的同事务写入）。
	userSvc := service.NewUserService(
		repository.NewUserRepository(conn),
		repository.NewFileRepository(conn),
		storage.Disabled{},
		"blog-public",
		"https://cdn.example.com",
	).WithFileServiceEnabled(filesEnabled)
	postSvc := service.NewPostService(repository.NewPostRepository(conn)).WithCache(store)
	tagSvc := service.NewTagService(repository.NewTagRepository(conn))
	commentSvc := service.NewCommentService(repository.NewCommentRepository(conn), repository.NewPostRepository(conn))
	// 文件删除接口也挂进测试引擎：头像绑定后删文件必须返回 409（4.4）。
	fileSvc := service.NewFileService(repository.NewFileRepository(conn), storage.Disabled{}, service.FileServiceOptions{})
	likeSvc := service.NewLikeService(repository.NewLikeRepository(conn))
	// handler 测试不验证超时中间件；并行跑全量时 bcrypt 偶尔会超过默认 3s，
	// 把「内部错误」用例误伤成 504。这里放宽预算，超时行为由 middleware/router 用例覆盖。
	opts = append([]router.Option{
		router.WithRequestTimeout(30 * time.Second),
		router.WithUploadTimeout(60 * time.Second),
	}, opts...)
	engine := router.New(
		router.Handlers{
			Auth:    handlers.NewAuthHandler(svc),
			User:    handlers.NewUserHandler(svc, userSvc),
			Post:    handlers.NewPostHandler(postSvc),
			Comment: handlers.NewCommentHandler(commentSvc),
			Upload:  handlers.NewUploadHandler(fileSvc),
			Health:  handlers.NewHealthHandler(sqlDB),
			Tag:     handlers.NewTagHandler(tagSvc),
			Like:    handlers.NewLikeHandler(likeSvc),
		},
		conn,
		"test-secret",
		opts...,
	)
	handlerTestDB = conn
	handlerLikeSvc = likeSvc
	return engine, conn
}

// doRequest 发一次 JSON 请求，返回状态码和解析后的响应体。
// httptest.NewRequest 造请求，httptest.NewRecorder 当“假 ResponseWriter”，
// engine.ServeHTTP 直接跑完整中间件 + 路由，不需要真的监听端口。
func doRequest(t *testing.T, engine *gin.Engine, body string) (int, apiResponse) {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	var resp apiResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，原始内容: %s", err, rec.Body.String())
	}
	return rec.Code, resp
}

func TestRegisterHandlerSuccess(t *testing.T) {
	engine, _ := newTestEngine(t)

	status, resp := doRequest(t, engine, `{"username":"Porter","email":"Porter@Example.com","password":"secret123"}`)

	if status != http.StatusCreated {
		t.Fatalf("状态码 = %d, 期望 201", status)
	}
	if resp.Code != 0 {
		t.Fatalf("业务码 = %d, 期望 0", resp.Code)
	}
	if resp.Data["username"] != "porter" || resp.Data["email"] != "porter@example.com" {
		t.Fatalf("归一化不符合预期: %+v", resp.Data)
	}

	// 响应字段必须和 DTO 完全一致：多一个 password 都是泄露。
	wantKeys := []string{"id", "username", "email", "nickname", "avatar_url", "role", "created_at", "updated_at"}
	if len(resp.Data) != len(wantKeys) {
		t.Fatalf("响应字段数 = %d, 期望 %d, 实际: %+v", len(resp.Data), len(wantKeys), resp.Data)
	}
	for _, k := range wantKeys {
		if _, ok := resp.Data[k]; !ok {
			t.Fatalf("响应缺少字段 %q: %+v", k, resp.Data)
		}
	}
	if resp.Data["nickname"] != "porter" || resp.Data["avatar_url"] != "" || resp.Data["role"] != "user" {
		t.Fatalf("注册响应资料字段不符合预期: %+v", resp.Data)
	}
	if _, ok := resp.Data["password"]; ok {
		t.Fatal("响应泄露了 password 字段")
	}
}

func TestRegisterHandlerDuplicate(t *testing.T) {
	engine, _ := newTestEngine(t)
	body := `{"username":"porter","email":"porter@example.com","password":"secret123"}`

	if status, _ := doRequest(t, engine, body); status != http.StatusCreated {
		t.Fatalf("第一次注册状态码 = %d, 期望 201", status)
	}

	status, resp := doRequest(t, engine, body)
	if status != http.StatusConflict {
		t.Fatalf("重复注册状态码 = %d, 期望 409", status)
	}
	if resp.Code != 40900 {
		t.Fatalf("业务码 = %d, 期望 40900", resp.Code)
	}
	if resp.Message != "用户名或邮箱已被注册" {
		t.Fatalf("message = %q, 期望统一文案", resp.Message)
	}
}

func TestRegisterHandlerBadRequest(t *testing.T) {
	engine, _ := newTestEngine(t)

	cases := []struct {
		name string
		body string
	}{
		{"非法 JSON", `not-json`},
		{"缺字段", `{"username":"tester"}`},
		{"短密码", `{"username":"tester","email":"t@example.com","password":"123"}`},
		{"非法用户名", `{"username":"<script>","email":"t@example.com","password":"secret123"}`},
		{"邮箱格式错误", `{"username":"tester","email":"not-an-email","password":"secret123"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, resp := doRequest(t, engine, tc.body)
			if status != http.StatusBadRequest {
				t.Fatalf("状态码 = %d, 期望 400", status)
			}
			if resp.Code != 40000 {
				t.Fatalf("业务码 = %d, 期望 40000", resp.Code)
			}
		})
	}
}

// postJSON 发一次 JSON 请求，返回原始 recorder。
// 和 doRequest 的区别：保留响应头和原始 body，方便检查 Cache-Control 和逐字节比较。
func postJSON(t *testing.T, engine *gin.Engine, path, body string) *httptest.ResponseRecorder {
	//这个函数是 helper，报错时跳过它，指向调用它的那行。
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	// 固定 request_id，保证同一组请求的响应体可以逐字节比较。
	req.Header.Set("X-Request-ID", "test-request-id")

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

// parseResponse 把 recorder 的 body 解析成 apiResponse，顺带断言是合法 JSON。
func parseResponse(t *testing.T, rec *httptest.ResponseRecorder) apiResponse {
	t.Helper()

	var resp apiResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，原始内容: %s", err, rec.Body.String())
	}
	return resp
}

func TestLoginHandlerSuccess(t *testing.T) {
	engine, conn := newTestEngine(t)

	postJSON(t, engine, "/api/v1/register", `{"username":"porter","email":"porter@example.com","password":"secret123"}`)
	// 迭代 4.5b 起未验证账号登录会 403；这个用例只测登录成功契约。
	if err := conn.Model(&models.User{}).Where("username = ?", "porter").
		Update("email_verified_at", gorm.Expr("now()")).Error; err != nil {
		t.Fatalf("标记邮箱已验证失败: %v", err)
	}

	rec := postJSON(t, engine, "/api/v1/login", `{"account":" Porter","password":"secret123"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, 期望 200，响应: %s", rec.Code, rec.Body.String())
	}
	// token 不能进浏览器/代理缓存。
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, 期望 no-store", got)
	}

	resp := parseResponse(t, rec)
	if resp.Code != 0 {
		t.Fatalf("业务码 = %d, 期望 0", resp.Code)
	}

	token, _ := resp.Data["token"].(string)
	if token == "" {
		t.Fatalf("响应缺少 token: %+v", resp.Data)
	}

	user, ok := resp.Data["user"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺少 user 对象: %+v", resp.Data)
	}
	wantKeys := []string{"id", "username", "email", "nickname", "avatar_url", "role", "created_at", "updated_at"}
	if len(user) != len(wantKeys) {
		t.Fatalf("user 字段数 = %d, 期望 %d, 实际: %+v", len(user), len(wantKeys), user)
	}
	for _, k := range wantKeys {
		if _, ok := user[k]; !ok {
			t.Fatalf("user 缺少字段 %q: %+v", k, user)
		}
	}
	if _, ok := user["password"]; ok {
		t.Fatal("响应泄露了 password 字段")
	}
	if user["username"] != "porter" {
		t.Fatalf("username = %v, 期望 porter", user["username"])
	}
	if user["nickname"] != "porter" || user["avatar_url"] != "" || user["role"] != "user" {
		t.Fatalf("登录响应资料字段不符合预期: %+v", user)
	}
}

// 密码正确但邮箱未验证：403/40301，且不返回 token。
// 与 401 区分开，客户端才能引导用户去收验证邮件。
func TestLoginHandlerRejectsUnverifiedEmail(t *testing.T) {
	engine, _ := newTestEngine(t)

	postJSON(t, engine, "/api/v1/register", `{"username":"porter","email":"porter@example.com","password":"secret123"}`)

	rec := postJSON(t, engine, "/api/v1/login", `{"account":"porter","password":"secret123"}`)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("状态码 = %d, 期望 403，响应: %s", rec.Code, rec.Body.String())
	}
	resp := parseResponse(t, rec)
	if resp.Code != 40301 {
		t.Fatalf("业务码 = %d, 期望 40301", resp.Code)
	}
	if resp.Message != "邮箱未验证" {
		t.Fatalf("message = %q, 期望 邮箱未验证", resp.Message)
	}
	if _, ok := resp.Data["token"]; ok {
		t.Fatalf("未验证登录不应返回 token: %+v", resp.Data)
	}
}

// 账号枚举：用户存在但密码错、用户不存在，响应必须逐字节相同。
// 时间通道由 service 的 dummy bcrypt 处理，不在这里断言（会抖动）。
func TestLoginHandlerIndistinguishableFailures(t *testing.T) {
	engine, _ := newTestEngine(t)

	postJSON(t, engine, "/api/v1/register", `{"username":"porter","email":"porter@example.com","password":"secret123"}`)

	cases := []struct {
		name string
		body string
	}{
		{"用户名存在密码错", `{"account":"porter","password":"wrong"}`},
		{"邮箱存在密码错", `{"account":"porter@example.com","password":"wrong"}`},
		{"用户名不存在", `{"account":"nobody","password":"wrong"}`},
		{"邮箱不存在", `{"account":"nobody@example.com","password":"wrong"}`},
	}

	var first string
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postJSON(t, engine, "/api/v1/login", tc.body)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("状态码 = %d, 期望 401，响应: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != "" {
				t.Fatalf("失败响应不应设置 no-store，实际 %q", got)
			}

			resp := parseResponse(t, rec)
			if resp.Code != 40100 {
				t.Fatalf("业务码 = %d, 期望 40100", resp.Code)
			}
			if resp.Message != "用户名或密码错误" {
				t.Fatalf("message = %q, 期望统一文案", resp.Message)
			}

			// 逐字节比较：body 里不能有任何区分账号是否存在的痕迹。
			body := rec.Body.String()
			if first == "" {
				first = body
				return
			}
			if body != first {
				t.Fatalf("失败响应不一致:\n第一个: %s\n当前:   %s", first, body)
			}
		})
	}
}

func TestLoginHandlerBadRequest(t *testing.T) {
	engine, _ := newTestEngine(t)

	cases := []struct {
		name string
		body string
	}{
		{"非法 JSON", `not-json`},
		{"缺 account", `{"password":"secret123"}`},
		{"缺 password", `{"account":"porter"}`},
		{"空 account", `{"account":"","password":"secret123"}`},
		{"密码超过 72 字节", `{"account":"porter","password":"` + strings.Repeat("a", 73) + `"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postJSON(t, engine, "/api/v1/login", tc.body)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("状态码 = %d, 期望 400，响应: %s", rec.Code, rec.Body.String())
			}
			resp := parseResponse(t, rec)
			if resp.Code != 40000 {
				t.Fatalf("业务码 = %d, 期望 40000", resp.Code)
			}
		})
	}
}

func TestLoginHandlerInternalError(t *testing.T) {
	engine, conn := newTestEngine(t)

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试数据库失败: %v", err)
	}

	rec := postJSON(t, engine, "/api/v1/login", `{"account":"porter","password":"secret123"}`)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, 期望 500，响应: %s", rec.Code, rec.Body.String())
	}
	resp := parseResponse(t, rec)
	if resp.Code != 50000 {
		t.Fatalf("业务码 = %d, 期望 50000", resp.Code)
	}
	if strings.Contains(resp.Message, "sql") || strings.Contains(resp.Message, "closed") {
		t.Fatalf("响应泄露了内部错误细节: %q", resp.Message)
	}
}

func TestRegisterHandlerInternalError(t *testing.T) {
	engine, conn := newTestEngine(t)

	// 关掉底层连接池，模拟数据库不可用：service 拿到的就是非 ErrRecordNotFound 的错误。
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试数据库失败: %v", err)
	}

	status, resp := doRequest(t, engine, `{"username":"tester","email":"t@example.com","password":"secret123"}`)

	if status != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d, 期望 500", status)
	}
	if resp.Code != 50000 {
		t.Fatalf("业务码 = %d, 期望 50000", resp.Code)
	}
	// 内部错误不能把数据库细节回给客户端。
	if strings.Contains(resp.Message, "sql") || strings.Contains(resp.Message, "closed") {
		t.Fatalf("响应泄露了内部错误细节: %q", resp.Message)
	}
}
