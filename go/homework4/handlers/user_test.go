package handlers_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"blog/models"

	"gorm.io/gorm"
)

const (
	mePath         = "/api/v1/users/me"
	mePasswordPath = "/api/v1/users/me/password"
)

// profileKeys 是资料响应的固定八字段；多一个少一个都算契约破坏。
func profileKeys() []string {
	return []string{
		"id", "username", "email", "nickname",
		"avatar_url", "role", "created_at", "updated_at",
	}
}

// assertProfileResponse 断言 data 恰好是八字段，并返回解码后的 map。
func assertProfileResponse(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	var fields map[string]any
	decodeData(t, rec, &fields)

	want := profileKeys()
	if len(fields) != len(want) {
		t.Fatalf("资料字段数 = %d，期望 %d，实际: %+v", len(fields), len(want), fields)
	}
	for _, k := range want {
		if _, ok := fields[k]; !ok {
			t.Fatalf("资料缺少字段 %q: %+v", k, fields)
		}
	}
	for _, k := range []string{"password", "token_version", "avatar_file_id", "deleted_at"} {
		if _, ok := fields[k]; ok {
			t.Fatalf("资料泄露内部字段 %q: %+v", k, fields)
		}
	}
	return fields
}

func closeHandlerTestDB(t *testing.T, conn *gorm.DB) {
	t.Helper()

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试数据库失败: %v", err)
	}
}

func mustReadUser(t *testing.T, userID uint) models.User {
	t.Helper()

	var user models.User
	if err := handlerTestDB.First(&user, userID).Error; err != nil {
		t.Fatalf("读取用户 %d 失败: %v", userID, err)
	}
	return user
}

func TestUserHandlerGetProfile(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodGet, mePath, "", token)
	assertStatus(t, rec, http.StatusOK, 0)

	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q，期望 no-store", got)
	}

	fields := assertProfileResponse(t, rec)
	if got := uint(fields["id"].(float64)); got != userID {
		t.Fatalf("id = %d，期望 %d", got, userID)
	}
	if fields["username"] != "alice" || fields["email"] != "alice@example.com" {
		t.Fatalf("账号字段不正确: %+v", fields)
	}
	if fields["nickname"] != "alice" {
		t.Fatalf("nickname = %v，期望 alice", fields["nickname"])
	}
	if fields["avatar_url"] != "" {
		t.Fatalf("无头像时 avatar_url = %v，期望空字符串", fields["avatar_url"])
	}
	if fields["role"] != models.RoleUser {
		t.Fatalf("role = %v，期望 %s", fields["role"], models.RoleUser)
	}
	if fields["created_at"] == "" || fields["updated_at"] == "" {
		t.Fatalf("时间字段为空: %+v", fields)
	}
}

func TestUserHandlerGetProfileUnauthorized(t *testing.T) {
	engine, _ := newTestEngine(t)

	rec := sendJSON(t, engine, http.MethodGet, mePath, "", "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)
}

func TestUserHandlerGetProfileDatabaseUnavailable(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	closeHandlerTestDB(t, conn)

	rec := sendJSON(t, engine, http.MethodGet, mePath, "", token)
	assertStatus(t, rec, http.StatusServiceUnavailable, 50301)
}

func TestUserHandlerUpdateProfile(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPut, mePath, `{"nickname":"  Alice  "}`, token)
	assertStatus(t, rec, http.StatusOK, 0)

	fields := assertProfileResponse(t, rec)
	if fields["nickname"] != "Alice" {
		t.Fatalf("nickname = %v，期望 trim 后的 Alice", fields["nickname"])
	}

	user := mustReadUser(t, userID)
	if user.Nickname != "Alice" {
		t.Fatalf("数据库 nickname = %q，期望 Alice", user.Nickname)
	}
	if user.Username != "alice" || user.Email != "alice@example.com" || user.Role != models.RoleUser {
		t.Fatalf("修改昵称影响了其他字段: %+v", user)
	}
}

func TestUserHandlerUpdateProfileValidation(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	cases := []struct {
		name string
		body string
	}{
		{"缺 nickname", `{}`},
		{"空 nickname", `{"nickname":""}`},
		{"全空白", `{"nickname":"   "}`},
		{"超过 50 个 rune", fmt.Sprintf(`{"nickname":%q}`, strings.Repeat("a", 51))},
		{"换行控制符", `{"nickname":"a\nb"}`},
		{"NUL 控制符", `{"nickname":"a\u0000b"}`},
		{"非法 JSON", `not-json`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPut, mePath, tc.body, token)
			assertStatus(t, rec, http.StatusBadRequest, 40000)
		})
	}

	if user := mustReadUser(t, userID); user.Nickname != "alice" {
		t.Fatalf("校验失败后 nickname 被修改为 %q", user.Nickname)
	}
}

// 请求体里的 username/email/role/avatar_url 必须被忽略，不能越权改资料。
func TestUserHandlerUpdateProfileIgnoresProtectedFields(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	body := `{
		"nickname":"new-name",
		"username":"hacker",
		"email":"hacker@example.com",
		"role":"admin",
		"avatar_url":"https://evil.example/avatar.png"
	}`
	rec := sendJSON(t, engine, http.MethodPut, mePath, body, token)
	assertStatus(t, rec, http.StatusOK, 0)

	fields := assertProfileResponse(t, rec)
	if fields["username"] != "alice" || fields["email"] != "alice@example.com" ||
		fields["role"] != models.RoleUser || fields["avatar_url"] != "" {
		t.Fatalf("响应中受保护字段被修改: %+v", fields)
	}

	user := mustReadUser(t, userID)
	if user.Username != "alice" || user.Email != "alice@example.com" ||
		user.Role != models.RoleUser || user.AvatarURL != nil {
		t.Fatalf("数据库中的受保护字段被修改: %+v", user)
	}
}

func TestUserHandlerUpdateProfileUnauthorized(t *testing.T) {
	engine, _ := newTestEngine(t)

	rec := sendJSON(t, engine, http.MethodPut, mePath, `{"nickname":"x"}`, "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)
}

func TestUserHandlerUpdateProfileDatabaseUnavailable(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	closeHandlerTestDB(t, conn)

	rec := sendJSON(t, engine, http.MethodPut, mePath, `{"nickname":"x"}`, token)
	assertStatus(t, rec, http.StatusServiceUnavailable, 50301)
}

func TestUserHandlerChangePassword(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	before := mustReadUser(t, userID)
	rec := sendJSON(t, engine, http.MethodPut, mePasswordPath,
		`{"old_password":"secret123","new_password":"newsecret123"}`, token)
	assertStatus(t, rec, http.StatusOK, 0)

	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q，期望 no-store", got)
	}
	if resp := parseRaw(t, rec); len(resp.Data) != 0 {
		t.Fatalf("改密成功 data 应为空/null，实际: %s", resp.Data)
	}

	after := mustReadUser(t, userID)
	if after.TokenVersion != before.TokenVersion+1 {
		t.Fatalf("token_version = %d，期望 %d", after.TokenVersion, before.TokenVersion+1)
	}
	if after.PasswordUpdatedAt == nil {
		t.Fatal("password_updated_at 未更新")
	}

	// 发起改密的旧 token 也必须立即失效。
	rec = sendJSON(t, engine, http.MethodGet, mePath, "", token)
	assertStatus(t, rec, http.StatusUnauthorized, 40100)

	// 旧密码不能再登录，新密码可以。
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/login",
		`{"account":"alice","password":"secret123"}`, "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)

	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/login",
		`{"account":"alice","password":"newsecret123"}`, "")
	assertStatus(t, rec, http.StatusOK, 0)
}

func TestUserHandlerChangePasswordWrongOld(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	before := mustReadUser(t, userID)
	rec := sendJSON(t, engine, http.MethodPut, mePasswordPath,
		`{"old_password":"wrong-password","new_password":"newsecret123"}`, token)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	after := mustReadUser(t, userID)
	if after.TokenVersion != before.TokenVersion {
		t.Fatalf("旧密码错误时 token_version 变了: %d -> %d", before.TokenVersion, after.TokenVersion)
	}

	// 原 token 仍可用，原密码仍能登录。
	rec = sendJSON(t, engine, http.MethodGet, mePath, "", token)
	assertStatus(t, rec, http.StatusOK, 0)

	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/login",
		`{"account":"alice","password":"secret123"}`, "")
	assertStatus(t, rec, http.StatusOK, 0)
}

func TestUserHandlerChangePasswordInvalid(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	cases := []struct {
		name string
		body string
	}{
		{"缺旧密码", `{"new_password":"newsecret123"}`},
		{"缺新密码", `{"old_password":"secret123"}`},
		{"新密码太短", `{"old_password":"secret123","new_password":"12345"}`},
		{"新密码超过 72 字节", fmt.Sprintf(`{"old_password":"secret123","new_password":%q}`, strings.Repeat("a", 73))},
		{"新旧密码相同", `{"old_password":"secret123","new_password":"secret123"}`},
		{"非法 JSON", `not-json`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPut, mePasswordPath, tc.body, token)
			assertStatus(t, rec, http.StatusBadRequest, 40000)
		})
	}

	// 所有失败都不能改密码或挤掉当前 token。
	if user := mustReadUser(t, userID); user.TokenVersion != 1 {
		t.Fatalf("校验失败后 token_version = %d，期望 1", user.TokenVersion)
	}
	rec := sendJSON(t, engine, http.MethodGet, mePath, "", token)
	assertStatus(t, rec, http.StatusOK, 0)
}

func TestUserHandlerChangePasswordUnauthorized(t *testing.T) {
	engine, _ := newTestEngine(t)

	rec := sendJSON(t, engine, http.MethodPut, mePasswordPath,
		`{"old_password":"secret123","new_password":"newsecret123"}`, "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)
}

func TestUserHandlerChangePasswordDatabaseUnavailable(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	closeHandlerTestDB(t, conn)

	rec := sendJSON(t, engine, http.MethodPut, mePasswordPath,
		`{"old_password":"secret123","new_password":"newsecret123"}`, token)
	assertStatus(t, rec, http.StatusServiceUnavailable, 50301)
}
