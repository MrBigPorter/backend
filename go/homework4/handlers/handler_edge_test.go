package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"blog/models"
)

// 公开读接口不挂 RequireAuth：带坏 token 也应正常返回，而不是 401。
func TestPublicReadIgnoresBadToken(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "title", "content")
	createCommentByToken(t, engine, token, post.ID, "hello")

	paths := []string{
		"/api/v1/posts",
		fmt.Sprintf("/api/v1/posts/%d", post.ID),
		commentPath(post.ID),
	}

	for _, path := range paths {
		rec := sendJSON(t, engine, http.MethodGet, path, "", "not-a-valid-token")
		assertStatus(t, rec, http.StatusOK, 0)
	}
}

// 请求体里的 user_id / post_id / status / username 都是伪造字段：
// 作者取自 token，文章取自路径，status 固定 approved，响应也不暴露 status。
func TestCreateCommentIgnoresForgedFields(t *testing.T) {
	engine, conn := newTestEngine(t)
	aliceToken, aliceID := registerAndLogin(t, engine, "alice")
	bobToken, bobID := registerAndLogin(t, engine, "bob")
	post := createPostByToken(t, engine, aliceToken, "title", "content")
	otherPost := createPostByToken(t, engine, bobToken, "other", "content")

	body := fmt.Sprintf(
		`{"content":"hello","user_id":%d,"post_id":%d,"status":"approved","username":"bob"}`,
		bobID, otherPost.ID,
	)
	rec := sendJSON(t, engine, http.MethodPost, commentPath(post.ID), body, aliceToken)
	resp := assertStatus(t, rec, http.StatusCreated, 0)

	var comment commentBody
	if err := json.Unmarshal(resp.Data, &comment); err != nil {
		t.Fatalf("解析评论失败: %v", err)
	}
	if comment.UserID != aliceID {
		t.Fatalf("user_id = %d, 期望取自 token 的 %d（伪造的 %d 应被忽略）", comment.UserID, aliceID, bobID)
	}
	if comment.PostID != post.ID {
		t.Fatalf("post_id = %d, 期望取自路径的 %d（伪造的 %d 应被忽略）", comment.PostID, post.ID, otherPost.ID)
	}
	if comment.Username != "alice" {
		t.Fatalf("username = %q, 期望 alice", comment.Username)
	}
	assertCommentFields(t, resp.Data, models.CommentStatusPending)

	// 迭代 4 / 6.1：落库状态必须是服务端默认的 pending，不能听请求体里的 approved。
	var raw models.Comment
	if err := conn.First(&raw, comment.ID).Error; err != nil {
		t.Fatalf("查询评论失败: %v", err)
	}
	if raw.Status != models.CommentStatusPending {
		t.Fatalf("status = %q, 期望 pending", raw.Status)
	}
}

// 重新登录后旧 token 失效：评论接口同样 401。
func TestCommentHandlerOldToken(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "title", "content")

	oldToken, _ := loginToken(t, engine, "alice")
	newToken, _ := loginToken(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPost, commentPath(post.ID), `{"content":"hi"}`, oldToken)
	assertStatus(t, rec, http.StatusUnauthorized, 40100)

	rec = sendJSON(t, engine, http.MethodPost, commentPath(post.ID), `{"content":"hi"}`, newToken)
	assertStatus(t, rec, http.StatusCreated, 0)
}

// 写接口在数据库故障时 500：只破坏 comments 表，users 正常，鉴权才会放行到 handler。
func TestCommentHandlerInternalError(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "title", "content")
	comment := createCommentByToken(t, engine, token, post.ID, "hi")

	if err := conn.Exec("ALTER TABLE comments RENAME TO comments_broken").Error; err != nil {
		t.Fatalf("重命名 comments 表失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("ALTER TABLE comments_broken RENAME TO comments")
	})

	rec := sendJSON(t, engine, http.MethodPost, commentPath(post.ID), `{"content":"hi"}`, token)
	resp := assertStatus(t, rec, http.StatusInternalServerError, 50000)
	if resp.Message != "服务器内部错误" {
		t.Fatalf("message = %q, 期望统一文案 服务器内部错误", resp.Message)
	}

	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/comments/%d", comment.ID), "", token)
	assertStatus(t, rec, http.StatusInternalServerError, 50000)
}

// 公开读评论在数据库断开时 500，不能伪装成 404。
func TestListCommentsHandlerInternalError(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "title", "content")

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试数据库失败: %v", err)
	}

	rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	assertStatus(t, rec, http.StatusInternalServerError, 50000)
}

// 文章写接口在数据库故障时 500（读接口已由 TestPostHandlerReadInternalError 覆盖）。
func TestPostWriteInternalError(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	created := createPostByToken(t, engine, token, "title", "content")

	if err := conn.Exec("ALTER TABLE posts RENAME TO posts_broken").Error; err != nil {
		t.Fatalf("重命名 posts 表失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("ALTER TABLE posts_broken RENAME TO posts")
	})

	path := fmt.Sprintf("/api/v1/posts/%d", created.ID)

	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", `{"title":"x","content":"y"}`, token)
	resp := assertStatus(t, rec, http.StatusInternalServerError, 50000)
	if resp.Message != "服务器内部错误" {
		t.Fatalf("message = %q, 期望统一文案 服务器内部错误", resp.Message)
	}

	rec = sendJSON(t, engine, http.MethodPut, path, `{"title":"x"}`, token)
	assertStatus(t, rec, http.StatusInternalServerError, 50000)

	rec = sendJSON(t, engine, http.MethodDelete, path, "", token)
	assertStatus(t, rec, http.StatusInternalServerError, 50000)

	// 发布走的是条件 UPDATE，鉴权已通过，数据库故障必须是 500 而不是 404/403。
	rec = sendJSON(t, engine, http.MethodPatch, path+"/publish", "", token)
	assertStatus(t, rec, http.StatusInternalServerError, 50000)
}
