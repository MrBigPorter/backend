package handlers_test

// 9.1 权限矩阵：通过真实 router 验收普通用户与管理员对文章接口的边界。
// 约定：
//   - 已发布文章对非作者 403；
//   - 草稿对非作者 404，不通过状态码泄露草稿是否存在；
//   - admin 可改删他人文章（含草稿），自身不改文章归属与状态；
//   - 不存在/已软删文章对 admin 仍是 404。

import (
	"fmt"
	"net/http"
	"testing"
)

func TestPostPermissionMatrix(t *testing.T) {
	engine, conn := newTestEngine(t)
	aliceToken, aliceID := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	adminToken, _ := registerAdmin(t, engine, conn, "admin")

	postPath := func(id uint) string { return fmt.Sprintf("/api/v1/posts/%d", id) }
	minePath := func(id uint) string { return fmt.Sprintf("/api/v1/users/me/posts/%d", id) }

	t.Run("普通用户改删他人已发布文章 403", func(t *testing.T) {
		post := createPublishedPost(t, engine, aliceToken, "已发布", "正文")

		assertStatus(t, sendJSON(t, engine, http.MethodPut, postPath(post.ID),
			`{"title":"冒充改"}`, bobToken), http.StatusForbidden, 40300)
		assertStatus(t, sendJSON(t, engine, http.MethodDelete, postPath(post.ID),
			"", bobToken), http.StatusForbidden, 40300)

		// 文章内容和状态都没被改。
		rec := sendJSON(t, engine, http.MethodGet, postPath(post.ID), "", "")
		var got postBody
		decodeData(t, rec, &got)
		if got.Title != "已发布" || got.Status != "published" {
			t.Fatalf("越权后文章被改: title=%q status=%q", got.Title, got.Status)
		}
	})

	t.Run("普通用户改删他人草稿 404 不暴露存在性", func(t *testing.T) {
		draft := createDraftPost(t, engine, aliceToken, "草稿", "草稿正文")

		assertStatus(t, sendJSON(t, engine, http.MethodPut, postPath(draft.ID),
			`{"title":"探测"}`, bobToken), http.StatusNotFound, 40400)
		assertStatus(t, sendJSON(t, engine, http.MethodDelete, postPath(draft.ID),
			"", bobToken), http.StatusNotFound, 40400)

		// 草稿仍在，标题没被改。
		rec := sendJSON(t, engine, http.MethodGet, minePath(draft.ID), "", aliceToken)
		assertStatus(t, rec, http.StatusOK, 0)
		var got postBody
		decodeData(t, rec, &got)
		if got.Title != "草稿" || got.Status != "draft" {
			t.Fatalf("草稿被越权修改: title=%q status=%q", got.Title, got.Status)
		}
	})

	t.Run("管理员更新他人草稿 200 且保持 draft", func(t *testing.T) {
		draft := createDraftPost(t, engine, aliceToken, "草稿标题", "草稿正文")

		rec := sendJSON(t, engine, http.MethodPut, postPath(draft.ID),
			`{"title":"管理员改草稿"}`, adminToken)
		assertStatus(t, rec, http.StatusOK, 0)

		var got postBody
		decodeData(t, rec, &got)
		if got.Title != "管理员改草稿" || got.Status != "draft" || got.UserID != aliceID {
			t.Fatalf("管理员改草稿结果不对: title=%q status=%q user_id=%d",
				got.Title, got.Status, got.UserID)
		}

		// 响应不能带出内部字段或凭据。
		var fields map[string]any
		decodeData(t, rec, &fields)
		for _, k := range []string{"email", "role", "password", "avatar_file_id", "deleted_at"} {
			if _, ok := fields[k]; ok {
				t.Fatalf("管理员更新响应泄露字段 %q: %+v", k, fields)
			}
		}
	})

	t.Run("管理员删除他人草稿后作者也不可见", func(t *testing.T) {
		draft := createDraftPost(t, engine, aliceToken, "待删草稿", "草稿正文")

		assertStatus(t, sendJSON(t, engine, http.MethodDelete, postPath(draft.ID),
			"", adminToken), http.StatusOK, 0)
		assertStatus(t, sendJSON(t, engine, http.MethodGet, minePath(draft.ID),
			"", aliceToken), http.StatusNotFound, 40400)
		assertStatus(t, sendJSON(t, engine, http.MethodGet, postPath(draft.ID),
			"", ""), http.StatusNotFound, 40400)
	})

	t.Run("管理员改删他人已发布文章 200", func(t *testing.T) {
		post := createPublishedPost(t, engine, aliceToken, "待管理", "正文")

		rec := sendJSON(t, engine, http.MethodPut, postPath(post.ID),
			`{"content":"管理员改正文"}`, adminToken)
		assertStatus(t, rec, http.StatusOK, 0)
		var got postBody
		decodeData(t, rec, &got)
		if got.Content != "管理员改正文" || got.Status != "published" || got.UserID != aliceID {
			t.Fatalf("管理员改发布文章结果不对: content=%q status=%q user_id=%d",
				got.Content, got.Status, got.UserID)
		}

		assertStatus(t, sendJSON(t, engine, http.MethodDelete, postPath(post.ID),
			"", adminToken), http.StatusOK, 0)
		assertStatus(t, sendJSON(t, engine, http.MethodGet, postPath(post.ID),
			"", ""), http.StatusNotFound, 40400)
	})

	t.Run("管理员改删不存在或已软删文章 404", func(t *testing.T) {
		assertStatus(t, sendJSON(t, engine, http.MethodPut, "/api/v1/posts/999999",
			`{"title":"x"}`, adminToken), http.StatusNotFound, 40400)
		assertStatus(t, sendJSON(t, engine, http.MethodDelete, "/api/v1/posts/999999",
			"", adminToken), http.StatusNotFound, 40400)

		post := createPublishedPost(t, engine, aliceToken, "重复删除", "正文")
		assertStatus(t, sendJSON(t, engine, http.MethodDelete, postPath(post.ID),
			"", adminToken), http.StatusOK, 0)
		assertStatus(t, sendJSON(t, engine, http.MethodPut, postPath(post.ID),
			`{"title":"复活"}`, adminToken), http.StatusNotFound, 40400)
		assertStatus(t, sendJSON(t, engine, http.MethodDelete, postPath(post.ID),
			"", adminToken), http.StatusNotFound, 40400)
	})
}
