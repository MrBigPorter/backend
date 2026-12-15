package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"blog/models"
)

// likeBody 对应点赞响应契约的三个字段。
type likeBody struct {
	PostID    uint  `json:"post_id"`
	Liked     bool  `json:"liked"`
	LikeCount int64 `json:"like_count"`
}

func TestLikePostHandler(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	carolToken, _ := registerAndLogin(t, engine, "carol")
	post := createPostByToken(t, engine, aliceToken, "点赞", "内容")

	path := fmt.Sprintf("/api/v1/posts/%d/like", post.ID)
	rec := sendJSON(t, engine, http.MethodPost, path, "", bobToken)
	assertStatus(t, rec, http.StatusOK, 0)

	var got likeBody
	resp := decodeData(t, rec, &got)
	if got.PostID != post.ID || !got.Liked || got.LikeCount != 1 {
		t.Fatalf("首次点赞响应 = %+v, 期望 post_id=%d liked=true like_count=1", got, post.ID)
	}

	// 响应只含三个约定字段，不泄露邮箱、token 等敏感信息。
	var raw map[string]any
	if err := json.Unmarshal(resp.Data, &raw); err != nil {
		t.Fatalf("解析 data 失败: %v", err)
	}
	if len(raw) != 3 {
		t.Fatalf("响应字段数 = %d, 期望 3: %v", len(raw), raw)
	}
	for _, forbidden := range []string{"email", "token", "password"} {
		if strings.Contains(strings.ToLower(string(resp.Data)), forbidden) {
			t.Fatalf("响应泄露了 %q: %s", forbidden, resp.Data)
		}
	}

	// 同一用户重复点赞：成功、但不重复计数。
	rec = sendJSON(t, engine, http.MethodPost, path, "", bobToken)
	assertStatus(t, rec, http.StatusOK, 0)
	got = likeBody{}
	decodeData(t, rec, &got)
	if !got.Liked || got.LikeCount != 1 {
		t.Fatalf("重复点赞响应 = %+v, 期望 liked=true like_count=1", got)
	}

	// 另一用户点赞后计数变为 2。
	rec = sendJSON(t, engine, http.MethodPost, path, "", carolToken)
	assertStatus(t, rec, http.StatusOK, 0)
	got = likeBody{}
	decodeData(t, rec, &got)
	if !got.Liked || got.LikeCount != 2 {
		t.Fatalf("第二人点赞响应 = %+v, 期望 liked=true like_count=2", got)
	}

	// flush 后数据库计数与点赞行都正确。
	if _, err := handlerLikeSvc.FlushAllLikes(context.Background(), 500); err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	var dbPost models.Post
	if err := handlerTestDB.Select("like_count").First(&dbPost, post.ID).Error; err != nil {
		t.Fatalf("读取文章失败: %v", err)
	}
	if dbPost.LikeCount != 2 {
		t.Fatalf("DB like_count = %d, 期望 2", dbPost.LikeCount)
	}
	var rows int64
	if err := handlerTestDB.Table("post_likes").Where("post_id = ?", post.ID).Count(&rows).Error; err != nil {
		t.Fatalf("统计点赞行失败: %v", err)
	}
	if rows != 2 {
		t.Fatalf("post_likes 行数 = %d, 期望 2", rows)
	}
}

func TestLikePostHandlerRequiresAuth(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	post := createPostByToken(t, engine, aliceToken, "点赞", "内容")

	rec := sendJSON(t, engine, http.MethodPost, fmt.Sprintf("/api/v1/posts/%d/like", post.ID), "", "")
	assertStatus(t, rec, http.StatusUnauthorized, 40100)

	var rows int64
	if err := handlerTestDB.Table("post_likes").Count(&rows).Error; err != nil {
		t.Fatalf("统计点赞行失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("未登录请求写入了 %d 行点赞", rows)
	}
}

func TestLikePostHandlerRejectsInvalidAndMissing(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")

	draft := createDraftPostByToken(t, engine, aliceToken, "草稿", "内容")
	deleted := createPostByToken(t, engine, aliceToken, "已删", "内容")
	if err := handlerTestDB.Where("id = ?", deleted.ID).Delete(&models.Post{}).Error; err != nil {
		t.Fatalf("软删文章失败: %v", err)
	}

	for _, tc := range []struct {
		name string
		path string
		want int
		code int
	}{
		{"非数字 ID", "/api/v1/posts/abc/like", http.StatusBadRequest, 40000},
		{"零 ID", "/api/v1/posts/0/like", http.StatusBadRequest, 40000},
		{"负数 ID", "/api/v1/posts/-1/like", http.StatusBadRequest, 40000},
		{"草稿", fmt.Sprintf("/api/v1/posts/%d/like", draft.ID), http.StatusNotFound, 40400},
		{"已软删", fmt.Sprintf("/api/v1/posts/%d/like", deleted.ID), http.StatusNotFound, 40400},
		{"不存在", "/api/v1/posts/999999/like", http.StatusNotFound, 40400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := sendJSON(t, engine, http.MethodPost, tc.path, "", bobToken)
			assertStatus(t, rec, tc.want, tc.code)
		})
	}

	var rows int64
	if err := handlerTestDB.Table("post_likes").Count(&rows).Error; err != nil {
		t.Fatalf("统计点赞行失败: %v", err)
	}
	if rows != 0 {
		t.Fatalf("失败请求写入了 %d 行点赞", rows)
	}
}

func TestLikePostHandlerConcurrentSameUser(t *testing.T) {
	engine, _ := newTestEngine(t)
	aliceToken, _ := registerAndLogin(t, engine, "alice")
	bobToken, _ := registerAndLogin(t, engine, "bob")
	post := createPostByToken(t, engine, aliceToken, "并发点赞", "内容")
	path := fmt.Sprintf("/api/v1/posts/%d/like", post.ID)

	const n = 20
	start := make(chan struct{})
	var wg sync.WaitGroup
	var failed atomic.Int32
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set("Authorization", "Bearer "+bobToken)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				failed.Add(1)
				errs <- fmt.Errorf("状态码 %d: %s", rec.Code, rec.Body.String())
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("并发点赞失败: %v", err)
	}
	if failed.Load() != 0 {
		t.Fatalf("有 %d 个请求未返回 200", failed.Load())
	}

	if _, err := handlerLikeSvc.FlushAllLikes(context.Background(), 500); err != nil {
		t.Fatalf("flush 失败: %v", err)
	}
	var dbPost models.Post
	if err := handlerTestDB.Select("like_count").First(&dbPost, post.ID).Error; err != nil {
		t.Fatalf("读取文章失败: %v", err)
	}
	if dbPost.LikeCount != 1 {
		t.Fatalf("DB like_count = %d, 期望 1（同用户并发只计一次）", dbPost.LikeCount)
	}
	var rows int64
	if err := handlerTestDB.Table("post_likes").Where("post_id = ?", post.ID).Count(&rows).Error; err != nil {
		t.Fatalf("统计点赞行失败: %v", err)
	}
	if rows != 1 {
		t.Fatalf("post_likes 行数 = %d, 期望 1", rows)
	}
}
