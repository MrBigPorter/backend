package handlers_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"
)

// 9.6：文件仓库查询报错时头像绑定必须 500，响应不含 SQL/错误细节，
// 且昵称与头像都不能被半截写入；故障移除后同一请求恢复成功。
func TestUserHandlerAvatarFileRepoUnavailableThenRecovers(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")
	file := mustCreateHandlerAvatarFile(t, userID, nil)

	const name = "test:fail_files_query"
	forced := errors.New("files db down")
	if err := conn.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "files" {
			tx.AddError(forced)
		}
	}); err != nil {
		t.Fatalf("注册文件查询故障回调失败: %v", err)
	}

	body := fmt.Sprintf(`{"nickname":"Alice","avatar_file_id":%d}`, file.ID)
	rec := sendJSON(t, engine, http.MethodPut, mePath, body, token)
	resp := assertStatus(t, rec, http.StatusInternalServerError, 50000)
	for _, leak := range []string{"files db down", "sql", "SELECT", "files"} {
		if strings.Contains(resp.Message, leak) {
			t.Fatalf("响应泄露内部细节 %q: %q", leak, resp.Message)
		}
	}

	user := mustReadUser(t, userID)
	if user.Nickname != "alice" || user.AvatarFileID != nil {
		t.Fatalf("文件仓库故障后发生半截写入: nickname=%q avatar=%v", user.Nickname, user.AvatarFileID)
	}

	// 读 files 表也会命中故障回调，先移除再检查失败请求没有绑定文件。
	if err := conn.Callback().Query().Remove(name); err != nil {
		t.Fatalf("移除故障回调失败: %v", err)
	}
	if row := mustReadHandlerFile(t, file.ID); row.AttachedAt != nil {
		t.Fatalf("文件 %d 在失败请求后被绑定: %v", file.ID, row.AttachedAt)
	}

	rec = sendJSON(t, engine, http.MethodPut, mePath, body, token)
	assertStatus(t, rec, http.StatusOK, 0)
	user = mustReadUser(t, userID)
	if user.Nickname != "Alice" || user.AvatarFileID == nil || *user.AvatarFileID != file.ID {
		t.Fatalf("故障恢复后未成功绑定: nickname=%q avatar=%v", user.Nickname, user.AvatarFileID)
	}
}

// 9.6：鉴权查询数据库失败时受保护接口返回 503（不能伪装成 401），
// 故障移除后同一个 token 立即恢复 200。
func TestUserHandlerAuthDatabaseFailureThenRecovers(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	const name = "test:fail_users_query"
	forced := errors.New("users db down")
	if err := conn.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(forced)
		}
	}); err != nil {
		t.Fatalf("注册用户查询故障回调失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Callback().Query().Remove(name) })

	rec := sendJSON(t, engine, http.MethodGet, mePath, "", token)
	resp := assertStatus(t, rec, http.StatusServiceUnavailable, 50301)
	for _, leak := range []string{"users db down", "sql", "closed"} {
		if strings.Contains(resp.Message, leak) {
			t.Fatalf("响应泄露内部细节 %q: %q", leak, resp.Message)
		}
	}

	if err := conn.Callback().Query().Remove(name); err != nil {
		t.Fatalf("移除故障回调失败: %v", err)
	}

	rec = sendJSON(t, engine, http.MethodGet, mePath, "", token)
	assertStatus(t, rec, http.StatusOK, 0)
	if fields := assertProfileResponse(t, rec); fields["username"] != "alice" {
		t.Fatalf("恢复后 username = %v，期望 alice", fields["username"])
	}
}

// 9.6：bcrypt 极端输入（10KB 密码、超过 72 字节的多字节密码）一律按 400
// 拒绝，不能因为 bcrypt 错误变成 500。
func TestUserHandlerPasswordExtremes(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	huge := strings.Repeat("a", 10000)
	loginBody := fmt.Sprintf(`{"account":"alice","password":%q}`, huge)

	// 登录：超过 72 字节的密码在进 bcrypt 前按参数不合法拒绝，
	// 响应不暴露长度规则或 bcrypt 细节。
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/login", loginBody, "")
	resp := assertStatus(t, rec, http.StatusBadRequest, 40000)
	for _, leak := range []string{"bcrypt", "72", "bytes"} {
		if strings.Contains(strings.ToLower(resp.Message), leak) {
			t.Fatalf("登录响应泄露密码规则 %q: %q", leak, resp.Message)
		}
	}

	// 注册：超长密码在 service 校验阶段就被拒绝。
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/register",
		fmt.Sprintf(`{"username":"huge","email":"huge@example.com","password":%q}`, huge), "")
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	// 改密：旧密码超长按旧密码错误 400；新密码超长按参数不合法 400。
	rec = sendJSON(t, engine, http.MethodPut, mePasswordPath,
		fmt.Sprintf(`{"old_password":%q,"new_password":"newsecret123"}`, huge), token)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	rec = sendJSON(t, engine, http.MethodPut, mePasswordPath,
		fmt.Sprintf(`{"old_password":"secret123","new_password":%q}`, huge), token)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	// 25 个汉字 = 75 字节：按字节而不是字符判断上限，同样 400。
	mb := strings.Repeat("密", 25)
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/login",
		fmt.Sprintf(`{"account":"alice","password":%q}`, mb), "")
	assertStatus(t, rec, http.StatusBadRequest, 40000)
}
