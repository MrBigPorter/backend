// Package migrations_test 验证迁移脚本本身：建出来的结构对不对、能不能回滚、能不能重建。
// 使用独立 schema migrations_test，不碰其它测试的数据。
package migrations_test

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"blog/db"
	"blog/migrations"

	"gorm.io/gorm"
)

const testSchema = "migrations_test"

// setupMigrationSchema 重建独立 schema，返回带 search_path 的 DSN。
// 所有迁移和断言都只在这个 schema 里发生。
func setupMigrationSchema(t *testing.T) string {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过迁移测试")
	}

	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := admin.DB(); err == nil {
			sqlDB.Close()
		}
	})

	// 每次从干净 schema 开始，避免上次失败留下的半成品干扰。
	if err := admin.Exec("DROP SCHEMA IF EXISTS " + testSchema + " CASCADE").Error; err != nil {
		t.Fatalf("清理测试 schema 失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + testSchema).Error; err != nil {
		t.Fatalf("创建测试 schema 失败: %v", err)
	}
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA IF EXISTS " + testSchema + " CASCADE")
	})

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", testSchema)
	u.RawQuery = q.Encode()
	return u.String()
}

func openScopedDB(t *testing.T, dsn string) *gorm.DB {
	t.Helper()

	conn, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	})
	return conn
}

func assertVersion(t *testing.T, dsn string, want uint) {
	t.Helper()

	version, dirty, err := migrations.Version(dsn)
	if err != nil {
		t.Fatalf("读取迁移版本失败: %v", err)
	}
	if dirty {
		t.Fatal("迁移处于 dirty 状态")
	}
	if version != want {
		t.Fatalf("迁移版本 = %d，期望 %d", version, want)
	}
}

func tableExists(t *testing.T, conn *gorm.DB, table string) bool {
	t.Helper()

	var n int64
	err := conn.Raw(`
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = ? AND table_name = ?`, testSchema, table).Scan(&n).Error
	if err != nil {
		t.Fatalf("查询表 %s 失败: %v", table, err)
	}
	return n == 1
}

func indexExists(t *testing.T, conn *gorm.DB, table, index string) bool {
	t.Helper()

	var n int64
	err := conn.Raw(`
		SELECT count(*) FROM pg_indexes
		WHERE schemaname = ? AND tablename = ? AND indexname = ?`,
		testSchema, table, index).Scan(&n).Error
	if err != nil {
		t.Fatalf("查询索引 %s 失败: %v", index, err)
	}
	return n == 1
}

func assertTables(t *testing.T, conn *gorm.DB, want map[string]bool) {
	t.Helper()

	for table, exists := range want {
		if got := tableExists(t, conn, table); got != exists {
			t.Fatalf("表 %s 存在 = %v，期望 %v", table, got, exists)
		}
	}
}

func assertCommentsSchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	// 1. 文章外键必须存在且级联删除（confdeltype='c'）。
	var fk struct {
		DeleteRule string
		RefTable   string
	}
	err := conn.Raw(`
		SELECT confdeltype::text AS delete_rule, confrelid::regclass::text AS ref_table
		FROM pg_constraint
		WHERE conname = 'comments_post_id_fkey' AND conrelid = ?::regclass`,
		testSchema+".comments").Scan(&fk).Error
	if err != nil {
		t.Fatalf("查询文章外键失败: %v", err)
	}
	if fk.DeleteRule != "c" {
		t.Fatalf("comments.post_id 外键动作 = %q，期望 c（CASCADE）", fk.DeleteRule)
	}
	if !strings.HasSuffix(fk.RefTable, "posts") {
		t.Fatalf("comments.post_id 引用表 = %q，期望 posts", fk.RefTable)
	}

	// 2. 四个查询索引。
	var indexes []string
	err = conn.Raw(`
		SELECT indexname FROM pg_indexes
		WHERE schemaname = ? AND tablename = 'comments'`, testSchema).Scan(&indexes).Error
	if err != nil {
		t.Fatalf("查询索引失败: %v", err)
	}
	wantIndexes := []string{
		"idx_comments_post_id",
		"idx_comments_user_id",
		"idx_comments_status",
		"idx_comments_deleted_at",
	}
	for _, want := range wantIndexes {
		found := false
		for _, got := range indexes {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("缺少索引 %s，实际: %v", want, indexes)
		}
	}

	// 3. 两个 CHECK：内容长度、状态枚举。
	var checks []string
	err = conn.Raw(`
		SELECT conname FROM pg_constraint
		WHERE conrelid = ?::regclass AND contype = 'c'`,
		testSchema+".comments").Scan(&checks).Error
	if err != nil {
		t.Fatalf("查询 CHECK 失败: %v", err)
	}
	for _, want := range []string{"comments_content_check", "comments_status_check"} {
		found := false
		for _, got := range checks {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("缺少 CHECK %s，实际: %v", want, checks)
		}
	}

	// 4. status 非空且默认 pending；content 非空。
	var status struct {
		IsNullable    string
		ColumnDefault string
	}
	err = conn.Raw(`
		SELECT is_nullable, column_default FROM information_schema.columns
		WHERE table_schema = ? AND table_name = 'comments' AND column_name = 'status'`,
		testSchema).Scan(&status).Error
	if err != nil {
		t.Fatalf("查询 status 列失败: %v", err)
	}
	if status.IsNullable != "NO" {
		t.Fatalf("status 可空，期望 NOT NULL")
	}
	if !strings.Contains(status.ColumnDefault, "pending") {
		t.Fatalf("status 默认值 = %q，期望 pending", status.ColumnDefault)
	}

	var contentNullable string
	err = conn.Raw(`
		SELECT is_nullable FROM information_schema.columns
		WHERE table_schema = ? AND table_name = 'comments' AND column_name = 'content'`,
		testSchema).Scan(&contentNullable).Error
	if err != nil {
		t.Fatalf("查询 content 列失败: %v", err)
	}
	if contentNullable != "NO" {
		t.Fatalf("content 可空，期望 NOT NULL")
	}
}

// TestMigrationUpDownUp 走一次完整生命周期：
// up 建全表与列表索引 → down 1 只删索引 → up 再建回来。
func TestMigrationUpDownUp(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	// 1. up：三个版本都执行，版本应为 3。
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	assertVersion(t, dsn, 3)
	assertTables(t, conn, map[string]bool{
		"users":    true,
		"posts":    true,
		"comments": true,
	})
	assertCommentsSchema(t, conn)
	if !indexExists(t, conn, "posts", "idx_posts_created_at_id") {
		t.Fatal("up 后缺少索引 idx_posts_created_at_id")
	}

	// 2. down 1：只回滚 000003，索引删除，三张表都保留。
	if err := migrations.Down(dsn, 1); err != nil {
		t.Fatalf("回滚一步失败: %v", err)
	}
	assertVersion(t, dsn, 2)
	assertTables(t, conn, map[string]bool{
		"users":    true,
		"posts":    true,
		"comments": true,
	})
	if indexExists(t, conn, "posts", "idx_posts_created_at_id") {
		t.Fatal("down 1 后索引 idx_posts_created_at_id 仍然存在")
	}

	// 3. 再 up：索引能重新建出来，结构不变。
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("重新 up 失败: %v", err)
	}
	assertVersion(t, dsn, 3)
	if !indexExists(t, conn, "posts", "idx_posts_created_at_id") {
		t.Fatal("重新 up 后索引 idx_posts_created_at_id 没有恢复")
	}
	if !tableExists(t, conn, "comments") {
		t.Fatal("重新 up 后 comments 表没有恢复")
	}
	assertCommentsSchema(t, conn)
}
