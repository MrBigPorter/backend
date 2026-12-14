package repository_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

// postTagNames 返回文章当前关联的标签名，按名字升序，便于直接比较。
func postTagNames(t *testing.T, conn *gorm.DB, postID uint) []string {
	t.Helper()

	var rows []struct{ Name string }
	if err := conn.Raw(`
		SELECT t.name
		FROM post_tags pt
		JOIN tags t ON t.id = pt.tag_id
		WHERE pt.post_id = ?
		ORDER BY t.name`, postID).Scan(&rows).Error; err != nil {
		t.Fatalf("查询文章标签失败: %v", err)
	}

	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	return names
}

// assertTagNames 断言文章标签集合完全一致（两边都已按名字排序）。
func assertTagNames(t *testing.T, conn *gorm.DB, postID uint, want []string) {
	t.Helper()

	got := postTagNames(t, conn, postID)
	if len(got) != len(want) {
		t.Fatalf("文章 %d 的标签 = %v，期望 %v", postID, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("文章 %d 的标签 = %v，期望 %v", postID, got, want)
		}
	}
}

func postTitle(t *testing.T, conn *gorm.DB, postID uint) string {
	t.Helper()

	var row struct{ Title string }
	if err := conn.Raw(`SELECT title FROM posts WHERE id = ?`, postID).Scan(&row).Error; err != nil {
		t.Fatalf("查询文章标题失败: %v", err)
	}
	return row.Title
}

func TestCreatePostWithTagsAtomic(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	user := createUser(t, conn, "tag-create")
	ctx := context.Background()

	t.Run("创建文章同时建标签和关联", func(t *testing.T) {
		post := &models.Post{Title: "带标签", Content: "正文", UserID: user.ID}
		if err := repo.CreateWithTags(ctx, post, []string{"go", "redis"}); err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		if post.ID == 0 {
			t.Fatal("文章 ID 没有回填")
		}

		assertTagNames(t, conn, post.ID, []string{"go", "redis"})

		var tagCount int64
		if err := conn.Raw(`SELECT count(*) FROM tags WHERE name IN ('go', 'redis')`).
			Scan(&tagCount).Error; err != nil {
			t.Fatalf("查询标签数量失败: %v", err)
		}
		if tagCount != 2 {
			t.Fatalf("tags 行数 = %d，期望 2", tagCount)
		}
	})

	t.Run("没有标签只建文章", func(t *testing.T) {
		post := &models.Post{Title: "无标签", Content: "正文", UserID: user.ID}
		if err := repo.CreateWithTags(ctx, post, nil); err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		assertTagNames(t, conn, post.ID, nil)
	})

	t.Run("标签写入失败时文章整体回滚", func(t *testing.T) {
		// 31 个字符超过 tags.name 的 varchar(30)，upsert 必然失败。
		long := strings.Repeat("a", 31)
		post := &models.Post{Title: "应回滚的文章", Content: "正文", UserID: user.ID}
		if err := repo.CreateWithTags(ctx, post, []string{long}); err == nil {
			t.Fatal("超长标签期望报错，实际成功")
		}

		var postCount int64
		if err := conn.Raw(`SELECT count(*) FROM posts WHERE title = '应回滚的文章'`).
			Scan(&postCount).Error; err != nil {
			t.Fatalf("查询文章数量失败: %v", err)
		}
		if postCount != 0 {
			t.Fatalf("文章没有随标签失败回滚，count = %d", postCount)
		}

		var linkCount int64
		if err := conn.Raw(`SELECT count(*) FROM post_tags`).Scan(&linkCount).Error; err != nil {
			t.Fatalf("查询关联数量失败: %v", err)
		}
		if linkCount != 2 {
			// 只剩第一个子测试创建的两条 go/redis 关联。
			t.Fatalf("post_tags 行数 = %d，期望 2（失败创建不应留下关联）", linkCount)
		}
	})
}

func TestUpdatePostTagsTriState(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	owner := createUser(t, conn, "tag-owner")
	other := createUser(t, conn, "tag-other")
	ctx := context.Background()

	post := &models.Post{Title: "原文", Content: "正文", UserID: owner.ID}
	if err := repo.CreateWithTags(ctx, post, []string{"go", "redis"}); err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	t.Run("nil 不动标签", func(t *testing.T) {
		rows, err := repo.UpdateFieldsWithTags(ctx, post.ID, owner.ID,
			map[string]any{"title": "改了标题"}, nil)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("影响行数 = %d，期望 1", rows)
		}
		if got := postTitle(t, conn, post.ID); got != "改了标题" {
			t.Fatalf("标题 = %q，期望 %q", got, "改了标题")
		}
		assertTagNames(t, conn, post.ID, []string{"go", "redis"})
	})

	t.Run("非空整体替换", func(t *testing.T) {
		replaced := []string{"rust"}
		rows, err := repo.UpdateFieldsWithTags(ctx, post.ID, owner.ID,
			map[string]any{"title": "再改"}, &replaced)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("影响行数 = %d，期望 1", rows)
		}
		assertTagNames(t, conn, post.ID, []string{"rust"})

		// 拆的是关联，不是标签字典：go/redis 仍被其他文章共享，必须保留。
		var tagCount int64
		if err := conn.Raw(`SELECT count(*) FROM tags WHERE name IN ('go', 'redis', 'rust')`).
			Scan(&tagCount).Error; err != nil {
			t.Fatalf("查询标签数量失败: %v", err)
		}
		if tagCount != 3 {
			t.Fatalf("tags 行数 = %d，期望 3（替换不应删标签字典）", tagCount)
		}
	})

	t.Run("空切片清空标签", func(t *testing.T) {
		// updates 为空时 GORM 不生成 UPDATE，存在性检查后仍应返回 1。
		empty := []string{}
		rows, err := repo.UpdateFieldsWithTags(ctx, post.ID, owner.ID,
			map[string]any{}, &empty)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("影响行数 = %d，期望 1（空 updates 只清标签）", rows)
		}
		assertTagNames(t, conn, post.ID, nil)
	})

	t.Run("非作者更新 0 行且不动标签", func(t *testing.T) {
		tags := []string{"go"}
		rows, err := repo.UpdateFieldsWithTags(ctx, post.ID, other.ID,
			map[string]any{"title": "越权"}, &tags)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("影响行数 = %d，期望 0", rows)
		}
		if got := postTitle(t, conn, post.ID); got != "再改" {
			t.Fatalf("标题被越权修改 = %q", got)
		}
		assertTagNames(t, conn, post.ID, nil)
	})

	t.Run("管理员可改任意文章", func(t *testing.T) {
		tags := []string{"go", "rust"}
		rows, err := repo.UpdateFieldsWithTagsAsAdmin(ctx, post.ID,
			map[string]any{"title": "管理员改"}, &tags)
		if err != nil {
			t.Fatalf("管理员更新失败: %v", err)
		}
		if rows != 1 {
			t.Fatalf("影响行数 = %d，期望 1", rows)
		}
		if got := postTitle(t, conn, post.ID); got != "管理员改" {
			t.Fatalf("标题 = %q，期望 %q", got, "管理员改")
		}
		assertTagNames(t, conn, post.ID, []string{"go", "rust"})
	})

	t.Run("软删除文章即使管理员也 0 行", func(t *testing.T) {
		deleted := createPost(t, conn, owner.ID, "已删")
		softDeletePost(t, conn, deleted)

		tags := []string{"go"}
		rows, err := repo.UpdateFieldsWithTagsAsAdmin(ctx, deleted.ID,
			map[string]any{"title": "复活"}, &tags)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("影响行数 = %d，期望 0", rows)
		}
		assertTagNames(t, conn, deleted.ID, nil)
	})

	t.Run("文章不存在 0 行", func(t *testing.T) {
		tags := []string{"go"}
		rows, err := repo.UpdateFieldsWithTags(ctx, 1<<30, owner.ID,
			map[string]any{"title": "无"}, &tags)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if rows != 0 {
			t.Fatalf("影响行数 = %d，期望 0", rows)
		}
	})
}

func TestUpdatePostWithTagsRollbackOnFailure(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	owner := createUser(t, conn, "tag-rollback")
	ctx := context.Background()

	post := &models.Post{Title: "原文", Content: "正文", UserID: owner.ID}
	if err := repo.CreateWithTags(ctx, post, []string{"go"}); err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	// 字段先写成功，随后标签 upsert 失败：整个事务回滚，标题必须保持原值。
	long := strings.Repeat("b", 31)
	tags := []string{long}
	if _, err := repo.UpdateFieldsWithTags(ctx, post.ID, owner.ID,
		map[string]any{"title": "不应保存"}, &tags); err == nil {
		t.Fatal("超长标签期望报错，实际成功")
	}

	if got := postTitle(t, conn, post.ID); got != "原文" {
		t.Fatalf("标题 = %q，期望回滚后仍是 %q", got, "原文")
	}
	assertTagNames(t, conn, post.ID, []string{"go"})
}

func TestPostReadPreloadsTagsWithoutNPlusOne(t *testing.T) {
	_, conn := newTestEnv(t)
	logged, buf := openLoggedSession(t, conn)
	repo := repository.NewPostRepository(logged)
	user := createUser(t, conn, "tag-read")
	ctx := context.Background()

	// 5 篇已发布文章，每篇 2 个标签，用来区分“固定一条 SQL”和 N+1。
	var postIDs []uint
	for i := 1; i <= 5; i++ {
		post := &models.Post{
			Title:   fmt.Sprintf("文章 %d", i),
			Content: "正文",
			UserID:  user.ID,
			Status:  models.PostStatusPublished,
		}
		if err := repo.CreateWithTags(ctx, post, []string{"go", fmt.Sprintf("t%d", i)}); err != nil {
			t.Fatalf("准备文章失败: %v", err)
		}
		postIDs = append(postIDs, post.ID)
	}

	// 统计日志里访问 post_tags 的 SQL 条数。many2many Preload 会固定产生一条：
	// SELECT ... FROM tags JOIN post_tags ... WHERE post_tags.post_id IN (...)
	countTagQueries := func() int {
		n := 0
		for _, line := range strings.Split(buf.String(), "\n") {
			if strings.Contains(line, "post_tags") {
				n++
			}
		}
		return n
	}

	assertTwoTags := func(t *testing.T, post models.Post) {
		t.Helper()
		if len(post.Tags) != 2 {
			t.Fatalf("文章 %d 的标签数 = %d，期望 2: %+v", post.ID, len(post.Tags), post.Tags)
		}
		byName := tagsByName(post.Tags)
		if _, ok := byName["go"]; !ok {
			t.Fatalf("文章 %d 缺少公共标签 go: %+v", post.ID, post.Tags)
		}
	}

	t.Run("列表每页固定一条标签查询", func(t *testing.T) {
		for _, limit := range []int{1, 5} {
			buf.Reset()
			posts, total, err := repo.ListPublished(ctx, repository.PostListOptions{Limit: limit})
			if err != nil {
				t.Fatalf("查询失败: %v", err)
			}
			if total != 5 || len(posts) != limit {
				t.Fatalf("limit=%d 时 items=%d total=%d，期望 items=%d total=5",
					limit, len(posts), total, limit)
			}
			for _, post := range posts {
				assertTwoTags(t, post)
			}
			if got := countTagQueries(); got != 1 {
				t.Fatalf("limit=%d 时标签查询 %d 条，期望 1（N+1 会随页大小增长）\n%s",
					limit, got, buf.String())
			}
		}
	})

	t.Run("详情带标签", func(t *testing.T) {
		got, err := repo.FindByID(ctx, postIDs[0])
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		assertTwoTags(t, *got)
	})

	t.Run("公开详情带标签", func(t *testing.T) {
		got, err := repo.FindPublishedByID(ctx, postIDs[0])
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		assertTwoTags(t, *got)
	})

	t.Run("作者列表带标签", func(t *testing.T) {
		buf.Reset()
		posts, total, err := repo.ListByAuthor(ctx, user.ID, 5, 0)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 5 || len(posts) != 5 {
			t.Fatalf("items=%d total=%d，期望 5/5", len(posts), total)
		}
		for _, post := range posts {
			assertTwoTags(t, post)
		}
		if got := countTagQueries(); got != 1 {
			t.Fatalf("作者列表标签查询 %d 条，期望 1", got)
		}
	})

	t.Run("热门列表带标签", func(t *testing.T) {
		buf.Reset()
		posts, err := repo.ListHot(ctx, 5)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if len(posts) != 5 {
			t.Fatalf("items=%d，期望 5", len(posts))
		}
		for _, post := range posts {
			assertTwoTags(t, post)
		}
		if got := countTagQueries(); got != 1 {
			t.Fatalf("热门列表标签查询 %d 条，期望 1", got)
		}
	})
}

// tagFilterFixture 准备一组固定数据：
//
//	p1 已发布 [go, redis]   p2 已发布 [go]   p3 已发布 [redis]
//	p4 草稿   [go]          p5 已发布 [go] 但已软删   p6 已发布 无标签
func tagFilterFixture(t *testing.T, conn *gorm.DB) (repo repository.PostRepository, user *models.User, posts map[string]*models.Post) {
	t.Helper()

	repo = repository.NewPostRepository(conn)
	user = createUser(t, conn, "tag-filter")
	ctx := context.Background()

	posts = map[string]*models.Post{}
	mk := func(key, title string, status string, tags []string) {
		post := &models.Post{
			Title:   title,
			Content: "正文",
			UserID:  user.ID,
			Status:  status,
		}
		if err := repo.CreateWithTags(ctx, post, tags); err != nil {
			t.Fatalf("准备文章 %q 失败: %v", key, err)
		}
		posts[key] = post
	}

	mk("go_redis", "Go 并发入门", models.PostStatusPublished, []string{"go", "redis"})
	mk("go_only", "Go 测试技巧", models.PostStatusPublished, []string{"go"})
	mk("redis_only", "Redis 缓存实践", models.PostStatusPublished, []string{"redis"})
	mk("draft_go", "Go 草稿", models.PostStatusDraft, []string{"go"})
	mk("deleted_go", "Go 已删除", models.PostStatusPublished, []string{"go"})
	mk("none", "无标签文章", models.PostStatusPublished, nil)

	softDeletePost(t, conn, posts["deleted_go"])
	return repo, user, posts
}

func postIDsOf(posts []models.Post) map[uint]bool {
	out := make(map[uint]bool, len(posts))
	for _, post := range posts {
		out[post.ID] = true
	}
	return out
}

func TestListPostsFilteredByTag(t *testing.T) {
	_, conn := newTestEnv(t)
	repo, _, posts := tagFilterFixture(t, conn)
	ctx := context.Background()

	t.Run("单标签精确匹配且排除草稿与已删", func(t *testing.T) {
		got, total, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: "go", Limit: 10})
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 2 || len(got) != 2 {
			t.Fatalf("items=%d total=%d，期望 2/2（草稿与软删不计）", len(got), total)
		}
		ids := postIDsOf(got)
		for _, key := range []string{"go_redis", "go_only"} {
			if !ids[posts[key].ID] {
				t.Fatalf("结果缺少 %s", key)
			}
		}

		// 每篇仍带完整标签集合（筛选只影响命中，不影响 Preload）。
		for _, post := range got {
			if len(post.Tags) == 0 {
				t.Fatalf("文章 %d 没有 Preload 到标签", post.ID)
			}
		}
	})

	t.Run("另一个标签", func(t *testing.T) {
		got, total, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: "redis", Limit: 10})
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 2 || len(got) != 2 {
			t.Fatalf("items=%d total=%d，期望 2/2", len(got), total)
		}
		ids := postIDsOf(got)
		if !ids[posts["go_redis"].ID] || !ids[posts["redis_only"].ID] {
			t.Fatalf("redis 结果不对: %+v", ids)
		}
	})

	t.Run("不存在的标签返回空切片", func(t *testing.T) {
		got, total, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: "nope", Limit: 10})
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 0 || len(got) != 0 {
			t.Fatalf("items=%d total=%d，期望 0/0", len(got), total)
		}
		if got == nil {
			t.Fatal("空结果返回 nil，期望空切片")
		}
	})
}

func TestListPostsTagAndSearchCombined(t *testing.T) {
	_, conn := newTestEnv(t)
	repo, _, posts := tagFilterFixture(t, conn)
	ctx := context.Background()

	t.Run("标签与搜索同时命中", func(t *testing.T) {
		got, total, err := repo.ListPublished(ctx, repository.PostListOptions{
			Tag: "go", Query: "并发", Limit: 10,
		})
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 1 || len(got) != 1 || got[0].ID != posts["go_redis"].ID {
			t.Fatalf("items=%+v total=%d，期望只有 go_redis", got, total)
		}
	})

	t.Run("标签命中但搜索不命中", func(t *testing.T) {
		got, total, err := repo.ListPublished(ctx, repository.PostListOptions{
			Tag: "go", Query: "Redis", Limit: 10,
		})
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 0 || len(got) != 0 {
			t.Fatalf("items=%d total=%d，期望 0/0", len(got), total)
		}
	})

	t.Run("只搜索不带标签", func(t *testing.T) {
		got, total, err := repo.ListPublished(ctx, repository.PostListOptions{
			Query: "Go", Limit: 10,
		})
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 2 || len(got) != 2 {
			t.Fatalf("items=%d total=%d，期望 2/2（草稿、软删、无标签都不命中）", len(got), total)
		}
	})
}

func TestListPostsTagTotalMatchesItems(t *testing.T) {
	_, conn := newTestEnv(t)
	repo, _, _ := tagFilterFixture(t, conn)
	ctx := context.Background()

	// count 和列表走同一套 JOIN：分页只裁 items，total 永远是完整的 2。
	first, total, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: "go", Limit: 1, Offset: 0})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(first) != 1 || total != 2 {
		t.Fatalf("limit=1 时 items=%d total=%d，期望 1/2", len(first), total)
	}

	second, total, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: "go", Limit: 1, Offset: 1})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if len(second) != 1 || total != 2 {
		t.Fatalf("offset=1 时 items=%d total=%d，期望 1/2", len(second), total)
	}
	if first[0].ID == second[0].ID {
		t.Fatalf("两页返回了同一篇文章 %d", first[0].ID)
	}

	all, total, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: "go", Limit: 10})
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if int64(len(all)) != total {
		t.Fatalf("不分页时 items=%d 与 total=%d 不一致", len(all), total)
	}
}

// TestConcurrentTagUpsertSameName 50 篇并发文章挂同一个新标签：
// 唯一约束 + ON CONFLICT 决定 tags 只能有一行，所有关联都要成功。
func TestConcurrentTagUpsertSameName(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	owner := createUser(t, conn, "tag-concurrent")
	ctx := context.Background()

	const goroutines = 50
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			post := &models.Post{
				Title:   fmt.Sprintf("并发文章 %02d", i),
				Content: "正文",
				UserID:  owner.ID,
			}
			if err := repo.CreateWithTags(ctx, post, []string{"same"}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("并发创建失败: %v", err)
	}
	if t.Failed() {
		return
	}

	var tagCount, postCount, linkCount int64
	if err := conn.Raw(`SELECT count(*) FROM tags WHERE name = 'same'`).Scan(&tagCount).Error; err != nil {
		t.Fatalf("统计标签失败: %v", err)
	}
	if err := conn.Model(&models.Post{}).Where("user_id = ?", owner.ID).Count(&postCount).Error; err != nil {
		t.Fatalf("统计文章失败: %v", err)
	}
	if err := conn.Raw(`
		SELECT count(*)
		FROM post_tags pt
		JOIN tags t ON t.id = pt.tag_id
		WHERE t.name = 'same'`).Scan(&linkCount).Error; err != nil {
		t.Fatalf("统计关联失败: %v", err)
	}

	if tagCount != 1 {
		t.Fatalf("tags 行数 = %d，期望 1（同名标签只能一行）", tagCount)
	}
	if postCount != goroutines || linkCount != goroutines {
		t.Fatalf("posts=%d links=%d，期望 %d/%d", postCount, linkCount, goroutines, goroutines)
	}
}

// TestConcurrentTagReplace 50 个并发请求整体替换同一篇文章的标签：
// 事务串行化后最终只能是某一组完整标签，不能出现半组或 500。
func TestConcurrentTagReplace(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	owner := createUser(t, conn, "tag-replace")
	ctx := context.Background()

	post := &models.Post{Title: "并发替换", Content: "正文", UserID: owner.ID}
	if err := repo.CreateWithTags(ctx, post, []string{"init"}); err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	const goroutines = 50
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tags := []string{
				fmt.Sprintf("k%02d-a", i),
				fmt.Sprintf("k%02d-b", i),
			}
			if _, err := repo.UpdateFieldsWithTags(ctx, post.ID, owner.ID, nil, &tags); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("并发替换失败: %v", err)
	}
	if t.Failed() {
		return
	}

	names := postTagNames(t, conn, post.ID)
	if len(names) != 2 {
		t.Fatalf("最终标签 = %v，期望恰好 2 个（一组完整替换）", names)
	}
	if !strings.HasSuffix(names[0], "-a") || !strings.HasSuffix(names[1], "-b") {
		t.Fatalf("最终标签 = %v，不是同一组 kNN-a/kNN-b", names)
	}
	if strings.TrimSuffix(names[0], "-a") != strings.TrimSuffix(names[1], "-b") {
		t.Fatalf("最终标签 = %v，来自不同组", names)
	}
}

// TestCreatePostTagsRollbackOnFailure 标签写入失败时，已经插入的文章行必须一起回滚。
func TestCreatePostTagsRollbackOnFailure(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	owner := createUser(t, conn, "tag-create-rollback")
	ctx := context.Background()

	// 绕过 service 直接给 31 字符标签，让最后一步 upsert 在数据库报错。
	long := strings.Repeat("c", 31)
	post := &models.Post{Title: "应回滚的文章", Content: "正文", UserID: owner.ID}
	if err := repo.CreateWithTags(ctx, post, []string{long}); err == nil {
		t.Fatal("超长标签期望报错，实际成功")
	}

	var postCount, tagCount int64
	if err := conn.Model(&models.Post{}).Where("title = ?", "应回滚的文章").
		Count(&postCount).Error; err != nil {
		t.Fatalf("统计文章失败: %v", err)
	}
	if err := conn.Raw(`SELECT count(*) FROM tags`).Scan(&tagCount).Error; err != nil {
		t.Fatalf("统计标签失败: %v", err)
	}
	if postCount != 0 {
		t.Fatalf("posts 行数 = %d，期望 0（事务回滚）", postCount)
	}
	if tagCount != 0 {
		t.Fatalf("tags 行数 = %d，期望 0（事务回滚）", tagCount)
	}
}

// TestUpdateTagsRollbackOnPostFailure 文章字段写入失败时，标签替换不能生效。
func TestUpdateTagsRollbackOnPostFailure(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	owner := createUser(t, conn, "tag-update-rollback")
	ctx := context.Background()

	post := &models.Post{Title: "原文", Content: "正文", UserID: owner.ID}
	if err := repo.CreateWithTags(ctx, post, []string{"go"}); err != nil {
		t.Fatalf("准备文章失败: %v", err)
	}

	// posts.title 是 varchar(200)，300 字符会在 UPDATE 时被数据库拒绝。
	updates := map[string]any{"title": strings.Repeat("x", 300)}
	tags := []string{"rust"}
	if _, err := repo.UpdateFieldsWithTags(ctx, post.ID, owner.ID, updates, &tags); err == nil {
		t.Fatal("超长标题期望报错，实际成功")
	}

	if got := postTitle(t, conn, post.ID); got != "原文" {
		t.Fatalf("标题 = %q，期望仍是 %q", got, "原文")
	}
	assertTagNames(t, conn, post.ID, []string{"go"})

	var rustCount int64
	if err := conn.Raw(`SELECT count(*) FROM tags WHERE name = 'rust'`).
		Scan(&rustCount).Error; err != nil {
		t.Fatalf("统计标签失败: %v", err)
	}
	if rustCount != 0 {
		t.Fatalf("rust 标签行数 = %d，期望 0（标签替换未生效）", rustCount)
	}
}

// TestListPostsQueryCountBounded 按标签筛选时，SQL 条数不随页大小增长：
// 固定为 count、文章页、标签 Preload 三条。
func TestListPostsQueryCountBounded(t *testing.T) {
	_, conn := newTestEnv(t)
	logged, buf := openLoggedSession(t, conn)
	repo := repository.NewPostRepository(logged)
	owner := createUser(t, conn, "tag-query-count")
	ctx := context.Background()

	for i := 0; i < 10; i++ {
		post := &models.Post{
			Title:   fmt.Sprintf("文章 %02d", i),
			Content: "正文",
			UserID:  owner.ID,
			Status:  models.PostStatusPublished,
		}
		if err := repo.CreateWithTags(ctx, post, []string{"go", fmt.Sprintf("t%02d", i)}); err != nil {
			t.Fatalf("准备文章失败: %v", err)
		}
	}

	countQueries := func() (total, tagQueries int) {
		for _, line := range strings.Split(buf.String(), "\n") {
			if strings.Contains(line, "SELECT") {
				total++
			}
			if strings.Contains(line, "post_tags") {
				tagQueries++
			}
		}
		return total, tagQueries
	}

	var baseline int
	for _, limit := range []int{1, 5, 10} {
		buf.Reset()
		got, totalRows, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: "go", Limit: limit})
		if err != nil {
			t.Fatalf("limit=%d 查询失败: %v", limit, err)
		}
		if totalRows != 10 || len(got) != limit {
			t.Fatalf("limit=%d 时 items=%d total=%d，期望 %d/10", limit, len(got), totalRows, limit)
		}

		total, tagQueries := countQueries()
		// 筛选查询固定三条含 post_tags 的 SQL：count 一条、文章页一条、Preload 一条。
		// 条数与页大小无关；N+1 会随 limit 增长。
		if tagQueries != 3 {
			t.Fatalf("limit=%d 时含 post_tags 的 SQL %d 条，期望固定 3 条\n%s",
				limit, tagQueries, buf.String())
		}
		if baseline == 0 {
			baseline = total
		} else if total != baseline {
			t.Fatalf("limit=%d 时 SQL 总数 %d，期望与 limit=1 相同（%d）\n%s",
				limit, total, baseline, buf.String())
		}
	}
}
