// package handlers_test 而不是 package handlers：
// 测试要 import blog/router，而 router 又 import blog/handlers。
// 如果用内部测试包，就形成 handlers(test) → router → handlers 的循环依赖，编译不过。
// 外部测试包（_test 后缀）是独立包，只通过导出 API 访问被测代码，正好绕开这个环。
package handlers_test

import (
	"blog/handlers"
	"blog/models"
	"blog/router"
	"blog/service"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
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
// blog_test 库并 TRUNCATE users 表，两个包同时跑会互相删数据。
// 所以这里把 handler 测试的 users 表放进独立 schema，彼此看不见。
func newTestEngine(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过 handler 测试")
	}

	const schema = "handlers_test"

	// 先用默认 schema 建出独立 schema，再带着 search_path 重新连。
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA IF NOT EXISTS " + schema).Error; err != nil {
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

	conn, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}
	if err := conn.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("迁移测试表失败: %v", err)
	}

	// 每个用例从空表开始，避免互相污染。
	if err := conn.Exec("TRUNCATE TABLE users RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清空 users 表失败: %v", err)
	}
	t.Cleanup(func() {
		// 连接可能已被某个用例关掉，这里失败也无所谓，忽略错误。
		conn.Exec("TRUNCATE TABLE users RESTART IDENTITY CASCADE")
	})

	gin.SetMode(gin.TestMode) // 关掉 debug 日志，测试输出干净

	svc := service.NewAuthService(conn, "test-secret")
	engine := router.New(router.Handlers{Auth: handlers.NewAuthHandler(svc)})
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
	wantKeys := []string{"id", "username", "email", "created_at"}
	if len(resp.Data) != len(wantKeys) {
		t.Fatalf("响应字段数 = %d, 期望 %d, 实际: %+v", len(resp.Data), len(wantKeys), resp.Data)
	}
	for _, k := range wantKeys {
		if _, ok := resp.Data[k]; !ok {
			t.Fatalf("响应缺少字段 %q: %+v", k, resp.Data)
		}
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
