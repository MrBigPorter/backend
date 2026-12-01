package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"blog/models"

	"github.com/gin-gonic/gin"
)

// commentBody 对应公开响应契约的 6 个字段；不含 status / deleted_at。
type commentBody struct {
	ID        uint      `json:"id"`
	PostID    uint      `json:"post_id"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

func commentPath(postID uint) string {
	return fmt.Sprintf("/api/v1/posts/%d/comments", postID)
}

// createCommentByToken 用给定 token 发表评论，失败直接 Fatal。
func createCommentByToken(t *testing.T, engine *gin.Engine, token string, postID uint, content string) commentBody {
	t.Helper()

	body, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		t.Fatalf("构造请求体失败: %v", err)
	}
	rec := sendJSON(t, engine, http.MethodPost, commentPath(postID), string(body), token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("发表评论失败: 状态码 %d, 响应 %s", rec.Code, rec.Body.String())
	}

	var comment commentBody
	decodeData(t, rec, &comment)
	return comment
}

func assertCommentHasNoStatus(t *testing.T, data json.RawMessage) {
	t.Helper()

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("解析评论 data 失败: %v", err)
	}
	if _, ok := fields["status"]; ok {
		t.Fatal("公开响应不应暴露 status 字段")
	}
}

func TestCreateCommentHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, userID := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "文章", "正文")

	body := `{"content":"  你好，世界  "}`
	rec := sendJSON(t, engine, http.MethodPost, commentPath(post.ID), body, token)
	resp := assertStatus(t, rec, http.StatusCreated, 0)

	var comment commentBody
	if err := json.Unmarshal(resp.Data, &comment); err != nil {
		t.Fatalf("解析评论失败: %v", err)
	}

	if comment.ID == 0 {
		t.Fatal("评论 ID 未返回")
	}
	if comment.PostID != post.ID {
		t.Fatalf("post_id = %d, 期望 %d", comment.PostID, post.ID)
	}
	if comment.UserID != userID {
		t.Fatalf("user_id = %d, 期望作者 %d", comment.UserID, userID)
	}
	if comment.Username != "alice" {
		t.Fatalf("username = %q, 期望 alice", comment.Username)
	}
	if comment.Content != "你好，世界" {
		t.Fatalf("content = %q, 期望 trim 后的内容", comment.Content)
	}
	if comment.CreatedAt.IsZero() {
		t.Fatal("created_at 未返回")
	}
	assertCommentHasNoStatus(t, resp.Data)
}

func TestCreateCommentHandlerBadRequest(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "文章", "正文")

	cases := []struct {
		name string
		path string
		body string
	}{
		{"id 不是数字", "/api/v1/posts/abc/comments", `{"content":"hello"}`},
		{"id 为 0", "/api/v1/posts/0/comments", `{"content":"hello"}`},
		{"id 为负数", "/api/v1/posts/-1/comments", `{"content":"hello"}`},
		{"缺少 content", commentPath(post.ID), `{}`},
		{"content 为空", commentPath(post.ID), `{"content":""}`},
		{"content 只有空白", commentPath(post.ID), `{"content":"   "}`},
		{"content 超过 1000 字符", commentPath(post.ID), fmt.Sprintf(`{"content":%q}`, strings.Repeat("你", 1001))},
		{"非法 JSON", commentPath(post.ID), `not-json`},
		{"空请求体", commentPath(post.ID), ``},
		// 内容校验先于文章存在性：非法内容 + 不存在的文章仍应是 400，不是 404。
		{"内容非法且文章不存在", "/api/v1/posts/999999/comments", `{"content":"   "}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPost, tc.path, tc.body, token)
			assertStatus(t, rec, http.StatusBadRequest, 40000)
		})
	}
}

func TestCreateCommentHandlerUnauthorized(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "文章", "正文")

	rec := sendJSON(t, engine, http.MethodPost, commentPath(post.ID), `{"content":"hello"}`, "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)
}

func TestCreateCommentHandlerPostNotFound(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPost, commentPath(999999), `{"content":"hello"}`, token)
	assertStatus(t, rec, http.StatusNotFound, 40400)
}

func TestListCommentsHandler(t *testing.T) {
	engine, conn := newTestEngine(t)
	aliceToken, aliceID := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	post := createPostByToken(t, engine, aliceToken, "文章", "正文")

	first := createCommentByToken(t, engine, aliceToken, post.ID, "第一条")
	second := createCommentByToken(t, engine, bobToken, post.ID, "第二条")

	// 审核中与已拒绝的评论不应出现在公开列表。
	pending := models.Comment{
		PostID:  post.ID,
		UserID:  aliceID,
		Content: "待审核",
		Status:  models.CommentStatusPending,
	}
	if err := conn.Create(&pending).Error; err != nil {
		t.Fatalf("写入待审核评论失败: %v", err)
	}

	rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	resp := assertStatus(t, rec, http.StatusOK, 0)

	var comments []commentBody
	if err := json.Unmarshal(resp.Data, &comments); err != nil {
		t.Fatalf("解析评论列表失败: %v", err)
	}
	if len(comments) != 2 {
		t.Fatalf("返回 %d 条, 期望 2 条（只含 approved）: %s", len(comments), resp.Data)
	}
	if comments[0].ID != first.ID || comments[1].ID != second.ID {
		t.Fatalf("排序错误: %d, %d（期望 %d, %d）", comments[0].ID, comments[1].ID, first.ID, second.ID)
	}
	if comments[0].Username != "alice" || comments[1].Username != "bob" {
		t.Fatalf("username 错误: %q, %q", comments[0].Username, comments[1].Username)
	}

	// 每个元素都不能带 status。
	var rawList []map[string]json.RawMessage
	if err := json.Unmarshal(resp.Data, &rawList); err != nil {
		t.Fatalf("解析原始列表失败: %v", err)
	}
	for i, item := range rawList {
		if _, ok := item["status"]; ok {
			t.Fatalf("第 %d 条评论暴露了 status 字段", i)
		}
	}
}

func TestListCommentsEmptyHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "没有评论", "正文")

	rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	resp := assertStatus(t, rec, http.StatusOK, 0)

	if got := strings.TrimSpace(string(resp.Data)); got != "[]" {
		t.Fatalf("空列表 data = %s, 期望 []", got)
	}
}

func TestListCommentsHandlerBadRequest(t *testing.T) {
	engine, _ := newTestEngine(t)

	for _, path := range []string{"/api/v1/posts/abc/comments", "/api/v1/posts/0/comments"} {
		rec := sendJSON(t, engine, http.MethodGet, path, "", "")
		assertStatus(t, rec, http.StatusBadRequest, 40000)
	}
}

func TestListCommentsHandlerPostNotFound(t *testing.T) {
	engine, _ := newTestEngine(t)

	rec := sendJSON(t, engine, http.MethodGet, commentPath(999999), "", "")
	assertStatus(t, rec, http.StatusNotFound, 40400)
}

func TestDeleteCommentHandler(t *testing.T) {
	engine, conn := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	post := createPostByToken(t, engine, aliceToken, "文章", "正文")
	comment := createCommentByToken(t, engine, aliceToken, post.ID, "要删除")

	// 未登录。
	rec := sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/comments/%d", comment.ID), "", "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)

	// id 非法。
	rec = sendJSON(t, engine, http.MethodDelete, "/api/v1/comments/abc", "", aliceToken)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	// 非作者。
	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/comments/%d", comment.ID), "", bobToken)
	assertStatus(t, rec, http.StatusForbidden, 40300)

	// 作者删除成功，data,omitempty 使响应里没有 data 字段。
	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/comments/%d", comment.ID), "", aliceToken)
	resp := assertStatus(t, rec, http.StatusOK, 0)
	if len(resp.Data) != 0 {
		t.Fatalf("删除成功不应返回 data, 实际 %s", resp.Data)
	}

	// 数据库里是软删除。
	var raw models.Comment
	if err := conn.Unscoped().First(&raw, comment.ID).Error; err != nil {
		t.Fatalf("原始评论应保留: %v", err)
	}
	if !raw.DeletedAt.Valid {
		t.Fatal("deleted_at 未写入")
	}

	// 重复删除与不存在。
	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/comments/%d", comment.ID), "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)
	rec = sendJSON(t, engine, http.MethodDelete, "/api/v1/comments/999999", "", aliceToken)
	assertStatus(t, rec, http.StatusNotFound, 40400)

	// 列表不可见。
	rec = sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	resp = assertStatus(t, rec, http.StatusOK, 0)
	if got := strings.TrimSpace(string(resp.Data)); got != "[]" {
		t.Fatalf("删除后列表 data = %s, 期望 []", got)
	}
}
