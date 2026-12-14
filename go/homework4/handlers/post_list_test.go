package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// listEnvelope 对应六字段分页信封。
type listEnvelope struct {
	Items      []postSummaryBody `json:"items"`
	Page       int               `json:"page"`
	Size       int               `json:"size"`
	Total      int64             `json:"total"`
	TotalPages int               `json:"total_pages"`
	HasNext    bool              `json:"has_next"`
}

// postSummaryBody 对应列表摘要的 11 个字段（没有 content，多一个 tags）。
type postSummaryBody struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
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

// getList 发公开列表请求，断言 200/0 后把 data 解成 listEnvelope。
func getList(t *testing.T, engine *gin.Engine, path string) listEnvelope {
	t.Helper()
	return getListAs(t, engine, path, "")
}

// getListAs 带 token 的列表请求；作者列表用。
func getListAs(t *testing.T, engine *gin.Engine, path, token string) listEnvelope {
	t.Helper()

	rec := sendJSON(t, engine, http.MethodGet, path, "", token)
	assertStatus(t, rec, http.StatusOK, 0)

	var env listEnvelope
	decodeData(t, rec, &env)
	return env
}

// 3.6：公开列表的信封、分页窗口、排序与摘要字段。
func TestPublicListEnvelopeAndPaging(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	t.Run("空列表", func(t *testing.T) {
		rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts", "", "")
		assertStatus(t, rec, http.StatusOK, 0)

		// 顶层恰好六个字段。
		resp := parseRaw(t, rec)
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(resp.Data, &raw); err != nil {
			t.Fatalf("data 不是对象: %v", err)
		}
		if len(raw) != 6 {
			t.Fatalf("信封字段数 = %d, want 6: %v", len(raw), raw)
		}

		var env listEnvelope
		if err := json.Unmarshal(resp.Data, &env); err != nil {
			t.Fatalf("解析信封失败: %v", err)
		}
		if env.Items == nil || len(env.Items) != 0 {
			t.Fatalf("空列表 items = %#v, want []", env.Items)
		}
		if env.Page != 1 || env.Size != 10 {
			t.Fatalf("默认分页 = %d/%d, want 1/10", env.Page, env.Size)
		}
		if env.Total != 0 || env.TotalPages != 0 || env.HasNext {
			t.Fatalf("空列表分页值不对: %+v", env)
		}
	})

	p1 := createPostByToken(t, engine, token, "第一篇", "内容1")
	p2 := createPostByToken(t, engine, token, "第二篇", "内容2")
	p3 := createPostByToken(t, engine, token, "第三篇", "内容3")
	createDraftPostByToken(t, engine, token, "草稿", "内容4")

	t.Run("第一页", func(t *testing.T) {
		env := getList(t, engine, "/api/v1/posts?page=1&size=2")
		if env.Total != 3 {
			t.Fatalf("total = %d, want 3（草稿不计入）", env.Total)
		}
		if len(env.Items) != 2 || env.Items[0].ID != p3.ID || env.Items[1].ID != p2.ID {
			t.Fatalf("第一页顺序不对: %+v", env.Items)
		}
		if env.TotalPages != 2 || !env.HasNext {
			t.Fatalf("total_pages/has_next = %d/%v, want 2/true", env.TotalPages, env.HasNext)
		}
	})

	t.Run("第二页", func(t *testing.T) {
		env := getList(t, engine, "/api/v1/posts?page=2&size=2")
		if env.Total != 3 || len(env.Items) != 1 || env.Items[0].ID != p1.ID {
			t.Fatalf("第二页不对: %+v", env)
		}
		if env.HasNext {
			t.Fatal("第二页 has_next 应为 false")
		}
	})

	t.Run("越界页", func(t *testing.T) {
		env := getList(t, engine, "/api/v1/posts?page=99&size=2")
		if env.Total != 3 {
			t.Fatalf("越界页 total = %d, want 3", env.Total)
		}
		if env.Items == nil || len(env.Items) != 0 {
			t.Fatalf("越界页 items = %#v, want []", env.Items)
		}
	})

	t.Run("列表项恰好 11 字段且不含 content", func(t *testing.T) {
		rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts?size=1", "", "")
		resp := parseRaw(t, rec)

		var data struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(resp.Data, &data); err != nil {
			t.Fatalf("解析 items 失败: %v", err)
		}
		if len(data.Items) != 1 {
			t.Fatalf("len(items) = %d, want 1", len(data.Items))
		}
		if len(data.Items[0]) != 11 {
			t.Fatalf("摘要字段数 = %d, want 11: %v", len(data.Items[0]), data.Items[0])
		}
		if _, ok := data.Items[0]["content"]; ok {
			t.Fatal("列表项不应包含 content")
		}
	})
}

// 3.6：q 与分页组合，草稿不可见。
func TestPublicListSearch(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	p1 := createPostByToken(t, engine, token, "Go 并发入门", "内容1")
	p2 := createPostByToken(t, engine, token, "并发模型对比", "内容2")
	createPostByToken(t, engine, token, "无关文章", "内容3")
	createDraftPostByToken(t, engine, token, "并发草稿", "内容4")

	env := getList(t, engine, "/api/v1/posts?q="+url.QueryEscape("并发")+"&page=1&size=10")
	if env.Total != 2 || len(env.Items) != 2 {
		t.Fatalf("搜索 total=%d len=%d, want 2/2", env.Total, len(env.Items))
	}
	got := map[uint]bool{env.Items[0].ID: true, env.Items[1].ID: true}
	if !got[p1.ID] || !got[p2.ID] {
		t.Fatalf("搜索结果不对: %v", got)
	}

	// 无结果：items 是 []，total 为 0。
	empty := getList(t, engine, "/api/v1/posts?q="+url.QueryEscape("找不到"))
	if empty.Items == nil || len(empty.Items) != 0 || empty.Total != 0 {
		t.Fatalf("无结果信封不对: %+v", empty)
	}
}

// 3.5：公开详情仍是九字段，包含 content。
func TestPublicDetailNineFields(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, token, "标题", "内容")

	rec := sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", post.ID), "", "")
	assertStatus(t, rec, http.StatusOK, 0)

	resp := parseRaw(t, rec)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(resp.Data, &fields); err != nil {
		t.Fatalf("解析详情失败: %v", err)
	}
	if len(fields) != 12 {
		t.Fatalf("详情字段数 = %d, want 12: %v", len(fields), fields)
	}
	if _, ok := fields["content"]; !ok {
		t.Fatal("详情应包含 content")
	}
}

// 2.4 + 3.6：非法分页/搜索参数在 handler 层直接 400，不查数据库。
// 先关掉连接池，如果 handler 仍返回 400/40000，说明它没走到 repository。
func TestPublicListInvalidParamsWithoutDB(t *testing.T) {
	engine, conn := newTestEngine(t)

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取连接池失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭连接池失败: %v", err)
	}

	cases := []string{
		"/api/v1/posts?page=abc",
		"/api/v1/posts?size=1.5",
		"/api/v1/posts?q=" + url.QueryEscape(strings.Repeat("中", 201)),
		"/api/v1/posts?q=" + url.QueryEscape(string([]byte{0x00})),
		"/api/v1/posts?q=" + url.QueryEscape(string([]byte{0xff, 0xfe})),
	}
	for _, path := range cases {
		t.Run(path, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodGet, path, "", "")
			assertStatus(t, rec, http.StatusBadRequest, 40000)
		})
	}
}
