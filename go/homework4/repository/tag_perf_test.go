//go:build perf

package repository_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"blog/repository"
)

// TestTagFilterQueryPlanUsesIndex 只在 `go test -tags=perf` 时编译运行。
// 造 10 万篇文章、100 个标签、10 万行 post_tags，用 EXPLAIN (ANALYZE, BUFFERS)
// 确认按标签筛选走 idx_post_tags_tag_id，并检查实际列表查询耗时。
func TestTagFilterQueryPlanUsesIndex(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	owner := createUser(t, conn, "tag-perf")
	ctx := context.Background()

	const posts = 100000
	const tagTotal = 100

	if err := conn.Exec(fmt.Sprintf(`
		INSERT INTO posts (title, content, user_id, status, created_at, updated_at)
		SELECT 'perf ' || g, '正文', %d, 'published', now(), now()
		FROM generate_series(1, %d) g`, owner.ID, posts)).Error; err != nil {
		t.Fatalf("造文章失败: %v", err)
	}
	if err := conn.Exec(fmt.Sprintf(`
		INSERT INTO tags (name)
		SELECT 'perf-' || g FROM generate_series(1, %d) g`, tagTotal)).Error; err != nil {
		t.Fatalf("造标签失败: %v", err)
	}
	// 每篇文章挂一个标签，post_tags 共 10 万行；目标标签 perf-7 命中约 1000 篇。
	if err := conn.Exec(fmt.Sprintf(`
		INSERT INTO post_tags (post_id, tag_id)
		SELECT p.id, t.id
		FROM posts p
		JOIN tags t ON t.name = 'perf-' || (1 + (p.id %% %d))`, tagTotal)).Error; err != nil {
		t.Fatalf("造关联失败: %v", err)
	}
	// 新插入的数据要先 ANALYZE，规划器才会按真实分布选索引。
	if err := conn.Exec(`ANALYZE posts, tags, post_tags`).Error; err != nil {
		t.Fatalf("ANALYZE 失败: %v", err)
	}

	const target = "perf-7"
	rows, err := conn.Raw(`
		EXPLAIN (ANALYZE, BUFFERS)
		SELECT count(*)
		FROM posts
		JOIN post_tags pt ON pt.post_id = posts.id
		JOIN tags t ON t.id = pt.tag_id
		WHERE t.name = ? AND posts.status = 'published' AND posts.deleted_at IS NULL`,
		target).Rows()
	if err != nil {
		t.Fatalf("EXPLAIN 失败: %v", err)
	}
	defer rows.Close()

	var plan []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("读取执行计划失败: %v", err)
		}
		plan = append(plan, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历执行计划失败: %v", err)
	}

	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "idx_post_tags_tag_id") {
		t.Fatalf("按标签筛选没有走 idx_post_tags_tag_id:\n%s", joined)
	}

	start := time.Now()
	got, total, err := repo.ListPublished(ctx, repository.PostListOptions{Tag: target, Limit: 10})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("按标签查询失败: %v", err)
	}
	if total != posts/tagTotal || len(got) != 10 {
		t.Fatalf("total=%d items=%d，期望 %d/10", total, len(got), posts/tagTotal)
	}
	t.Logf("tag=%s total=%d，列表 10 条耗时 %s", target, total, elapsed)
	if elapsed > 2*time.Second {
		t.Fatalf("按标签列表耗时 %s，超过 2s", elapsed)
	}
}
