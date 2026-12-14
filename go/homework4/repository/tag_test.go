package repository_test

import (
	"context"
	"testing"

	"blog/models"
	"blog/repository"
)

// tagsByName 把返回的标签按名字建索引。RETURNING 的行序不保证与输入一致，
// 断言时按名字取，不假设顺序。
func tagsByName(tags []models.Tag) map[string]models.Tag {
	out := make(map[string]models.Tag, len(tags))
	for _, tag := range tags {
		out[tag.Name] = tag
	}
	return out
}

func TestTagUpsertCreatesAndReuses(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewTagRepository(conn)
	ctx := context.Background()

	first, err := repo.UpsertByNames(ctx, []string{"go", "redis"})
	if err != nil {
		t.Fatalf("首次 upsert 失败: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("首次返回 %d 个标签，期望 2", len(first))
	}
	firstByName := tagsByName(first)
	for _, name := range []string{"go", "redis"} {
		tag, ok := firstByName[name]
		if !ok {
			t.Fatalf("首次结果缺少标签 %q: %+v", name, first)
		}
		if tag.ID == 0 {
			t.Fatalf("标签 %q 的 ID 没有回填", name)
		}
	}

	// 第二次：go 已存在应复用原 ID，rust 新建。
	second, err := repo.UpsertByNames(ctx, []string{"go", "rust"})
	if err != nil {
		t.Fatalf("第二次 upsert 失败: %v", err)
	}
	secondByName := tagsByName(second)
	if secondByName["go"].ID != firstByName["go"].ID {
		t.Fatalf("go 的 ID 变了：%d → %d，期望复用",
			firstByName["go"].ID, secondByName["go"].ID)
	}
	if secondByName["rust"].ID == 0 {
		t.Fatal("新标签 rust 没有拿到 ID")
	}

	var count int64
	if err := conn.Raw(`SELECT count(*) FROM tags`).Scan(&count).Error; err != nil {
		t.Fatalf("查询标签数量失败: %v", err)
	}
	if count != 3 {
		t.Fatalf("tags 行数 = %d，期望 3（go 复用，不新增）", count)
	}

	// 空输入不执行 SQL，也不报错。
	empty, err := repo.UpsertByNames(ctx, nil)
	if err != nil {
		t.Fatalf("空输入 upsert 失败: %v", err)
	}
	if empty != nil {
		t.Fatalf("空输入返回 %+v，期望 nil", empty)
	}
}

func TestTagListCountsOnlyPublished(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewTagRepository(conn)
	ctx := context.Background()

	tags, err := repo.UpsertByNames(ctx, []string{"unused", "go", "redis"})
	if err != nil {
		t.Fatalf("创建标签失败: %v", err)
	}
	byName := tagsByName(tags)

	user := createUser(t, conn, "tag-count")
	published := createPostWithStatus(t, conn, user.ID, "已发布", models.PostStatusPublished)
	draft := createPost(t, conn, user.ID, "草稿")
	deleted := createPostWithStatus(t, conn, user.ID, "已删除", models.PostStatusPublished)
	softDeletePost(t, conn, deleted)

	link := func(postID uint, name string) {
		t.Helper()
		if err := conn.Exec(`INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)`,
			postID, byName[name].ID).Error; err != nil {
			t.Fatalf("插入关联失败: %v", err)
		}
	}
	link(published.ID, "go")
	link(published.ID, "redis")
	link(draft.ID, "go")   // 草稿不应计数
	link(deleted.ID, "go") // 软删文章不应计数

	counts, err := repo.ListWithPublishedCount(ctx)
	if err != nil {
		t.Fatalf("查询标签列表失败: %v", err)
	}
	if len(counts) != 3 {
		t.Fatalf("返回 %d 个标签，期望 3（含 0 篇的标签）: %+v", len(counts), counts)
	}

	// 只算已发布未软删：go=1（草稿、软删不计），redis=1，unused=0。
	// 排序：文章数降序、同数按名字升序。
	want := []repository.TagCount{
		{Name: "go", PostCount: 1},
		{Name: "redis", PostCount: 1},
		{Name: "unused", PostCount: 0},
	}
	for i := range want {
		if counts[i] != want[i] {
			t.Fatalf("第 %d 项 = %+v，期望 %+v（完整结果 %+v）", i, counts[i], want[i], counts)
		}
	}
}

func TestTagListEmptyReturnsEmptySlice(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewTagRepository(conn)

	counts, err := repo.ListWithPublishedCount(context.Background())
	if err != nil {
		t.Fatalf("查询空标签列表失败: %v", err)
	}
	if counts == nil {
		t.Fatal("空结果返回 nil，期望空切片（JSON 输出 [] 而不是 null）")
	}
	if len(counts) != 0 {
		t.Fatalf("空结果长度 = %d，期望 0", len(counts))
	}
}
