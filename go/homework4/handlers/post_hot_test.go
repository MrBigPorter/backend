package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"blog/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// hotEnvelope 对应热门的 {items, limit} 两字段响应。
type hotEnvelope struct {
	Items []postSummaryBody `json:"items"`
	Limit int               `json:"limit"`
}

// setPostViewCount 直接改库里的浏览量，用来构造热门排序数据。
func setPostViewCount(t *testing.T, conn *gorm.DB, id uint, n int64) {
	t.Helper()
	if err := conn.Model(&models.Post{}).Where("id = ?", id).Update("view_count", n).Error; err != nil {
		t.Fatalf("设置文章 %d 的 view_count 失败: %v", id, err)
	}
}

// getHot 请求热门接口，断言 200/0 后解出 {items,limit}。
func getHot(t *testing.T, engine *gin.Engine, path string) hotEnvelope {
	t.Helper()

	rec := sendJSON(t, engine, http.MethodGet, path, "", "")
	assertStatus(t, rec, http.StatusOK, 0)

	var env hotEnvelope
	decodeData(t, rec, &env)
	return env
}

// 4.2 + 4.3：热门排序、limit 归一化、摘要字段与路由不冲突。
func TestHotPostsHandler(t *testing.T) {
	engine, conn := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	low := createPublishedPost(t, engine, token, "low", "内容")
	mid1 := createPublishedPost(t, engine, token, "mid1", "内容")
	mid2 := createPublishedPost(t, engine, token, "mid2", "内容")
	high := createPublishedPost(t, engine, token, "high", "内容")
	setPostViewCount(t, conn, low.ID, 3)
	setPostViewCount(t, conn, mid1.ID, 7)
	setPostViewCount(t, conn, mid2.ID, 7)
	setPostViewCount(t, conn, high.ID, 10)

	// 草稿、软删浏览量更高但不能出现。
	draft := createDraftPost(t, engine, token, "草稿", "内容")
	setPostViewCount(t, conn, draft.ID, 999)
	deleted := createPublishedPost(t, engine, token, "已删除", "内容")
	setPostViewCount(t, conn, deleted.ID, 888)
	rec := sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/posts/%d", deleted.ID), "", token)
	assertStatus(t, rec, http.StatusOK, 0)

	t.Run("默认 limit=10，按浏览量倒序", func(t *testing.T) {
		env := getHot(t, engine, "/api/v1/posts/hot")
		if env.Limit != 10 {
			t.Fatalf("默认 limit = %d, want 10", env.Limit)
		}
		want := []uint{high.ID, mid2.ID, mid1.ID, low.ID}
		if len(env.Items) != len(want) {
			t.Fatalf("返回 %d 条, want %d: %+v", len(env.Items), len(want), env.Items)
		}
		for i, id := range want {
			if env.Items[i].ID != id {
				t.Fatalf("第 %d 条 id = %d, want %d（view_count DESC, id DESC）", i, env.Items[i].ID, id)
			}
			if env.Items[i].Status != models.PostStatusPublished {
				t.Fatalf("第 %d 条 status = %q, 只应返回 published", i, env.Items[i].Status)
			}
			if env.Items[i].Username != "alice" {
				t.Fatalf("第 %d 条作者没加载: %+v", i, env.Items[i])
			}
		}
	})

	t.Run("limit 截断与上限", func(t *testing.T) {
		if env := getHot(t, engine, "/api/v1/posts/hot?limit=2"); env.Limit != 2 || len(env.Items) != 2 {
			t.Fatalf("limit=2 结果不对: %+v", env)
		}
		if env := getHot(t, engine, "/api/v1/posts/hot?limit=100"); env.Limit != 50 {
			t.Fatalf("limit=100 应截断为 50，得到 %d", env.Limit)
		}
		if env := getHot(t, engine, "/api/v1/posts/hot?limit=0"); env.Limit != 10 {
			t.Fatalf("limit=0 应归一化为 10，得到 %d", env.Limit)
		}
		if env := getHot(t, engine, "/api/v1/posts/hot?limit=-3"); env.Limit != 10 {
			t.Fatalf("limit=-3 应归一化为 10，得到 %d", env.Limit)
		}
	})

	t.Run("items 恰好 10 字段且不含 content", func(t *testing.T) {
		rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts/hot?limit=1", "", "")
		resp := parseRaw(t, rec)

		var data struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(resp.Data, &data); err != nil {
			t.Fatalf("解析 items 失败: %v", err)
		}
		if len(data.Items) != 1 || len(data.Items[0]) != 10 {
			t.Fatalf("items 数字段 = %d, want 10: %+v", len(data.Items[0]), data.Items[0])
		}
		if _, ok := data.Items[0]["content"]; ok {
			t.Fatal("热门项不应包含 content")
		}
	})

	t.Run("路由不与详情冲突", func(t *testing.T) {
		// /posts/hot 命中热门，而不是把 hot 当 id 传进详情。
		if rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts/hot", "", ""); rec.Code != http.StatusOK {
			t.Fatalf("/posts/hot 状态码 = %d, want 200", rec.Code)
		}
		// /posts/123 仍走详情：不存在 → 404/40400。
		rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts/123", "", "")
		assertStatus(t, rec, http.StatusNotFound, 40400)
	})

	t.Run("公开接口忽略坏 token", func(t *testing.T) {
		rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts/hot", "", "not-a-jwt")
		assertStatus(t, rec, http.StatusOK, 0)
	})
}

// 4.2：非法 limit 返回 400/40000，且不查询 posts 表。
func TestHotPostsHandlerInvalidLimit(t *testing.T) {
	engine, conn := newTestEngine(t)
	counts := countPostQueries(t, conn)

	for _, limit := range []string{"abc", "2.5", "99999999999999999999"} {
		t.Run(limit, func(t *testing.T) {
			before := counts.Load()
			rec := sendJSON(t, engine, http.MethodGet, "/api/v1/posts/hot?limit="+limit, "", "")
			assertStatus(t, rec, http.StatusBadRequest, 40000)
			assertNoPostQuery(t, counts, before)
		})
	}
}

// 4.2：没有已发布文章时 items 是 []，不是 404。
func TestHotPostsHandlerEmpty(t *testing.T) {
	engine, _ := newTestEngine(t)

	env := getHot(t, engine, "/api/v1/posts/hot")
	if env.Items == nil || len(env.Items) != 0 {
		t.Fatalf("空热门 items = %#v, want []", env.Items)
	}
	if env.Limit != 10 {
		t.Fatalf("空热门 limit = %d, want 10", env.Limit)
	}
}
