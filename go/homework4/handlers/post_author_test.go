// package handlers_test：tasks 4.2 / 4.3 的 TDD 测试。
//
// 写这份测试时 handlers（Publish/ListMine/GetMine）和路由还没实现，
// 预期先红；实现后应全绿。测试只走 HTTP，不依赖内部函数名。
package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// authorPost 对应 4.1 之后的完整文章视图（9 字段）。
// 单独定义而不改 postBody：现有 7 字段用例要等 4.1/4.5 一起升级，
// 这里先把作者入口的契约钉死。
type authorPost struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Status    string    `json:"status"`
	ViewCount int64     `json:"view_count"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// createPostWithStatus 显式指定状态创建文章，返回响应里的文章视图。
// 只用到 ID 与状态；4.1 之前响应没有 status 字段，解码后为零值，不影响夹具。
func createPostWithStatus(t *testing.T, engine *gin.Engine, token, title, content, status string) authorPost {
	t.Helper()

	body, err := json.Marshal(map[string]string{
		"title": title, "content": content, "status": status,
	})
	if err != nil {
		t.Fatalf("构造请求体失败: %v", err)
	}
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", string(body), token)
	assertStatus(t, rec, http.StatusCreated, 0)

	var post authorPost
	decodeData(t, rec, &post)
	if post.ID == 0 {
		t.Fatalf("创建文章后没有 id: %s", rec.Body.String())
	}
	return post
}

func createDraftPost(t *testing.T, engine *gin.Engine, token, title, content string) authorPost {
	t.Helper()
	return createPostWithStatus(t, engine, token, title, content, models.PostStatusDraft)
}

func createPublishedPost(t *testing.T, engine *gin.Engine, token, title, content string) authorPost {
	t.Helper()
	return createPostWithStatus(t, engine, token, title, content, models.PostStatusPublished)
}

// postStatusInDB 直接读库拿状态，避免把 Publish 的断言绑在作者详情路由上。
func postStatusInDB(t *testing.T, conn *gorm.DB, id uint) string {
	t.Helper()

	var p models.Post
	if err := conn.Where("id = ?", id).First(&p).Error; err != nil {
		t.Fatalf("读取文章 %d 失败: %v", id, err)
	}
	return p.Status
}

// countPostQueries 统计一次请求期间对 posts 表的 SELECT 次数。
// 鉴权中间件会查 users 表，不在统计范围内，所以「id 非法不查库」
// 可以只断言 posts 的增量。
func countPostQueries(t *testing.T, conn *gorm.DB) *atomic.Int64 {
	t.Helper()

	var n atomic.Int64
	const name = "test:count_posts_queries"
	conn.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "posts" {
			n.Add(1)
		}
	})
	t.Cleanup(func() { _ = conn.Callback().Query().Remove(name) })
	return &n
}

// assertNoPostQuery 断言一次请求没有触发 posts 查询。
func assertNoPostQuery(t *testing.T, n *atomic.Int64, before int64) {
	t.Helper()
	if after := n.Load(); after != before {
		t.Fatalf("非法 id 不应查询数据库，posts 查询次数 %d → %d", before, after)
	}
}

// ---------------------------------------------------------------------------
// 4.2 Publish
// ---------------------------------------------------------------------------

func TestPublishPostHandlerSuccess(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	draft := createDraftPost(t, engine, token, "待发布", "正文")
	path := fmt.Sprintf("/api/v1/posts/%d/publish", draft.ID)

	// 发布前：公开详情看不到草稿。
	rec := sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", draft.ID), "", "")
	assertStatus(t, rec, http.StatusNotFound, 40400)
	if got := postStatusInDB(t, conn, draft.ID); got != models.PostStatusDraft {
		t.Fatalf("发布前 DB status = %q, 期望 draft", got)
	}

	// 作者发布 → 200/0。
	rec = sendJSON(t, engine, http.MethodPatch, path, "", token)
	assertStatus(t, rec, http.StatusOK, 0)
	if got := postStatusInDB(t, conn, draft.ID); got != models.PostStatusPublished {
		t.Fatalf("发布后 DB status = %q, 期望 published", got)
	}

	// 发布后：公开详情可见，状态为 published。
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", draft.ID), "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var publicPost authorPost
	decodeData(t, rec, &publicPost)
	if publicPost.Status != models.PostStatusPublished {
		t.Fatalf("公开详情 status = %q, 期望 published", publicPost.Status)
	}

	// 重复发布幂等：仍 200/0，状态不变。
	rec = sendJSON(t, engine, http.MethodPatch, path, "", token)
	assertStatus(t, rec, http.StatusOK, 0)
	if got := postStatusInDB(t, conn, draft.ID); got != models.PostStatusPublished {
		t.Fatalf("重复发布后 DB status = %q, 期望 published", got)
	}
}

func TestPublishPostHandlerVisibility(t *testing.T) {
	engine, conn := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")

	// 非作者发布草稿 → 404，且不改变状态。
	draft := createDraftPost(t, engine, aliceToken, "alice 的草稿", "秘密")
	rec := sendJSON(t, engine, http.MethodPatch, fmt.Sprintf("/api/v1/posts/%d/publish", draft.ID), "", bobToken)
	resp := assertStatus(t, rec, http.StatusNotFound, 40400)
	if strings.Contains(rec.Body.String(), "alice 的草稿") {
		t.Fatalf("404 响应泄露了草稿标题: %s", rec.Body.String())
	}
	_ = resp

	if got := postStatusInDB(t, conn, draft.ID); got != models.PostStatusDraft {
		t.Fatalf("非作者发布后草稿 status = %q, 期望仍是 draft", got)
	}

	// 非作者发布已发布文章 → 403/无权限。
	published := createPublishedPost(t, engine, aliceToken, "alice 已发布", "公开内容")
	rec = sendJSON(t, engine, http.MethodPatch, fmt.Sprintf("/api/v1/posts/%d/publish", published.ID), "", bobToken)
	resp = assertStatus(t, rec, http.StatusForbidden, 40300)
	if resp.Message != "无权限" {
		t.Fatalf("message = %q, 期望 无权限", resp.Message)
	}

	// 不存在 → 404。
	rec = sendJSON(t, engine, http.MethodPatch, "/api/v1/posts/999999/publish", "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)

	// 已软删除 → 404。
	toDelete := createPublishedPost(t, engine, aliceToken, "待删除", "内容")
	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/posts/%d", toDelete.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)
	rec = sendJSON(t, engine, http.MethodPatch, fmt.Sprintf("/api/v1/posts/%d/publish", toDelete.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)
}

func TestPublishPostHandlerAuth(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	draft := createDraftPost(t, engine, token, "鉴权", "内容")
	path := fmt.Sprintf("/api/v1/posts/%d/publish", draft.ID)

	for _, tc := range []struct {
		name  string
		token string
	}{
		{"无 token", ""},
		{"坏 token", "not-a-jwt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPatch, path, "", tc.token)
			resp := assertStatus(t, rec, http.StatusUnauthorized, 40100)
			if resp.Message != "登录已失效，请重新登录" {
				t.Fatalf("message = %q, 期望统一文案", resp.Message)
			}
		})
	}

	// 鉴权失败后状态必须保持不变。
	if got := postStatusInDB(t, conn, draft.ID); got != models.PostStatusDraft {
		t.Fatalf("鉴权失败后 status = %q, 期望 draft", got)
	}
}

func TestPublishPostHandlerInvalidIDNoQuery(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	counts := countPostQueries(t, conn)

	for _, id := range []string{"0", "-1", "abc", "99999999999999999999"} {
		t.Run(id, func(t *testing.T) {
			before := counts.Load()
			rec := sendJSON(t, engine, http.MethodPatch, "/api/v1/posts/"+id+"/publish", "", token)
			assertStatus(t, rec, http.StatusBadRequest, 40000)
			assertNoPostQuery(t, counts, before)
		})
	}
}

// ---------------------------------------------------------------------------
// 4.2 ListMine
// ---------------------------------------------------------------------------

func TestListMineHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, aliceID := registerAndLogin(t, engine, "alice")

	// 空列表必须是 []，不是 null。
	empty := getListAs(t, engine, "/api/v1/users/me/posts", aliceToken)
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Fatalf("空作者列表 items = %#v, 期望 []", empty.Items)
	}
	if empty.Total != 0 {
		t.Fatalf("空作者列表 total = %d, 期望 0", empty.Total)
	}

	a := createDraftPost(t, engine, aliceToken, "草稿 A", "a")
	b := createPublishedPost(t, engine, aliceToken, "已发布 B", "b")
	c := createDraftPost(t, engine, aliceToken, "草稿 C", "c")

	// 他人的文章与已删除文章都不能出现。
	bobToken, _ := registerAndLogin(t, engine, "bob")
	createPublishedPost(t, engine, bobToken, "bob 的文章", "bob")

	deleted := createPublishedPost(t, engine, aliceToken, "待删除 D", "d")
	rec := sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/posts/%d", deleted.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)

	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/users/me/posts", "", aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)

	var env listEnvelope
	decodeData(t, rec, &env)
	wantOrder := []uint{c.ID, b.ID, a.ID} // created_at DESC, id DESC
	if env.Total != int64(len(wantOrder)) {
		t.Fatalf("作者列表 total = %d, 期望 %d: %+v", env.Total, len(wantOrder), env)
	}
	if len(env.Items) != len(wantOrder) {
		t.Fatalf("作者列表长度 = %d, 期望 %d: %+v", len(env.Items), len(wantOrder), env.Items)
	}
	for i, want := range wantOrder {
		if env.Items[i].ID != want {
			t.Fatalf("第 %d 条 id = %d, 期望 %d（倒序）", i, env.Items[i].ID, want)
		}
		if env.Items[i].UserID != aliceID || env.Items[i].Username != "alice" {
			t.Fatalf("第 %d 条作者 = %d/%q, 期望 %d/alice", i, env.Items[i].UserID, env.Items[i].Username, aliceID)
		}
		if env.Items[i].Status != models.PostStatusDraft && env.Items[i].Status != models.PostStatusPublished {
			t.Fatalf("第 %d 条 status = %q, 期望 draft 或 published", i, env.Items[i].Status)
		}
	}

	// 列表是摘要：不能带 content，但要有 status/view_count。
	var raw struct {
		Items []map[string]any `json:"items"`
	}
	decodeData(t, rec, &raw)
	for i, item := range raw.Items {
		if _, ok := item["content"]; ok {
			t.Fatalf("第 %d 条作者列表项不应包含 content: %+v", i, item)
		}
		if _, ok := item["status"]; !ok {
			t.Fatalf("第 %d 条作者列表项缺少 status: %+v", i, item)
		}
		if _, ok := item["view_count"]; !ok {
			t.Fatalf("第 %d 条作者列表项缺少 view_count: %+v", i, item)
		}
	}
}

// 3.11：非法分页在 handler 层直接 400，不查 posts 表；未登录仍优先 401。
func TestListMineHandlerInvalidParams(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	counts := countPostQueries(t, conn)

	for _, path := range []string{
		"/api/v1/users/me/posts?page=abc",
		"/api/v1/users/me/posts?size=1.5",
	} {
		t.Run(path, func(t *testing.T) {
			before := counts.Load()
			rec := sendJSON(t, engine, http.MethodGet, path, "", token)
			assertStatus(t, rec, http.StatusBadRequest, 40000)
			assertNoPostQuery(t, counts, before)
		})
	}
}

func TestListMineHandlerRequiresAuth(t *testing.T) {
	engine, _ := newTestEngine(t)

	for _, tc := range []struct {
		name  string
		token string
	}{
		{"无 token", ""},
		{"坏 token", "not-a-jwt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodGet, "/api/v1/users/me/posts", "", tc.token)
			resp := assertStatus(t, rec, http.StatusUnauthorized, 40100)
			if resp.Message != "登录已失效，请重新登录" {
				t.Fatalf("message = %q, 期望统一文案", resp.Message)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 4.2 GetMine
// ---------------------------------------------------------------------------

func TestGetMineHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")

	draft := createDraftPost(t, engine, aliceToken, "我的草稿", "草稿正文")
	path := fmt.Sprintf("/api/v1/users/me/posts/%d", draft.ID)

	// 作者看自己的草稿：200，内容完整，status=draft，view_count=0。
	rec := sendJSON(t, engine, http.MethodGet, path, "", aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)
	var got authorPost
	decodeData(t, rec, &got)
	if got.Title != "我的草稿" || got.Content != "草稿正文" {
		t.Fatalf("草稿详情内容不完整: %+v", got)
	}
	if got.Status != models.PostStatusDraft {
		t.Fatalf("草稿 status = %q, 期望 draft", got.Status)
	}
	if got.ViewCount != 0 {
		t.Fatalf("草稿 view_count = %d, 期望 0", got.ViewCount)
	}

	// 响应必须正好 12 个键（4.1 的契约 + 迭代 4 的昵称头像 + 迭代 5 的标签）。
	var fields map[string]any
	decodeData(t, rec, &fields)
	wantKeys := []string{
		"id", "title", "content", "user_id", "username", "nickname", "avatar_url",
		"status", "view_count", "tags", "created_at", "updated_at",
	}
	if len(fields) != len(wantKeys) {
		t.Fatalf("作者详情字段数 = %d, 期望 %d, 实际: %+v", len(fields), len(wantKeys), fields)
	}
	for _, k := range wantKeys {
		if _, ok := fields[k]; !ok {
			t.Fatalf("作者详情缺少字段 %q: %+v", k, fields)
		}
	}

	// 作者看自己的已发布文章：200，status=published，有 view_count。
	published := createPublishedPost(t, engine, aliceToken, "我的已发布", "公开正文")
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/users/me/posts/%d", published.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)
	decodeData(t, rec, &got)
	if got.Status != models.PostStatusPublished || got.Content != "公开正文" {
		t.Fatalf("已发布详情 = %+v, 期望 status=published 且内容完整", got)
	}

	// 看他人文章：一律 404，且不泄露标题/内容。
	for _, id := range []uint{draft.ID, published.ID} {
		rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/users/me/posts/%d", id), "", bobToken)
		assertStatus(t, rec, http.StatusNotFound, 40400)
		body := rec.Body.String()
		if strings.Contains(body, "我的草稿") || strings.Contains(body, "草稿正文") ||
			strings.Contains(body, "我的已发布") || strings.Contains(body, "公开正文") {
			t.Fatalf("他人文章 404 泄露了内容: %s", body)
		}
	}

	// 不存在 / 已删除 → 404。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/users/me/posts/999999", "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)

	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/posts/%d", published.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/users/me/posts/%d", published.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)

	// 公开详情带作者 token 仍看不到草稿（公开语义不因身份改变）。
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", draft.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)
}

func TestGetMineHandlerRequiresAuth(t *testing.T) {
	engine, _ := newTestEngine(t)

	for _, tc := range []struct {
		name  string
		token string
	}{
		{"无 token", ""},
		{"坏 token", "not-a-jwt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodGet, "/api/v1/users/me/posts/1", "", tc.token)
			assertStatus(t, rec, http.StatusUnauthorized, 40100)
		})
	}
}

// ---------------------------------------------------------------------------
// 4.2 非法 id 一律 400 且不查 posts（PUT / DELETE / 作者详情 / 公开详情）
// ---------------------------------------------------------------------------

func TestPostHandlerInvalidIDNoQuery(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	counts := countPostQueries(t, conn)

	ids := []string{"0", "-1", "abc", "99999999999999999999"}

	requests := []struct {
		name   string
		method string
		path   func(id string) string
		body   string
		token  string
	}{
		{"作者详情", http.MethodGet, func(id string) string { return "/api/v1/users/me/posts/" + id }, "", token},
		{"更新", http.MethodPut, func(id string) string { return "/api/v1/posts/" + id }, `{"title":"新标题"}`, token},
		{"删除", http.MethodDelete, func(id string) string { return "/api/v1/posts/" + id }, "", token},
		{"公开详情", http.MethodGet, func(id string) string { return "/api/v1/posts/" + id }, "", ""},
	}

	for _, req := range requests {
		for _, id := range ids {
			t.Run(req.name+"/"+id, func(t *testing.T) {
				before := counts.Load()
				rec := sendJSON(t, engine, req.method, req.path(id), req.body, req.token)
				assertStatus(t, rec, http.StatusBadRequest, 40000)
				assertNoPostQuery(t, counts, before)
			})
		}
	}
}

// ---------------------------------------------------------------------------
// 4.3 路由：作者入口必须鉴权，公开入口忽略无效 token
// ---------------------------------------------------------------------------

func TestAuthorRoutesRequireAuth(t *testing.T) {
	engine, _ := newTestEngine(t)

	requests := []struct {
		name   string
		method string
		path   string
	}{
		{"作者列表", http.MethodGet, "/api/v1/users/me/posts"},
		{"作者详情", http.MethodGet, "/api/v1/users/me/posts/1"},
		{"发布", http.MethodPatch, "/api/v1/posts/1/publish"},
	}

	for _, req := range requests {
		for _, tc := range []struct {
			name  string
			token string
		}{
			{"无 token", ""},
			{"坏 token", "not-a-jwt"},
		} {
			t.Run(req.name+"/"+tc.name, func(t *testing.T) {
				rec := sendJSON(t, engine, req.method, req.path, "", tc.token)
				assertStatus(t, rec, http.StatusUnauthorized, 40100)
			})
		}
	}
}

func TestPublicPostRoutesIgnoreBadToken(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	published := createPublishedPost(t, engine, token, "公开文章", "内容")

	// 公开列表：坏 token 仍 200。
	rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts", "", "not-a-jwt")
	assertStatus(t, rec, http.StatusOK, 0)

	// 公开详情：坏 token 仍 200。
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", published.ID), "", "not-a-jwt")
	assertStatus(t, rec, http.StatusOK, 0)

	// 不存在：坏 token 仍按公开语义 404，而不是 401。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts/999999", "", "not-a-jwt")
	assertStatus(t, rec, http.StatusNotFound, 40400)
}
