package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"blog/models"
	"blog/pkg/cache"
	"blog/pkg/pagination"
	"blog/repository"
)

func tagNameSet(tags []models.Tag) map[string]bool {
	out := make(map[string]bool, len(tags))
	for _, tag := range tags {
		out[tag.Name] = true
	}
	return out
}

func TestNormalizeTagNames(t *testing.T) {
	long30 := strings.Repeat("中", 30)
	long31 := strings.Repeat("中", 31)

	cases := []struct {
		name    string
		in      []string
		want    []string
		wantErr error
	}{
		{"trim、折叠空白、小写", []string{"  Go   并发 "}, []string{"go 并发"}, nil},
		{"去重保序", []string{"Go", "redis", "go", " GO "}, []string{"go", "redis"}, nil},
		{"Unicode 小写", []string{"GO语言"}, []string{"go语言"}, nil},
		{"恰好 30 rune", []string{long30}, []string{long30}, nil},
		{"31 rune 拒绝", []string{long31}, nil, ErrInvalidInput},
		{"空串拒绝", []string{"   "}, nil, ErrInvalidInput},
		{"NUL 拒绝", []string{"go\x00"}, nil, ErrInvalidInput},
		// 换行、制表符属于空白，会被折叠成空格；非空白的控制字符才拒绝。
		{"换行折叠为空格", []string{"go\nbar"}, []string{"go bar"}, nil},
		{"BEL 拒绝", []string{"go\x07bar"}, nil, ErrInvalidInput},
		{"正好 5 个", []string{"a", "b", "c", "d", "e"}, []string{"a", "b", "c", "d", "e"}, nil},
		{"6 个拒绝", []string{"a", "b", "c", "d", "e", "f"}, nil, ErrTooManyTags},
		{"去重后 5 个通过", []string{"a", "a", "b", "c", "d", "e"}, []string{"a", "b", "c", "d", "e"}, nil},
		{"nil 返回空切片", nil, []string{}, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeTagNames(tc.in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v，期望 %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("意外错误: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got = %#v，期望 %#v", got, tc.want)
			}
		})
	}
}

func TestCreatePostWithTags(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "tag-create")
	ctx := context.Background()

	t.Run("归一化后写入并返回标签", func(t *testing.T) {
		post, err := env.CreateWithTags(ctx, user.ID, " 带标签 ", "内容",
			strPtr(models.PostStatusPublished), []string{" Go ", "go", "Redis"})
		if err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		if post.Title != "带标签" {
			t.Fatalf("标题 = %q，期望 trim 后 %q", post.Title, "带标签")
		}
		got := tagNameSet(post.Tags)
		if len(got) != 2 || !got["go"] || !got["redis"] {
			t.Fatalf("标签 = %+v，期望去重小写后的 go、redis", post.Tags)
		}
	})

	t.Run("非法标签不建文章", func(t *testing.T) {
		_, err := env.CreateWithTags(ctx, user.ID, "非法标签", "内容", nil,
			[]string{strings.Repeat("a", 31)})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("err = %v，期望 ErrInvalidInput", err)
		}
		var count int64
		if err := env.db.Model(&models.Post{}).
			Where("title = ?", "非法标签").Count(&count).Error; err != nil {
			t.Fatalf("查询文章失败: %v", err)
		}
		if count != 0 {
			t.Fatalf("非法标签请求留下了 %d 篇文章", count)
		}
	})

	t.Run("超过 5 个标签拒绝", func(t *testing.T) {
		_, err := env.CreateWithTags(ctx, user.ID, "太多标签", "内容", nil,
			[]string{"a", "b", "c", "d", "e", "f"})
		if !errors.Is(err, ErrTooManyTags) {
			t.Fatalf("err = %v，期望 ErrTooManyTags", err)
		}
	})

	t.Run("不带标签正常创建", func(t *testing.T) {
		post, err := env.CreateWithTags(ctx, user.ID, "无标签", "内容", nil, nil)
		if err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		if len(post.Tags) != 0 {
			t.Fatalf("期望无标签，实际 %+v", post.Tags)
		}
	})
}

func TestUpdatePostTagsNilEmptyReplace(t *testing.T) {
	env := newTestPostService(t)
	owner := mustCreateUser(t, env, "tag-owner")
	other := mustCreateUser(t, env, "tag-other")
	ctx := context.Background()

	post, err := env.CreateWithTags(ctx, owner.ID, "原文", "内容",
		strPtr(models.PostStatusPublished), []string{"go", "redis"})
	if err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	t.Run("nil 不动标签", func(t *testing.T) {
		updated, err := env.UpdateWithTags(ctx, false, owner.ID, post.ID, strPtr("改了标题"), nil, nil)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if updated.Title != "改了标题" {
			t.Fatalf("标题 = %q", updated.Title)
		}
		if got := tagNameSet(updated.Tags); len(got) != 2 || !got["go"] || !got["redis"] {
			t.Fatalf("标签 = %+v，期望不变", updated.Tags)
		}
	})

	t.Run("非空整体替换", func(t *testing.T) {
		replaced := []string{" Rust "}
		updated, err := env.UpdateWithTags(ctx, false, owner.ID, post.ID, nil, nil, &replaced)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		got := tagNameSet(updated.Tags)
		if len(got) != 1 || !got["rust"] {
			t.Fatalf("标签 = %+v，期望只有归一化后的 rust", updated.Tags)
		}
	})

	t.Run("空切片清空", func(t *testing.T) {
		empty := []string{}
		updated, err := env.UpdateWithTags(ctx, false, owner.ID, post.ID, nil, nil, &empty)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if len(updated.Tags) != 0 {
			t.Fatalf("标签 = %+v，期望清空", updated.Tags)
		}
	})

	t.Run("非法标签拒绝且原值不变", func(t *testing.T) {
		bad := []string{strings.Repeat("x", 31)}
		if _, err := env.UpdateWithTags(ctx, false, owner.ID, post.ID, nil, nil, &bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("err = %v，期望 ErrInvalidInput", err)
		}
		var count int64
		if err := env.db.Table("post_tags").Where("post_id = ?", post.ID).Count(&count).Error; err != nil {
			t.Fatalf("查询关联失败: %v", err)
		}
		if count != 0 {
			t.Fatalf("非法标签请求写入 %d 条关联", count)
		}
	})

	t.Run("什么都没有视为参数错误", func(t *testing.T) {
		if _, err := env.UpdateWithTags(ctx, false, owner.ID, post.ID, nil, nil, nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("err = %v，期望 ErrInvalidInput", err)
		}
	})

	t.Run("管理员可替换他人文章的标签", func(t *testing.T) {
		adminTags := []string{"go"}
		updated, err := env.UpdateWithTags(ctx, true, other.ID, post.ID, nil, nil, &adminTags)
		if err != nil {
			t.Fatalf("管理员更新失败: %v", err)
		}
		if got := tagNameSet(updated.Tags); len(got) != 1 || !got["go"] {
			t.Fatalf("标签 = %+v，期望 go", updated.Tags)
		}
	})
}

func TestListPostsInvalidTagParam(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "tag-invalid")
	ctx := context.Background()

	// 先造一篇带标签的文章，确保错误来自参数校验而不是“没有数据”。
	if _, err := env.CreateWithTags(ctx, user.ID, "文章", "内容",
		strPtr(models.PostStatusPublished), []string{"go"}); err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	params := pagination.Normalize(1, 10)
	for _, tag := range []string{strings.Repeat("a", 31), "go\x00"} {
		if _, err := env.ListWithTag(ctx, "", tag, params); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("tag=%q 的 err = %v，期望 ErrInvalidInput", tag, err)
		}
	}

	// 合法参数（含大小写、首尾空白）被归一化后正常查询。
	page, err := env.ListWithTag(ctx, "", "  GO ", params)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("items = %d，期望 1", len(page.Items))
	}
}

func TestGetPostDetailWithTags(t *testing.T) {
	env := newTestPostService(t)
	user := mustCreateUser(t, env, "tag-detail")
	ctx := context.Background()

	post, err := env.CreateWithTags(ctx, user.ID, "详情文章", "内容",
		strPtr(models.PostStatusPublished), []string{"go", "redis"})
	if err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("查询详情失败: %v", err)
	}
	names := tagNameSet(got.Tags)
	if len(names) != 2 || !names["go"] || !names["redis"] {
		t.Fatalf("详情标签 = %+v，期望 go、redis", got.Tags)
	}
}

func TestPostDetailCacheIncludesTags(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)
	user := mustCreateUser(t, env, "tag-cache")
	ctx := context.Background()

	post, err := env.CreateWithTags(ctx, user.ID, "缓存文章", "内容",
		strPtr(models.PostStatusPublished), []string{"go", "redis"})
	if err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	// 第一次读：回库并写缓存。
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("首次查询失败: %v", err)
	}
	if !fc.has(cache.PostDetailKey(post.ID)) {
		t.Fatal("详情没有写进缓存")
	}

	// 直接删库里的关联，模拟数据变化；命中缓存的第二次读仍应带标签，
	// 证明快照本身存了 Tags，而不是每次靠回库补。
	if err := env.db.Exec("DELETE FROM post_tags WHERE post_id = ?", post.ID).Error; err != nil {
		t.Fatalf("删除关联失败: %v", err)
	}
	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("缓存命中查询失败: %v", err)
	}
	names := tagNameSet(got.Tags)
	if len(names) != 2 || !names["go"] || !names["redis"] {
		t.Fatalf("缓存命中标签 = %+v，期望 go、redis", got.Tags)
	}
}

func TestPostDetailCacheInvalidatedAfterTagUpdate(t *testing.T) {
	env := newTestPostService(t)
	fc := newFakeCache()
	env.PostService = env.WithCache(fc)
	user := mustCreateUser(t, env, "tag-invalidate")
	ctx := context.Background()

	post, err := env.CreateWithTags(ctx, user.ID, "缓存失效", "内容",
		strPtr(models.PostStatusPublished), []string{"go"})
	if err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}
	if _, err := env.Get(ctx, post.ID); err != nil {
		t.Fatalf("首次查询失败: %v", err)
	}
	if !fc.has(cache.PostDetailKey(post.ID)) {
		t.Fatal("详情没有写进缓存")
	}

	replaced := []string{"rust"}
	if _, err := env.UpdateWithTags(ctx, false, user.ID, post.ID, nil, nil, &replaced); err != nil {
		t.Fatalf("更新标签失败: %v", err)
	}
	if fc.has(cache.PostDetailKey(post.ID)) {
		t.Fatal("更新标签后详情缓存没有失效")
	}

	// 失效后回库读到新标签。
	got, err := env.Get(ctx, post.ID)
	if err != nil {
		t.Fatalf("更新后查询失败: %v", err)
	}
	names := tagNameSet(got.Tags)
	if len(names) != 1 || !names["rust"] {
		t.Fatalf("更新后标签 = %+v，期望 rust", got.Tags)
	}
}

func TestListTagsOrderByCountThenName(t *testing.T) {
	env := newTestPostService(t)
	if err := env.db.Exec("TRUNCATE TABLE tags RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理标签失败: %v", err)
	}
	svc := NewTagService(repository.NewTagRepository(env.db))
	user := mustCreateUser(t, env, "tag-list")
	ctx := context.Background()

	mk := func(title string, status string, tags []string) {
		t.Helper()
		if _, err := env.CreateWithTags(ctx, user.ID, title, "内容", strPtr(status), tags); err != nil {
			t.Fatalf("准备文章 %q 失败: %v", title, err)
		}
	}
	mk("p1", models.PostStatusPublished, []string{"go"})
	mk("p2", models.PostStatusPublished, []string{"go", "redis"})
	mk("p3", models.PostStatusPublished, []string{"redis"})
	mk("p4", models.PostStatusDraft, []string{"go"}) // 草稿不计数

	// 造一个没被任何已发布文章使用的标签，验证 LEFT JOIN 保留 0 计数。
	if _, err := repository.NewTagRepository(env.db).UpsertByNames(ctx, []string{"unused"}); err != nil {
		t.Fatalf("创建未使用标签失败: %v", err)
	}

	items, err := svc.List(ctx)
	if err != nil {
		t.Fatalf("查询标签列表失败: %v", err)
	}
	want := []TagSummary{
		{Name: "go", PostCount: 2},
		{Name: "redis", PostCount: 2},
		{Name: "unused", PostCount: 0},
	}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("items = %+v，期望 %+v", items, want)
	}
}

func TestListTagsEmptyReturnsEmptySlice(t *testing.T) {
	env := newTestPostService(t)
	if err := env.db.Exec("TRUNCATE TABLE tags RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理标签失败: %v", err)
	}
	svc := NewTagService(repository.NewTagRepository(env.db))

	items, err := svc.List(context.Background())
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if items == nil {
		t.Fatal("空结果返回 nil，期望空切片")
	}
	if len(items) != 0 {
		t.Fatalf("len = %d，期望 0", len(items))
	}
}

// TestTagFilterInvalidParamNoQuery 非法标签参数在 service 层就被拒绝。
// 先关掉连接池再调用：仍返回 ErrInvalidInput，说明根本没有发起查询。
func TestTagFilterInvalidParamNoQuery(t *testing.T) {
	env := newTestPostService(t)

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("获取连接池失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭连接池失败: %v", err)
	}

	params := pagination.Normalize(1, 10)
	for _, tag := range []string{strings.Repeat("a", 31), "go\x00", "go\x07"} {
		if _, err := env.ListWithTag(context.Background(), "", tag, params); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("tag=%q 的 err = %v，期望 ErrInvalidInput（未查库）", tag, err)
		}
	}
}
