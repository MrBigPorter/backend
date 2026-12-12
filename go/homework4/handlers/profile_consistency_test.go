package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/cache"
)

// memCache 是 handler 测试用的进程内缓存：不依赖 Redis，但保留 key 语义，
// 让详情缓存真正命中，从而覆盖“命中时作者字段实时读取”的整条链路。
type memCache struct {
	mu   sync.Mutex
	data map[string][]byte
	sets int
}

func newMemCache() *memCache {
	return &memCache{data: make(map[string][]byte)}
}

func (m *memCache) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	if !ok {
		return nil, cache.ErrMiss
	}
	return v, nil
}

func (m *memCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = append([]byte(nil), value...)
	m.sets++
	return nil
}

func (m *memCache) Del(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

// SetNX 只在 key 不存在时写入；测试替身忽略 TTL。
func (m *memCache) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data[key]; ok {
		return false, nil
	}
	m.data[key] = append([]byte(nil), value...)
	m.sets++
	return true, nil
}

func (m *memCache) Close() error { return nil }

func (m *memCache) has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.data[key]
	return ok
}

func (m *memCache) setCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sets
}

// 7.2：改昵称/头像后，详情（缓存命中）、列表、热门、评论的作者字段立即为新值。
func TestProfileUpdateVisibleInPostReads(t *testing.T) {
	mc := newMemCache()
	engine, conn := newTestEngineWithCache(t, mc)
	aliceToken, aliceID := registerAndLogin(t, engine, "alice")
	adminToken, _ := registerAdmin(t, engine, conn, "admin")

	post := createPostByToken(t, engine, aliceToken, "文章", "正文")
	comment := createCommentByToken(t, engine, aliceToken, post.ID, "评论")
	rec := sendJSON(t, engine, http.MethodPatch, reviewPath(comment.ID), `{"status":"approved"}`, adminToken)
	assertStatus(t, rec, http.StatusOK, 0)

	// 先请求一次详情，让旧昵称写入缓存快照。
	detailPath := fmt.Sprintf("/api/v1/posts/%d", post.ID)
	rec = sendJSON(t, engine, http.MethodGet, detailPath, "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var before postBody
	decodeData(t, rec, &before)
	if before.Nickname != "alice" || before.AvatarURL != "" {
		t.Fatalf("改资料前作者 = %q/%q，期望 alice/空串", before.Nickname, before.AvatarURL)
	}
	if !mc.has(cache.PostDetailKey(post.ID)) {
		t.Fatalf("第一次详情后缓存 key 不存在，无法验证命中路径")
	}
	setsBefore := mc.setCount()

	// 造一个 ready 的 avatar 文件，再一次性改昵称 + 头像。
	file := models.File{
		UserID:       aliceID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusReady,
		IncomingKey:  "incoming/alice.png",
		FinalBucket:  "blog-public",
		FinalKey:     "avatars/alice.png",
		OriginalName: "alice.png",
		ContentType:  "image/png",
		SizeBytes:    70,
	}
	if err := conn.Create(&file).Error; err != nil {
		t.Fatalf("创建头像文件失败: %v", err)
	}
	body, err := json.Marshal(map[string]any{"nickname": "小爱", "avatar_file_id": file.ID})
	if err != nil {
		t.Fatalf("构造改资料请求失败: %v", err)
	}
	rec = sendJSON(t, engine, http.MethodPut, "/api/v1/users/me", string(body), aliceToken)
	assertStatus(t, rec, http.StatusOK, 0)

	wantAvatar := "https://cdn.example.com/avatars/alice.png"

	// 详情：缓存 key 仍在（命中），标题来自快照，作者字段是库里的新值。
	if !mc.has(cache.PostDetailKey(post.ID)) {
		t.Fatalf("改资料后详情缓存 key 消失了，无法验证命中路径")
	}
	rec = sendJSON(t, engine, http.MethodGet, detailPath, "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var detail postBody
	decodeData(t, rec, &detail)
	if detail.Title != "文章" {
		t.Fatalf("命中缓存后标题 = %q，期望缓存值 文章", detail.Title)
	}
	if detail.Nickname != "小爱" || detail.AvatarURL != wantAvatar {
		t.Fatalf("详情作者 = %q/%q，期望 小爱/%s", detail.Nickname, detail.AvatarURL, wantAvatar)
	}
	if got := mc.setCount(); got != setsBefore {
		t.Fatalf("第二次详情命中后又写了 %d 次缓存，期望不写", got-setsBefore)
	}

	// 列表。
	list := getList(t, engine, "/api/v1/posts")
	if len(list.Items) != 1 {
		t.Fatalf("列表 len = %d，期望 1", len(list.Items))
	}
	if item := list.Items[0]; item.Nickname != "小爱" || item.AvatarURL != wantAvatar {
		t.Fatalf("列表作者 = %q/%q，期望 小爱/%s", item.Nickname, item.AvatarURL, wantAvatar)
	}

	// 热门。
	hot := getHot(t, engine, "/api/v1/posts/hot")
	if len(hot.Items) != 1 {
		t.Fatalf("热门 len = %d，期望 1", len(hot.Items))
	}
	if item := hot.Items[0]; item.Nickname != "小爱" || item.AvatarURL != wantAvatar {
		t.Fatalf("热门作者 = %q/%q，期望 小爱/%s", item.Nickname, item.AvatarURL, wantAvatar)
	}

	// 评论列表。
	rec = sendJSON(t, engine, http.MethodGet, commentPath(post.ID), "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var comments commentListEnvelope
	decodeData(t, rec, &comments)
	if len(comments.Items) != 1 {
		t.Fatalf("评论 len = %d，期望 1", len(comments.Items))
	}
	if item := comments.Items[0]; item.Nickname != "小爱" || item.AvatarURL != wantAvatar {
		t.Fatalf("评论作者 = %q/%q，期望 小爱/%s", item.Nickname, item.AvatarURL, wantAvatar)
	}
}
