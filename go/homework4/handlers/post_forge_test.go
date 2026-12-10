package handlers_test

import (
	"fmt"
	"net/http"
	"testing"
)

// 5.4：请求体里的 role/user_id 一律忽略。
// 作者更新时伪造 user_id 不能把文章过继给别人；
// 普通用户伪造 role=admin 也不能改他人文章。
func TestUpdatePostForgeFieldsIgnored(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, aliceID := registerAndLogin(t, engine, "alice")
	bobToken, bobID := registerAndLogin(t, engine, "bob")
	post := createPublishedPost(t, engine, aliceToken, "标题", "正文")

	// 作者携带伪造 user_id 更新：200，但文章仍属于 alice。
	body := fmt.Sprintf(`{"title":"作者改标题","user_id":%d}`, bobID)
	rec := sendJSON(t, engine, http.MethodPut, fmt.Sprintf("/api/v1/posts/%d", post.ID), body, aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)

	var updated postBody
	decodeData(t, rec, &updated)
	if updated.UserID != aliceID {
		t.Fatalf("更新后 user_id = %d，期望仍为作者 %d", updated.UserID, aliceID)
	}
	if updated.Title != "作者改标题" {
		t.Fatalf("更新后 title = %q，期望 %q", updated.Title, "作者改标题")
	}

	// 普通用户伪造 role=admin 改他人文章：仍按非作者处理，403。
	body = `{"title":"冒充管理员","role":"admin"}`
	rec = sendJSON(t, engine, http.MethodPut, fmt.Sprintf("/api/v1/posts/%d", post.ID), body, bobToken)
	resp := assertStatus(t, rec, http.StatusForbidden, 40300)
	if resp.Message == "" {
		t.Fatal("403 响应缺少 message")
	}

	// 删除同理：伪造 role 不能删他人文章。
	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/posts/%d", post.ID), `{"role":"admin"}`, bobToken)
	assertStatus(t, rec, http.StatusForbidden, 40300)
}
