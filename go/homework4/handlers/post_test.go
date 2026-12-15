// package handlers_test：和 auth_test.go 一样走外部测试包，
// 通过 router 起完整链路（中间件 + 路由 + handler + service + 测试库）。
package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"blog/models"
	"blog/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// handlerTestDB 由 newTestEngine 设置，供 createPostByToken 发布文章。
// 所有 handler 测试串行执行，没有 t.Parallel，用包级变量可以接受。
var handlerTestDB *gorm.DB

// handlerLikeSvc 由 newTestEngine 注入，供点赞用例断言 flush 后数据库计数。
var handlerLikeSvc *service.LikeService

// rawResponse 是统一响应体的“原始”版本：data 先保留成 RawMessage。
// auth_test.go 里的 apiResponse 把 data 固定成 map[string]any，
// 但文章列表的 data 是数组、删除成功的是 null，这里必须按原样留着再解码。
type rawResponse struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// postBody 对应文章详情响应契约的 12 个字段，用来反序列化和断言。
type postBody struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Nickname  string    `json:"nickname"`
	AvatarURL string    `json:"avatar_url"`
	Status    string    `json:"status"`
	ViewCount int64     `json:"view_count"`
	Tags      []string  `json:"tags"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// sendJSON 发一次任意方法的请求；body 为空时不设 Content-Type，
// token 为空时不带 Authorization。
func sendJSON(t *testing.T, engine *gin.Engine, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()

	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}

	var req *http.Request
	if reader == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

// parseRaw 解析统一响应体，只做“是合法 JSON”的断言。
func parseRaw(t *testing.T, rec *httptest.ResponseRecorder) rawResponse {
	t.Helper()

	var resp rawResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，原始内容: %s", err, rec.Body.String())
	}
	return resp
}

// decodeData 在 parseRaw 的基础上把 data 解码进 v。
func decodeData(t *testing.T, rec *httptest.ResponseRecorder, v any) rawResponse {
	t.Helper()

	resp := parseRaw(t, rec)
	if err := json.Unmarshal(resp.Data, v); err != nil {
		t.Fatalf("解码 data 失败: %v，data: %s", err, resp.Data)
	}
	return resp
}

// loginToken 用已注册的账号登录，返回 token 和用户 id。
func loginToken(t *testing.T, engine *gin.Engine, username string) (string, uint) {
	t.Helper()

	body := fmt.Sprintf(`{"account":%q,"password":"secret123"}`, username)
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/login", body, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("登录失败: 状态码 %d, 响应 %s", rec.Code, rec.Body.String())
	}

	var data struct {
		Token string `json:"token"`
		User  struct {
			ID uint `json:"id"`
		} `json:"user"`
	}
	decodeData(t, rec, &data)
	if data.Token == "" {
		t.Fatalf("登录响应缺少 token: %s", rec.Body.String())
	}
	return data.Token, data.User.ID
}

// registerAndLogin 注册一个新用户并登录，返回 token 和用户 id。
func registerAndLogin(t *testing.T, engine *gin.Engine, username string) (string, uint) {
	t.Helper()

	body := fmt.Sprintf(
		`{"username":%q,"email":%q,"password":"secret123"}`,
		username, username+"@example.com",
	)
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/register", body, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("注册 %s 失败: 状态码 %d, 响应 %s", username, rec.Code, rec.Body.String())
	}
	// 迭代 4.5b 起注册用户默认未验证，登录会被门禁拦下返回 403。
	// 这里直接改库标记已验证；真正的验证接口流程由 email-verification 用例覆盖。
	err := handlerTestDB.Model(&models.User{}).
		Where("username = ?", username).
		Update("email_verified_at", gorm.Expr("now()")).Error
	if err != nil {
		t.Fatalf("标记 %s 邮箱已验证失败: %v", username, err)
	}
	return loginToken(t, engine, username)
}

// createPostByToken 用给定 token 显式创建一篇已发布文章，失败直接 Fatal。
// 迭代 2 的公开读路径只返回 published，所以夹具必须显式带 status。
func createPostByToken(t *testing.T, engine *gin.Engine, token, title, content string) postBody {
	t.Helper()
	return createPostByTokenWithStatus(t, engine, token, title, content, models.PostStatusPublished)
}

// createDraftPostByToken 创建草稿夹具，供可见性/作者入口用例使用。
func createDraftPostByToken(t *testing.T, engine *gin.Engine, token, title, content string) postBody {
	t.Helper()
	return createPostByTokenWithStatus(t, engine, token, title, content, models.PostStatusDraft)
}

func createPostByTokenWithStatus(t *testing.T, engine *gin.Engine, token, title, content, status string) postBody {
	t.Helper()

	body, err := json.Marshal(map[string]string{
		"title": title, "content": content, "status": status,
	})
	if err != nil {
		t.Fatalf("构造请求体失败: %v", err)
	}
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", string(body), token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("创建文章失败: 状态码 %d, 响应 %s", rec.Code, rec.Body.String())
	}

	var post postBody
	decodeData(t, rec, &post)
	return post
}

// assertStatus 同时断言 HTTP 状态码和业务码。
func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, wantStatus, wantCode int) rawResponse {
	t.Helper()

	if rec.Code != wantStatus {
		t.Fatalf("状态码 = %d, 期望 %d，响应: %s", rec.Code, wantStatus, rec.Body.String())
	}
	resp := parseRaw(t, rec)
	if resp.Code != wantCode {
		t.Fatalf("业务码 = %d, 期望 %d，响应: %s", resp.Code, wantCode, rec.Body.String())
	}
	return resp
}

func TestCreatePostHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, aliceID := registerAndLogin(t, engine, "alice")
	_, bobID := registerAndLogin(t, engine, "bob")

	// 请求体里伪造 user_id：作者只能取自 token，必须被忽略。
	body := fmt.Sprintf(`{"user_id":%d,"title":"  Hello  ","content":"  body  "}`, bobID)
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", body, token)
	assertStatus(t, rec, http.StatusCreated, 0)

	var post postBody
	decodeData(t, rec, &post)

	if post.ID == 0 || post.CreatedAt.IsZero() || post.UpdatedAt.IsZero() {
		t.Fatalf("创建后字段未回填: %+v", post)
	}
	if post.UserID != aliceID {
		t.Fatalf("user_id = %d, 期望作者 %d（伪造的 %d 应被忽略）", post.UserID, aliceID, bobID)
	}
	if post.Username != "alice" {
		t.Fatalf("username = %q, 期望 alice", post.Username)
	}
	if post.Title != "Hello" {
		t.Fatalf("title = %q, 期望 trim 后的 Hello", post.Title)
	}
	if post.Content != "  body  " {
		t.Fatalf("content = %q, 期望保留原文", post.Content)
	}

	// 响应字段必须正好是详情契约里的 12 个，不能多也不能少。
	var fields map[string]any
	decodeData(t, rec, &fields)
	wantKeys := []string{
		"id", "title", "content", "user_id", "username", "nickname", "avatar_url",
		"status", "view_count", "tags", "created_at", "updated_at",
	}
	if len(fields) != len(wantKeys) {
		t.Fatalf("响应字段数 = %d, 期望 %d, 实际: %+v", len(fields), len(wantKeys), fields)
	}
	for _, k := range wantKeys {
		if _, ok := fields[k]; !ok {
			t.Fatalf("响应缺少字段 %q: %+v", k, fields)
		}
	}
	if _, ok := fields["password"]; ok {
		t.Fatal("响应泄露了 password 字段")
	}
}

func TestCreatePostHandlerBadRequest(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	cases := []struct {
		name string
		body string
	}{
		{"非法 JSON", `not-json`},
		{"缺 title", `{"content":"body"}`},
		{"缺 content", `{"title":"title"}`},
		{"title 为空", `{"title":"","content":"body"}`},
		{"title 全是空白", `{"title":"   ","content":"body"}`},
		{"title 201 字符", fmt.Sprintf(`{"title":%q,"content":"body"}`, strings.Repeat("a", 201))},
		{"content 为空", `{"title":"title","content":""}`},
		{"content 全是空白", `{"title":"title","content":"   "}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", tc.body, token)
			assertStatus(t, rec, http.StatusBadRequest, 40000)
		})
	}
}

func TestCreatePostHandlerStatus(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	statusInDB := func(t *testing.T, title string) string {
		t.Helper()
		var p models.Post
		if err := conn.Where("title = ?", title).First(&p).Error; err != nil {
			t.Fatalf("读取文章 %q 失败: %v", title, err)
		}
		return p.Status
	}

	cases := []struct {
		name   string
		body   string
		title  string
		status string
	}{
		{"缺失默认 draft", `{"title":"无状态","content":"内容"}`, "无状态", models.PostStatusDraft},
		{"null 默认 draft", `{"title":"空状态","content":"内容","status":null}`, "空状态", models.PostStatusDraft},
		{"显式 draft", `{"title":"草稿","content":"内容","status":"draft"}`, "草稿", models.PostStatusDraft},
		{"显式 published", `{"title":"发布","content":"内容","status":"published"}`, "发布", models.PostStatusPublished},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", tc.body, token)
			assertStatus(t, rec, http.StatusCreated, 0)
			if got := statusInDB(t, tc.title); got != tc.status {
				t.Fatalf("落库 status = %q, 期望 %q", got, tc.status)
			}
		})
	}

	invalid := []struct {
		name string
		body string
	}{
		{"空串", `{"title":"非法空","content":"内容","status":""}`},
		{"未知值", `{"title":"非法值","content":"内容","status":"archived"}`},
		{"大小写敏感", `{"title":"非法大写","content":"内容","status":"DRAFT"}`},
	}
	for _, tc := range invalid {
		t.Run(tc.name+"返回 40001", func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", tc.body, token)
			assertStatus(t, rec, http.StatusBadRequest, 40001)
		})
	}
}

func TestCreatePostHandlerUnauthorized(t *testing.T) {
	engine, _ := newTestEngine(t)
	body := `{"title":"title","content":"body"}`

	cases := []struct {
		name  string
		token string
	}{
		{"无 token", ""},
		{"坏 token", "not-a-jwt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", body, tc.token)
			resp := assertStatus(t, rec, http.StatusUnauthorized, 40100)
			if resp.Message != "登录已失效，请重新登录" {
				t.Fatalf("message = %q, 期望统一文案", resp.Message)
			}
		})
	}
}

// 重新登录后旧 token 被挤掉：旧 token 401，新 token 正常创建。
func TestCreatePostHandlerOldToken(t *testing.T) {
	engine, _ := newTestEngine(t)
	_, _ = registerAndLogin(t, engine, "alice")
	oldToken, _ := loginToken(t, engine, "alice")
	newToken, _ := loginToken(t, engine, "alice")

	body := `{"title":"title","content":"body"}`

	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", body, oldToken)
	assertStatus(t, rec, http.StatusUnauthorized, 40100)

	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts", body, newToken)
	assertStatus(t, rec, http.StatusCreated, 0)
}

func TestListPostHandler(t *testing.T) {
	engine, _ := newTestEngine(t)

	// 空库：items 必须是 []，不能是 null。
	empty := getList(t, engine, "/api/v1/posts")
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Fatalf("空列表 items = %#v, 期望 []", empty.Items)
	}
	if empty.Total != 0 {
		t.Fatalf("空列表 total = %d, 期望 0", empty.Total)
	}

	token, _ := registerAndLogin(t, engine, "alice")
	p1 := createPostByToken(t, engine, token, "first", "content 1")
	p2 := createPostByToken(t, engine, token, "second", "content 2")
	p3 := createPostByToken(t, engine, token, "third", "content 3")

	rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts", "", "")
	assertStatus(t, rec, http.StatusOK, 0)

	var env listEnvelope
	decodeData(t, rec, &env)
	if env.Total != 3 || len(env.Items) != 3 {
		t.Fatalf("total = %d, len = %d, 期望 3/3", env.Total, len(env.Items))
	}

	// 列表是摘要：不能带 content，但要有 status/view_count。
	var raw struct {
		Items []map[string]any `json:"items"`
	}
	decodeData(t, rec, &raw)
	for i, item := range raw.Items {
		if _, ok := item["content"]; ok {
			t.Fatalf("第 %d 条列表项不应包含 content: %+v", i, item)
		}
		if _, ok := item["status"]; !ok {
			t.Fatalf("第 %d 条列表项缺少 status: %+v", i, item)
		}
		if _, ok := item["view_count"]; !ok {
			t.Fatalf("第 %d 条列表项缺少 view_count: %+v", i, item)
		}
	}
	// created_at DESC, id DESC：同一秒创建时靠 id 倒序兜底。
	wantOrder := []uint{p3.ID, p2.ID, p1.ID}
	for i, want := range wantOrder {
		if env.Items[i].ID != want {
			t.Fatalf("第 %d 条 id = %d, 期望 %d（倒序）", i, env.Items[i].ID, want)
		}
		if env.Items[i].Username != "alice" {
			t.Fatalf("第 %d 条 username = %q, 期望 alice", i, env.Items[i].Username)
		}
	}

	// 公开接口：带坏 token 也不能被拦。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts", "", "bad-token")
	assertStatus(t, rec, http.StatusOK, 0)
}

func TestGetPostHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, aliceID := registerAndLogin(t, engine, "alice")
	created := createPostByToken(t, engine, token, "hello", "world")

	path := fmt.Sprintf("/api/v1/posts/%d", created.ID)

	// 公开接口：不带 token 也能看。
	rec := sendJSON(t, engine, http.MethodGet, path, "", "")
	assertStatus(t, rec, http.StatusOK, 0)

	var post postBody
	decodeData(t, rec, &post)
	if post.ID != created.ID || post.Title != "hello" || post.Content != "world" {
		t.Fatalf("详情字段不符: %+v", post)
	}
	if post.UserID != aliceID || post.Username != "alice" {
		t.Fatalf("作者信息不符: %+v", post)
	}

	// 不存在 → 404。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts/999999", "", "")
	resp := assertStatus(t, rec, http.StatusNotFound, 40400)
	if resp.Message != "资源不存在" {
		t.Fatalf("message = %q, 期望 资源不存在", resp.Message)
	}

	// 非法 id → 400。
	for _, id := range []string{"0", "-1", "abc"} {
		t.Run("非法 id "+id, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts/"+id, "", "")
			assertStatus(t, rec, http.StatusBadRequest, 40000)
		})
	}
}

func TestUpdatePostHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	created := createPostByToken(t, engine, aliceToken, "old title", "old content")

	path := fmt.Sprintf("/api/v1/posts/%d", created.ID)

	// 只传 title：content 保持不变。
	rec := sendJSON(t, engine, http.MethodPut, path, `{"title":"  new title  "}`, aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)
	var post postBody
	decodeData(t, rec, &post)
	if post.Title != "new title" {
		t.Fatalf("title = %q, 期望 trim 后的 new title", post.Title)
	}
	if post.Content != "old content" {
		t.Fatalf("content = %q, 期望保持不变", post.Content)
	}

	// 只传 content：title 保持不变。
	rec = sendJSON(t, engine, http.MethodPut, path, `{"content":"  new content  "}`, aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)
	decodeData(t, rec, &post)
	if post.Content != "  new content  " {
		t.Fatalf("content = %q, 期望保留原文", post.Content)
	}
	if post.Title != "new title" {
		t.Fatalf("title = %q, 期望保持不变", post.Title)
	}

	// 两个都不传 / 传了非法值 → 400。
	for _, body := range []string{
		`{}`,
		`{"title":""}`,
		`{"title":"   "}`,
		`{"content":"   "}`,
		fmt.Sprintf(`{"title":%q}`, strings.Repeat("a", 201)),
	} {
		rec := sendJSON(t, engine, http.MethodPut, path, body, aliceToken)
		assertStatus(t, rec, http.StatusBadRequest, 40000)
	}

	// 非作者 → 403。
	rec = sendJSON(t, engine, http.MethodPut, path, `{"title":"hacked"}`, bobToken)
	resp := assertStatus(t, rec, http.StatusForbidden, 40300)
	if resp.Message != "无权限" {
		t.Fatalf("message = %q, 期望 无权限", resp.Message)
	}

	// 不存在 → 404。
	rec = sendJSON(t, engine, http.MethodPut, "/api/v1/posts/999999", `{"title":"x"}`, aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)

	// 非法 id → 400。
	rec = sendJSON(t, engine, http.MethodPut, "/api/v1/posts/abc", `{"title":"x"}`, aliceToken)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	// 无 token → 401。
	rec = sendJSON(t, engine, http.MethodPut, path, `{"title":"x"}`, "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)
}

func TestDeletePostHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	created := createPostByToken(t, engine, aliceToken, "to delete", "content")

	path := fmt.Sprintf("/api/v1/posts/%d", created.ID)

	// 非作者 → 403，文章还在。
	rec := sendJSON(t, engine, http.MethodDelete, path, "", bobToken)
	resp := assertStatus(t, rec, http.StatusForbidden, 40300)
	if resp.Message != "无权限" {
		t.Fatalf("message = %q, 期望 无权限", resp.Message)
	}
	rec = sendJSON(t, engine, http.MethodGet, path, "", "")
	assertStatus(t, rec, http.StatusOK, 0)

	// 作者删除 → 200。
	rec = sendJSON(t, engine, http.MethodDelete, path, "", aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)

	// 删完再查 → 404。
	rec = sendJSON(t, engine, http.MethodGet, path, "", "")
	assertStatus(t, rec, http.StatusNotFound, 40400)

	// 重复删除 → 404。
	rec = sendJSON(t, engine, http.MethodDelete, path, "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)

	// 非法 id → 400。
	rec = sendJSON(t, engine, http.MethodDelete, "/api/v1/posts/abc", "", aliceToken)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	// 无 token → 401。
	rec = sendJSON(t, engine, http.MethodDelete, path, "", "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)
}

// 公开读接口在数据库故障时必须 500，而不是把错误伪装成 404。
func TestPostHandlerReadInternalError(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	created := createPostByToken(t, engine, token, "title", "content")

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试数据库失败: %v", err)
	}

	for _, path := range []string{
		"/api/v1/posts",
		fmt.Sprintf("/api/v1/posts/%d", created.ID),
	} {
		rec := sendJSON(t, engine, http.MethodGet, path, "", "")
		resp := assertStatus(t, rec, http.StatusInternalServerError, 50000)
		if strings.Contains(resp.Message, "sql") || strings.Contains(resp.Message, "closed") {
			t.Fatalf("%s 泄露了内部错误细节: %q", path, resp.Message)
		}
	}
}

// 受保护接口在数据库故障时由中间件返回 503，不能当成 401；响应不泄露 SQL。
func TestPostHandlerAuthDBUnavailable(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	created := createPostByToken(t, engine, token, "title", "content")

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试数据库失败: %v", err)
	}

	cases := []struct {
		name, method, path, body string
	}{
		{"创建", http.MethodPost, "/api/v1/posts", `{"title":"x","content":"y"}`},
		{"更新", http.MethodPut, fmt.Sprintf("/api/v1/posts/%d", created.ID), `{"title":"x"}`},
		{"发布", http.MethodPatch, fmt.Sprintf("/api/v1/posts/%d/publish", created.ID), ""},
		{"作者列表", http.MethodGet, "/api/v1/users/me/posts", ""},
		{"作者详情", http.MethodGet, fmt.Sprintf("/api/v1/users/me/posts/%d", created.ID), ""},
		{"创建评论", http.MethodPost, commentPath(created.ID), `{"content":"x"}`},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			rec := sendJSON(t, engine, tt.method, tt.path, tt.body, token)
			resp := assertStatus(t, rec, http.StatusServiceUnavailable, 50301)
			lower := strings.ToLower(resp.Message)
			for _, leak := range []string{"sql", "closed", "select", "posts"} {
				if strings.Contains(lower, leak) {
					t.Fatalf("message 泄露内部细节 %q: %q", leak, resp.Message)
				}
			}
		})
	}
}
