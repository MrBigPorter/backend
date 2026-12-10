package handlers_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

// handlerAvatarSeq 保证同一个测试 schema 里 incoming_key/final_key 唯一。
var handlerAvatarSeq atomic.Uint64

// mustCreateHandlerAvatarFile 直接写 files 表造一个头像文件；
// mutate 用来覆盖 purpose/status 等字段。
func mustCreateHandlerAvatarFile(t *testing.T, userID uint, mutate func(*models.File)) *models.File {
	t.Helper()

	n := handlerAvatarSeq.Add(1)
	file := &models.File{
		UserID:       userID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusReady,
		IncomingKey:  fmt.Sprintf("incoming/%d/%d", userID, n),
		FinalBucket:  "blog-public",
		FinalKey:     fmt.Sprintf("avatars/%d/%d.png", userID, n),
		OriginalName: "avatar.png",
		ContentType:  "image/png",
		SizeBytes:    1024,
	}
	if mutate != nil {
		mutate(file)
	}
	if err := handlerTestDB.Create(file).Error; err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	return file
}

func mustReadHandlerFile(t *testing.T, id uint) *models.File {
	t.Helper()

	var file models.File
	if err := handlerTestDB.Unscoped().First(&file, id).Error; err != nil {
		t.Fatalf("读取文件 %d 失败: %v", id, err)
	}
	return &file
}

// 只传 avatar_file_id：头像换成功，昵称保持原值，文件 attached_at 被打上。
func TestUserHandlerUpdateProfileBindAvatar(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")
	file := mustCreateHandlerAvatarFile(t, userID, nil)

	rec := sendJSON(t, engine, http.MethodPut, mePath,
		fmt.Sprintf(`{"avatar_file_id":%d}`, file.ID), token)
	assertStatus(t, rec, http.StatusOK, 0)

	fields := assertProfileResponse(t, rec)
	if got := fields["avatar_url"]; got != "https://cdn.example.com/"+file.FinalKey {
		t.Fatalf("avatar_url = %v，期望公共桶地址", got)
	}
	if fields["nickname"] != "alice" {
		t.Fatalf("nickname = %v，期望不变", fields["nickname"])
	}

	user := mustReadUser(t, userID)
	if user.AvatarFileID == nil || *user.AvatarFileID != file.ID {
		t.Fatalf("数据库 avatar_file_id = %v，期望 %d", user.AvatarFileID, file.ID)
	}
	if user.Nickname != "alice" {
		t.Fatalf("只绑头像时 nickname 被改成 %q", user.Nickname)
	}
	if row := mustReadHandlerFile(t, file.ID); row.AttachedAt == nil {
		t.Fatalf("文件 %d 的 attached_at 未写入", file.ID)
	}
}

// 同时传昵称和头像：两者都生效，且是同一次请求。
func TestUserHandlerUpdateProfileNicknameAndAvatar(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")
	file := mustCreateHandlerAvatarFile(t, userID, nil)

	rec := sendJSON(t, engine, http.MethodPut, mePath,
		fmt.Sprintf(`{"nickname":"  Alice  ","avatar_file_id":%d}`, file.ID), token)
	assertStatus(t, rec, http.StatusOK, 0)

	fields := assertProfileResponse(t, rec)
	if fields["nickname"] != "Alice" {
		t.Fatalf("nickname = %v，期望 trim 后的 Alice", fields["nickname"])
	}

	user := mustReadUser(t, userID)
	if user.Nickname != "Alice" {
		t.Fatalf("数据库 nickname = %q，期望 Alice", user.Nickname)
	}
	if user.AvatarFileID == nil || *user.AvatarFileID != file.ID {
		t.Fatalf("数据库 avatar_file_id = %v，期望 %d", user.AvatarFileID, file.ID)
	}
}

// 非法文件全部拒绝，且昵称不能被写进去（同事务回滚）。
func TestUserHandlerUpdateProfileAvatarInvalid(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	attachment := mustCreateHandlerAvatarFile(t, userID, func(f *models.File) {
		f.Purpose = models.FilePurposeAttachment
	})
	pending := mustCreateHandlerAvatarFile(t, userID, func(f *models.File) {
		f.Status = models.FileStatusPending
	})

	_, otherID := registerAndLogin(t, engine, "bob")
	others := mustCreateHandlerAvatarFile(t, otherID, nil)

	cases := []struct {
		name       string
		fileID     uint
		wantStatus int
		wantCode   int
	}{
		{"他人文件", others.ID, http.StatusNotFound, 40400},
		{"attachment 用途", attachment.ID, http.StatusBadRequest, 40001},
		{"pending 状态", pending.ID, http.StatusBadRequest, 40001},
		{"不存在的文件", 999999, http.StatusNotFound, 40400},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"nickname":"hacked","avatar_file_id":%d}`, tc.fileID)
			rec := sendJSON(t, engine, http.MethodPut, mePath, body, token)
			assertStatus(t, rec, tc.wantStatus, tc.wantCode)

			if user := mustReadUser(t, userID); user.Nickname != "alice" {
				t.Fatalf("头像失败后 nickname 被写成 %q", user.Nickname)
			}
			if user := mustReadUser(t, userID); user.AvatarFileID != nil {
				t.Fatalf("头像失败后 avatar_file_id 被写成 %v", user.AvatarFileID)
			}
		})
	}
}

// 请求体两个字段都不传：既不改昵称也不改头像，按参数不合法拒绝。
func TestUserHandlerUpdateProfileEmptyBody(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPut, mePath, `{}`, token)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	if user := mustReadUser(t, userID); user.Nickname != "alice" || user.AvatarFileID != nil {
		t.Fatalf("空请求修改了资料: %+v", user)
	}
}
