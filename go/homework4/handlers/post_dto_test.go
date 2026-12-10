package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"blog/models"
)

// jsonString 从 map[string]json.RawMessage 里取字符串字段。
func jsonString(t *testing.T, fields map[string]json.RawMessage, key string) string {
	t.Helper()

	raw, ok := fields[key]
	if !ok {
		t.Fatalf("缺少字段 %q: %v", key, fields)
	}
	var got string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("字段 %q 不是字符串: %v", key, err)
	}
	return got
}

// 迭代 4 / 5.3：文章详情 11 字段、列表摘要 10 字段，作者昵称与头像实时读取。
// 先改昵称并绑定头像，再依次检查公开详情/列表、作者详情/列表、热门，
// 确认每个入口都带上最新的 nickname/avatar_url。
func TestPostDTOAuthorNicknameAndAvatar(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")
	published := createPublishedPost(t, engine, token, "标题", "正文")

	// 直接插入一条 ready 的 avatar 文件，再通过资料更新接口绑定。
	file := models.File{
		UserID:       userID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusReady,
		IncomingKey:  fmt.Sprintf("incoming/%d.png", userID),
		FinalBucket:  "blog-public",
		FinalKey:     fmt.Sprintf("avatars/%d/%d.png", userID, userID),
		OriginalName: "a.png",
		ContentType:  "image/png",
		SizeBytes:    70,
	}
	if err := conn.Create(&file).Error; err != nil {
		t.Fatalf("插入头像文件失败: %v", err)
	}

	body := fmt.Sprintf(`{"nickname":"Alice 新昵称","avatar_file_id":%d}`, file.ID)
	rec := sendJSON(t, engine, http.MethodPut, "/api/v1/users/me", body, token)
	assertStatus(t, rec, http.StatusOK, 0)

	const wantNickname = "Alice 新昵称"
	wantAvatar := "https://cdn.example.com/" + file.FinalKey

	// 公开详情：11 字段。
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", published.ID), "", "")
	resp := parseRaw(t, rec)
	var detail map[string]json.RawMessage
	if err := json.Unmarshal(resp.Data, &detail); err != nil {
		t.Fatalf("解析详情失败: %v", err)
	}
	if len(detail) != 11 {
		t.Fatalf("详情字段数 = %d, want 11: %v", len(detail), detail)
	}
	if got := jsonString(t, detail, "nickname"); got != wantNickname {
		t.Fatalf("详情 nickname = %q, want %q", got, wantNickname)
	}
	if got := jsonString(t, detail, "avatar_url"); got != wantAvatar {
		t.Fatalf("详情 avatar_url = %q, want %q", got, wantAvatar)
	}
	for _, k := range []string{"email", "role", "avatar_file_id", "deleted_at", "password"} {
		if _, ok := detail[k]; ok {
			t.Fatalf("详情泄露了内部字段 %q: %v", k, detail)
		}
	}

	// 公开列表：10 字段，不含 content，作者字段是同一个值。
	env := getList(t, engine, "/api/v1/posts")
	if len(env.Items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(env.Items))
	}
	if env.Items[0].Nickname != wantNickname || env.Items[0].AvatarURL != wantAvatar {
		t.Fatalf("列表作者字段 = (%q, %q), want (%q, %q)",
			env.Items[0].Nickname, env.Items[0].AvatarURL, wantNickname, wantAvatar)
	}

	// 作者详情：11 字段，作者字段一致。
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/users/me/posts/%d", published.ID), "", token)
	resp = parseRaw(t, rec)
	var authorDetail map[string]json.RawMessage
	if err := json.Unmarshal(resp.Data, &authorDetail); err != nil {
		t.Fatalf("解析作者详情失败: %v", err)
	}
	if len(authorDetail) != 11 {
		t.Fatalf("作者详情字段数 = %d, want 11: %v", len(authorDetail), authorDetail)
	}
	if got := jsonString(t, authorDetail, "nickname"); got != wantNickname {
		t.Fatalf("作者详情 nickname = %q, want %q", got, wantNickname)
	}
	if got := jsonString(t, authorDetail, "avatar_url"); got != wantAvatar {
		t.Fatalf("作者详情 avatar_url = %q, want %q", got, wantAvatar)
	}

	// 作者列表：10 字段。
	authorEnv := getListAs(t, engine, "/api/v1/users/me/posts", token)
	if len(authorEnv.Items) != 1 {
		t.Fatalf("作者列表 len(items) = %d, want 1", len(authorEnv.Items))
	}
	if authorEnv.Items[0].Nickname != wantNickname || authorEnv.Items[0].AvatarURL != wantAvatar {
		t.Fatalf("作者列表作者字段 = (%q, %q), want (%q, %q)",
			authorEnv.Items[0].Nickname, authorEnv.Items[0].AvatarURL, wantNickname, wantAvatar)
	}

	// 热门：10 字段。
	hot := getHot(t, engine, "/api/v1/posts/hot")
	if len(hot.Items) != 1 {
		t.Fatalf("热门 len(items) = %d, want 1", len(hot.Items))
	}
	if hot.Items[0].Nickname != wantNickname || hot.Items[0].AvatarURL != wantAvatar {
		t.Fatalf("热门作者字段 = (%q, %q), want (%q, %q)",
			hot.Items[0].Nickname, hot.Items[0].AvatarURL, wantNickname, wantAvatar)
	}
}
