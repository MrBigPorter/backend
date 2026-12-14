package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/cache"
	"blog/pkg/counter"
)

// fakeCache 是可计数的内存缓存，用来断言 service 到底读写了多少次缓存。
// expire 按真实 TTL 记过期时刻；offset 用来在测试里"快进"时间。
type fakeCache struct {
	mu     sync.Mutex
	data   map[string][]byte
	expire map[string]time.Time
	offset time.Duration
	gets   int
	sets   int
	dels   int
	err    error // 非 nil 时所有操作都返回该错误
}

func newFakeCache() *fakeCache {
	return &fakeCache{
		data:   make(map[string][]byte),
		expire: make(map[string]time.Time),
	}
}

// now 返回 fakeCache 视角的当前时间（真实时间 + 测试快进量）。
func (f *fakeCache) now() time.Time {
	return time.Now().Add(f.offset)
}

// advance 把缓存时间往前拨 d，用来测试过期。
func (f *fakeCache) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.offset += d
}

// has 报告 key 是否还在（不含过期判断），测试用来断言失效是否删干净。
func (f *fakeCache) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.data[key]
	return ok
}

func (f *fakeCache) Get(_ context.Context, key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	if f.err != nil {
		return nil, f.err
	}
	b, ok := f.data[key]
	if !ok {
		return nil, cache.ErrMiss
	}
	if exp, ok := f.expire[key]; ok && !f.now().Before(exp) {
		delete(f.data, key)
		delete(f.expire, key)
		return nil, cache.ErrMiss
	}
	return append([]byte(nil), b...), nil
}

func (f *fakeCache) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets++
	if f.err != nil {
		return f.err
	}
	f.data[key] = append([]byte(nil), value...)
	f.expire[key] = f.now().Add(ttl)
	return nil
}

func (f *fakeCache) Del(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dels++
	if f.err != nil {
		return f.err
	}
	delete(f.data, key)
	delete(f.expire, key)
	return nil
}

// SetNX 只在 key 不存在（或已过期）时写入，供重发冷却等场景使用。
func (f *fakeCache) SetNX(_ context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	if exp, ok := f.expire[key]; ok && f.now().Before(exp) {
		return false, nil
	}
	f.sets++
	f.data[key] = append([]byte(nil), value...)
	f.expire[key] = f.now().Add(ttl)
	return true, nil
}

func (f *fakeCache) Close() error { return nil }

func (f *fakeCache) counts() (gets, sets, dels int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.gets, f.sets, f.dels
}

// 第一次 miss 查库并写快照；第二次 hit 不再查整行，标题来自缓存，
// 但 view_count 与作者昵称/头像仍从数据库实时读。
func TestPostCacheMissThenHit(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc).WithCounter(counter.New())

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "原始标题", "正文")

	ctx := context.Background()

	// 第一次：miss → 查库 → 写快照
	first, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("第一次 Get 失败: %v", err)
	}
	if first.Title != "原始标题" {
		t.Fatalf("第一次标题 = %q", first.Title)
	}
	if first.ViewCount != 1 {
		t.Fatalf("第一次 ViewCount = %d，期望 1（DB 0 + pending 1）", first.ViewCount)
	}
	if gets, sets, _ := fc.counts(); gets != 2 || sets != 1 {
		t.Fatalf("第一次缓存调用 gets=%d sets=%d，期望 2/1（详情 key + 负缓存 key）", gets, sets)
	}

	// 快照必须恰好 9 个字段（迭代 5 起多一个 tags），
	// 且不含 view_count / 作者可变字段 / deleted_at / token_version
	var snap map[string]any
	if err := json.Unmarshal(fc.data[cache.PostDetailKey(post.ID)], &snap); err != nil {
		t.Fatalf("快照不是合法 JSON: %v", err)
	}
	if len(snap) != 9 {
		t.Fatalf("快照字段数 = %d，期望 9：%v", len(snap), snap)
	}
	if _, ok := snap["tags"]; !ok {
		t.Fatalf("快照应包含 tags：%v", snap)
	}
	for _, k := range []string{"view_count", "nickname", "avatar_url", "deleted_at", "token_version"} {
		if _, ok := snap[k]; ok {
			t.Fatalf("快照不应包含 %q：%v", k, snap)
		}
	}

	// 绕过 service 直接改库：标题和浏览数变了，作者资料也改了，模拟缓存尚未失效
	if err := env.db.Model(&models.Post{}).Where("id = ?", post.ID).
		Updates(map[string]any{"title": "改过的标题", "view_count": int64(7)}).Error; err != nil {
		t.Fatalf("直接改库失败: %v", err)
	}
	if err := env.db.Model(&models.User{}).Where("id = ?", user.ID).
		Updates(map[string]any{"nickname": "波特", "avatar_url": "https://cdn.example.com/porter.png"}).Error; err != nil {
		t.Fatalf("更新测试用户资料失败: %v", err)
	}

	// 第二次：hit，标题仍是缓存里的旧值；view_count 与作者资料读到 DB 新值
	second, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("第二次 Get 失败: %v", err)
	}
	if second.Title != "原始标题" {
		t.Fatalf("第二次命中缓存，标题 = %q，期望旧值 %q", second.Title, "原始标题")
	}
	if second.ViewCount != 9 {
		t.Fatalf("第二次 ViewCount = %d，期望 9（DB 7 + pending 2）", second.ViewCount)
	}
	if second.User.Username != "porter" {
		t.Fatalf("命中缓存后作者 = %q，期望 porter", second.User.Username)
	}
	if second.User.Nickname != "波特" || second.User.AvatarURL != "https://cdn.example.com/porter.png" {
		t.Fatalf("命中缓存后昵称/头像 = %q/%q，期望库里的新值", second.User.Nickname, second.User.AvatarURL)
	}
	if gets, sets, _ := fc.counts(); gets != 3 || sets != 1 {
		t.Fatalf("第二次后缓存调用 gets=%d sets=%d，期望 3/1（hit 不回写）", gets, sets)
	}
}

// 作者入口不读写缓存。
func TestGetMineBypassesCache(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "正文")

	if _, err := env.GetMine(context.Background(), user.ID, post.ID); err != nil {
		t.Fatalf("GetMine 失败: %v", err)
	}
	if gets, sets, dels := fc.counts(); gets != 0 || sets != 0 || dels != 0 {
		t.Fatalf("作者入口不应访问缓存，实际 gets=%d sets=%d dels=%d", gets, sets, dels)
	}
}

// 缓存返回连接错误时，按 miss 处理，继续查库并正常返回。
func TestCacheErrorDegradesToDatabase(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	fc.err = errors.New("redis down")
	env.PostService = env.WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "正文")

	got, err := env.Get(context.Background(), post.ID)
	if err != nil {
		t.Fatalf("缓存故障时 Get 失败: %v", err)
	}
	if got.Title != "标题" {
		t.Fatalf("标题 = %q", got.Title)
	}
	if gets, sets, _ := fc.counts(); gets != 2 || sets != 1 {
		t.Fatalf("gets=%d sets=%d，期望仍然尝试了 2 次读（详情+负缓存）和 1 次写", gets, sets)
	}
}

// 缓存里是坏 JSON 时，当 miss 处理，回库读并重新写入快照。
func TestCacheCorruptJSONFallsBackToDatabase(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "正文")
	fc.data[cache.PostDetailKey(post.ID)] = []byte("{坏掉的 json")

	got, err := env.Get(context.Background(), post.ID)
	if err != nil {
		t.Fatalf("Get 失败: %v", err)
	}
	if got.Title != "标题" {
		t.Fatalf("标题 = %q", got.Title)
	}
	if gets, sets, _ := fc.counts(); gets != 2 || sets != 1 {
		t.Fatalf("gets=%d sets=%d，期望回库后重写快照", gets, sets)
	}
}

// 缓存命中但文章已被软删：view_count 查询报 ErrNotFound，应回库并返回 404。
func TestCacheHitDeletedPostReturnsNotFound(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)

	user := mustCreateUser(t, env, "porter")
	post := mustCreatePost(t, env, user.ID, "标题", "正文")

	if _, err := env.Get(context.Background(), post.ID); err != nil {
		t.Fatalf("首次 Get 失败: %v", err)
	}
	if err := env.db.Delete(&models.Post{}, post.ID).Error; err != nil {
		t.Fatalf("软删失败: %v", err)
	}

	_, err := env.Get(context.Background(), post.ID)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v，期望 ErrPostNotFound", err)
	}
}
