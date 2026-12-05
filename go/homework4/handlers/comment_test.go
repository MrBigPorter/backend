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

// commentBody 对应公开响应契约的 6 个字段；不含 status / deleted_at。
type commentBody struct {
	ID        uint      `json:"id"`
	PostID    uint      `json:"post_id"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// commentListEnvelope 对应评论列表的六字段分页信封。
type commentListEnvelope struct {
	Items      []commentBody `json:"items"`
	Page       int           `json:"page"`
	Size       int           `json:"size"`
	Total      int64         `json:"total"`
	TotalPages int           `json:"total_pages"`
	HasNext    bool          `json:"has_next"`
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

	var page commentListEnvelope
	if err := json.Unmarshal(resp.Data, &page); err != nil {
		t.Fatalf("解析评论列表失败: %v", err)
	}
	if page.Total != 2 || len(page.Items) != 2 {
		t.Fatalf("返回 %d 条 total=%d, 期望 2 条（只含 approved）: %s", len(page.Items), page.Total, resp.Data)
	}
	if page.Page != 1 || page.Size != 10 || page.TotalPages != 1 || page.HasNext {
		t.Fatalf("分页元数据不对: page=%d size=%d total_pages=%d has_next=%v",
			page.Page, page.Size, page.TotalPages, page.HasNext)
	}
	if page.Items[0].ID != first.ID || page.Items[1].ID != second.ID {
		t.Fatalf("排序错误: %d, %d（期望 %d, %d）", page.Items[0].ID, page.Items[1].ID, first.ID, second.ID)
	}
	if page.Items[0].Username != "alice" || page.Items[1].Username != "bob" {
		t.Fatalf("username 错误: %q, %q", page.Items[0].Username, page.Items[1].Username)
	}

	// items 每项恰好六字段，不能带 status。
	var raw struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(resp.Data, &raw); err != nil {
		t.Fatalf("解析原始 items 失败: %v", err)
	}
	for i, item := range raw.Items {
		if len(item) != 6 {
			t.Fatalf("第 %d 条评论字段数 = %d, want 6: %v", i, len(item), item)
		}
		if _, ok := item["status"]; ok {
			t.Fatalf("第 %d 条评论暴露了 status 字段", i)
		}
	}
}

// 5.3：评论列表分页窗口、越界页与默认参数。
func TestListCommentsHandlerPaged(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "文章", "正文")

	first := createCommentByToken(t, engine, token, post.ID, "第一条")
	second := createCommentByToken(t, engine, token, post.ID, "第二条")
	third := createCommentByToken(t, engine, token, post.ID, "第三条")

	t.Run("第二页按 size 截取", func(t *testing.T) {
		rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID)+"?page=2&size=2", "", "")
		resp := assertStatus(t, rec, http.StatusOK, 0)

		var page commentListEnvelope
		if err := json.Unmarshal(resp.Data, &page); err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if page.Page != 2 || page.Size != 2 || page.Total != 3 || page.TotalPages != 2 || page.HasNext {
			t.Fatalf("分页元数据不对: %+v", page)
		}
		if len(page.Items) != 1 || page.Items[0].ID != third.ID {
			t.Fatalf("第二页内容不对: %+v（期望只有第三条 %d）", page.Items, third.ID)
		}
	})

	t.Run("越界页 items 为空且 total 真实", func(t *testing.T) {
		rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID)+"?page=99&size=10", "", "")
		resp := assertStatus(t, rec, http.StatusOK, 0)

		var page commentListEnvelope
		if err := json.Unmarshal(resp.Data, &page); err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if page.Items == nil || len(page.Items) != 0 || page.Total != 3 {
			t.Fatalf("越界页应为 [] 且 total=3，得到 %#v total=%d", page.Items, page.Total)
		}
	})

	t.Run("第一页两条且 has_next", func(t *testing.T) {
		rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID)+"?page=1&size=2", "", "")
		resp := assertStatus(t, rec, http.StatusOK, 0)

		var page commentListEnvelope
		if err := json.Unmarshal(resp.Data, &page); err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if len(page.Items) != 2 || page.Items[0].ID != first.ID || page.Items[1].ID != second.ID || !page.HasNext {
			t.Fatalf("第一页不对: %+v", page)
		}
	})
}

func TestListCommentsEmptyHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "没有评论", "正文")

	rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	resp := assertStatus(t, rec, http.StatusOK, 0)

	var page commentListEnvelope
	if err := json.Unmarshal(resp.Data, &page); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if page.Items == nil || len(page.Items) != 0 || page.Total != 0 {
		t.Fatalf("空列表应为 items=[] total=0，得到 %s", resp.Data)
	}
}

func TestListCommentsHandlerBadRequest(t *testing.T) {
	engine, _ := newTestEngine(t)

	for _, path := range []string{"/api/v1/posts/abc/comments", "/api/v1/posts/0/comments"} {
		rec := sendJSON(t, engine, http.MethodGet, path, "", "")
		assertStatus(t, rec, http.StatusBadRequest, 40000)
	}
}

// 5.3：非法 page/size 返回 400/40000，且不查询 comments 表。
func TestListCommentsHandlerInvalidParams(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "文章", "正文")
	createCommentByToken(t, engine, token, post.ID, "第一条")

	counts := countCommentQueries(t, conn)
	for _, query := range []string{"page=abc", "page=1.5", "size=abc", "size=1.5"} {
		t.Run(query, func(t *testing.T) {
			before := counts.Load()
			rec := sendJSON(t, engine, http.MethodGet, commentPath(post.ID)+"?"+query, "", "")
			assertStatus(t, rec, http.StatusBadRequest, 40000)
			if after := counts.Load(); after != before {
				t.Fatalf("非法分页参数不应查询 comments 表，查询次数 %d → %d", before, after)
			}
		})
	}
}

// 5.3：文章不存在/草稿/软删时 404 优先于分页，不返回空信封。
func TestListCommentsHandlerPostNotFound(t *testing.T) {
	engine, _ := newTestEngine(t)

	rec := sendJSON(t, engine, http.MethodGet, commentPath(999999)+"?page=1&size=10", "", "")
	assertStatus(t, rec, http.StatusNotFound, 40400)
}

// countCommentQueries 统计 comments 表的查询次数。
func countCommentQueries(t *testing.T, conn *gorm.DB) *atomic.Int64 {
	t.Helper()

	var n atomic.Int64
	const name = "test:count_comments_queries"
	conn.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "comments" {
			n.Add(1)
		}
	})
	t.Cleanup(func() { _ = conn.Callback().Query().Remove(name) })
	return &n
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
	var page commentListEnvelope
	if err := json.Unmarshal(resp.Data, &page); err != nil {
		t.Fatalf("解析删除后的列表失败: %v", err)
	}
	if page.Items == nil || len(page.Items) != 0 || page.Total != 0 {
		t.Fatalf("删除后列表应为 items=[] total=0，得到 %s", resp.Data)
	}
}
