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

func indexIsValid(t *testing.T, conn *gorm.DB, index string) bool {
	t.Helper()

	var valid bool
	err := conn.Raw(`
		SELECT indisvalid FROM pg_index
		WHERE indexrelid = to_regclass(?)`, testSchema+"."+index).Scan(&valid).Error
	if err != nil {
		t.Fatalf("查询索引 %s 有效性失败: %v", index, err)
	}
	return valid
}

func indexDefinition(t *testing.T, conn *gorm.DB, index string) string {
	t.Helper()

	var def string
	err := conn.Raw(`SELECT pg_get_indexdef(to_regclass(?))`, testSchema+"."+index).Scan(&def).Error
	if err != nil {
		t.Fatalf("查询索引 %s 定义失败: %v", index, err)
	}
	return def
}

func extensionExists(t *testing.T, conn *gorm.DB, name string) bool {
	t.Helper()

	var n int64
	err := conn.Raw(`SELECT count(*) FROM pg_extension WHERE extname = ?`, name).Scan(&n).Error
	if err != nil {
		t.Fatalf("查询扩展 %s 失败: %v", name, err)
	}
	return n == 1
}

// assertQueryIndexes 断言 000005 的三个部分索引存在、indisvalid=true，
// 且定义里的列、opclass 与 WHERE 条件符合预期。
func assertQueryIndexes(t *testing.T, conn *gorm.DB) {
	t.Helper()

	checks := []struct {
		table      string
		index      string
		substrings []string
	}{
		{
			table: "posts",
			index: "idx_posts_title_trgm",
			substrings: []string{
				"USING gin", "gin_trgm_ops", "status = 'published'", "deleted_at IS NULL",
			},
		},
		{
			table: "posts",
			index: "idx_posts_hot",
			substrings: []string{
				"view_count DESC", "id DESC", "status = 'published'", "deleted_at IS NULL",
			},
		},
		{
			table: "comments",
			index: "idx_comments_post_status_created_id",
			substrings: []string{
				"post_id", "status", "created_at", "id", "deleted_at IS NULL",
			},
		},
	}

	for _, c := range checks {
		if !indexExists(t, conn, c.table, c.index) {
			t.Fatalf("缺少索引 %s", c.index)
		}
		if !indexIsValid(t, conn, c.index) {
			t.Fatalf("索引 %s 的 indisvalid=false", c.index)
		}
		def := indexDefinition(t, conn, c.index)
		for _, want := range c.substrings {
			if !strings.Contains(def, want) {
				t.Fatalf("索引 %s 定义缺少 %q，实际: %s", c.index, want, def)
			}
		}
	}
}

// assertFileUploadSchema 断言 000006 的三张表、关键列/约束与索引。
func assertFileUploadSchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	assertTables(t, conn, map[string]bool{
		"files":            true,
		"video_transcodes": true,
		"outbox":           true,
	})

	status := getColumn(t, conn, "files", "status")
	if status.IsNullable != "NO" || !strings.Contains(status.ColumnDefault, "pending") {
		t.Fatalf("files.status = %+v，期望 NOT NULL DEFAULT pending", status)
	}
	attached := getColumn(t, conn, "files", "attached_at")
	if attached.IsNullable != "YES" {
		t.Fatal("files.attached_at 不可空，期望可空")
	}

	var fkDelete string
	err := conn.Raw(`
		SELECT confdeltype::text FROM pg_constraint
		WHERE conname = 'video_transcodes_file_id_fkey' AND conrelid = ?::regclass`,
		testSchema+".video_transcodes").Scan(&fkDelete).Error
	if err != nil {
		t.Fatalf("查询 video_transcodes 外键失败: %v", err)
	}
	if fkDelete != "c" {
		t.Fatalf("video_transcodes.file_id 外键动作 = %q，期望 c（CASCADE）", fkDelete)
	}

	for table, indexes := range map[string][]string{
		"files": {
			"files_incoming_key_uidx", "files_final_key_uidx",
			"idx_files_user_status_created", "idx_files_user_purpose_status",
			"idx_files_pending_expires", "idx_files_attached",
		},
		"video_transcodes": {
			"video_transcodes_file_id_key",
			"idx_video_transcodes_status_updated", "idx_video_transcodes_locked",
		},
		"outbox": {"idx_outbox_pending", "idx_outbox_published"},
	} {
		for _, idx := range indexes {
			if !indexExists(t, conn, table, idx) {
				t.Fatalf("缺少索引 %s.%s", table, idx)
			}
		}
	}

	// 9.7：清理查询要有「只含已发布行」的部分索引，列顺序 (published_at, id)。
	if !indexIsValid(t, conn, "idx_outbox_published") {
		t.Fatal("索引 idx_outbox_published 的 indisvalid=false")
	}
	def := indexDefinition(t, conn, "idx_outbox_published")
	for _, want := range []string{"published_at, id", "published_at IS NOT NULL"} {
		if !strings.Contains(def, want) {
			t.Fatalf("索引 idx_outbox_published 定义缺少 %q，实际: %s", want, def)
		}
	}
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

func columnExists(t *testing.T, conn *gorm.DB, table, column string) bool {
	t.Helper()

	var n int64
	err := conn.Raw(`
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema = ? AND table_name = ? AND column_name = ?`,
		testSchema, table, column).Scan(&n).Error
	if err != nil {
		t.Fatalf("查询列 %s.%s 失败: %v", table, column, err)
	}
	return n == 1
}

type columnInfo struct {
	DataType      string
	IsNullable    string
	ColumnDefault string
}

func getColumn(t *testing.T, conn *gorm.DB, table, column string) columnInfo {
	t.Helper()

	var info columnInfo
	err := conn.Raw(`
		SELECT data_type, is_nullable, coalesce(column_default, '') AS column_default
		FROM information_schema.columns
		WHERE table_schema = ? AND table_name = ? AND column_name = ?`,
		testSchema, table, column).Scan(&info).Error
	if err != nil {
		t.Fatalf("查询列 %s.%s 失败: %v", table, column, err)
	}
	if info.DataType == "" {
		t.Fatalf("列 %s.%s 不存在", table, column)
	}
	return info
}

// assertPostsLifecycleSchema 断言 000004 加出来的三列、CHECK 和三个部分索引。
func assertPostsLifecycleSchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	status := getColumn(t, conn, "posts", "status")
	if status.DataType != "text" {
		t.Fatalf("posts.status 类型 = %q，期望 text", status.DataType)
	}
	if status.IsNullable != "NO" {
		t.Fatalf("posts.status 可空，期望 NOT NULL")
	}
	if !strings.Contains(status.ColumnDefault, "draft") {
		t.Fatalf("posts.status 默认值 = %q，期望 draft", status.ColumnDefault)
	}

	viewCount := getColumn(t, conn, "posts", "view_count")
	if viewCount.DataType != "bigint" {
		t.Fatalf("posts.view_count 类型 = %q，期望 bigint", viewCount.DataType)
	}
	if viewCount.IsNullable != "NO" {
		t.Fatalf("posts.view_count 可空，期望 NOT NULL")
	}
	if !strings.Contains(viewCount.ColumnDefault, "0") {
		t.Fatalf("posts.view_count 默认值 = %q，期望 0", viewCount.ColumnDefault)
	}

	deletedAt := getColumn(t, conn, "posts", "deleted_at")
	if deletedAt.DataType != "timestamp with time zone" {
		t.Fatalf("posts.deleted_at 类型 = %q，期望 timestamptz", deletedAt.DataType)
	}
	if deletedAt.IsNullable != "YES" {
		t.Fatalf("posts.deleted_at 不可空，软删除要求可空")
	}

	// status 只能是 draft / published。
	var checkDef string
	err := conn.Raw(`
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'posts_status_check' AND conrelid = ?::regclass`,
		testSchema+".posts").Scan(&checkDef).Error
	if err != nil {
		t.Fatalf("查询 posts_status_check 失败: %v", err)
	}
	if !strings.Contains(checkDef, "draft") || !strings.Contains(checkDef, "published") {
		t.Fatalf("posts_status_check 定义 = %q，期望包含 draft 与 published", checkDef)
	}

	for _, idx := range []string{
		"idx_posts_status_created_at_id",
		"idx_posts_user_id_created_at_id",
		"idx_posts_deleted_at",
	} {
		if !indexExists(t, conn, "posts", idx) {
			t.Fatalf("缺少索引 %s", idx)
		}
	}
}

// insertUser 插入一个最小可用的用户，返回 id。posts.user_id 有外键。
// 000007 起 nickname NOT NULL 且没有默认值，必须显式给。
func insertUser(t *testing.T, conn *gorm.DB, username string) uint {
	t.Helper()

	var id uint
	err := conn.Raw(`
		INSERT INTO users (username, email, password, nickname)
		VALUES (?, ?, 'hash', ?) RETURNING id`,
		username, username+"@example.com", username).Scan(&id).Error
	if err != nil {
		t.Fatalf("插入用户失败: %v", err)
	}
	return id
}

// insertPreProfileUser 在 000007 之前的版本插入用户（那时还没有 nickname 列）。
func insertPreProfileUser(t *testing.T, conn *gorm.DB, username string) uint {
	t.Helper()

	var id uint
	err := conn.Raw(`
		INSERT INTO users (username, email, password)
		VALUES (?, ?, 'hash') RETURNING id`,
		username, username+"@example.com").Scan(&id).Error
	if err != nil {
		t.Fatalf("插入旧版用户失败: %v", err)
	}
	return id
}

// assertUserProfileSchema 断言 000007 的资料列、外键、角色约束与两个索引。
func assertUserProfileSchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	nickname := getColumn(t, conn, "users", "nickname")
	if nickname.DataType != "character varying" {
		t.Fatalf("users.nickname 类型 = %q，期望 character varying", nickname.DataType)
	}
	if nickname.IsNullable != "NO" {
		t.Fatal("users.nickname 可空，期望 NOT NULL")
	}

	avatarFileID := getColumn(t, conn, "users", "avatar_file_id")
	if avatarFileID.DataType != "bigint" {
		t.Fatalf("users.avatar_file_id 类型 = %q，期望 bigint", avatarFileID.DataType)
	}
	if avatarFileID.IsNullable != "YES" {
		t.Fatal("users.avatar_file_id 不可空，期望可空")
	}

	avatarURL := getColumn(t, conn, "users", "avatar_url")
	if avatarURL.DataType != "text" {
		t.Fatalf("users.avatar_url 类型 = %q，期望 text", avatarURL.DataType)
	}

	role := getColumn(t, conn, "users", "role")
	if role.DataType != "character varying" {
		t.Fatalf("users.role 类型 = %q，期望 character varying", role.DataType)
	}
	if role.IsNullable != "NO" {
		t.Fatal("users.role 可空，期望 NOT NULL")
	}
	if !strings.Contains(role.ColumnDefault, "user") {
		t.Fatalf("users.role 默认值 = %q，期望 user", role.ColumnDefault)
	}

	passwordUpdatedAt := getColumn(t, conn, "users", "password_updated_at")
	if passwordUpdatedAt.DataType != "timestamp with time zone" {
		t.Fatalf("users.password_updated_at 类型 = %q，期望 timestamptz", passwordUpdatedAt.DataType)
	}
	if passwordUpdatedAt.IsNullable != "YES" {
		t.Fatal("users.password_updated_at 不可空，期望可空")
	}

	// avatar_file_id 外键指向 files(id)，动作 ON DELETE SET NULL（confdeltype='n'）。
	var fkDelete string
	err := conn.Raw(`
		SELECT confdeltype::text FROM pg_constraint
		WHERE conname = 'users_avatar_file_id_fkey' AND conrelid = ?::regclass`,
		testSchema+".users").Scan(&fkDelete).Error
	if err != nil {
		t.Fatalf("查询 avatar_file_id 外键失败: %v", err)
	}
	if fkDelete != "n" {
		t.Fatalf("users.avatar_file_id 外键动作 = %q，期望 n（SET NULL）", fkDelete)
	}

	// role 只允许 user / admin。
	var checkDef string
	err = conn.Raw(`
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'users_role_check' AND conrelid = ?::regclass`,
		testSchema+".users").Scan(&checkDef).Error
	if err != nil {
		t.Fatalf("查询 users_role_check 失败: %v", err)
	}
	if !strings.Contains(checkDef, "user") || !strings.Contains(checkDef, "admin") {
		t.Fatalf("users_role_check 定义 = %q，期望包含 user 与 admin", checkDef)
	}

	// 邮箱唯一性换成 lower(email) 表达式索引，旧的大小写敏感索引应被替换。
	if !indexExists(t, conn, "users", "users_email_lower_uidx") {
		t.Fatal("缺少索引 users_email_lower_uidx")
	}
	if !indexIsValid(t, conn, "users_email_lower_uidx") {
		t.Fatal("索引 users_email_lower_uidx 的 indisvalid=false")
	}
	lowerDef := indexDefinition(t, conn, "users_email_lower_uidx")
	// PostgreSQL 会把表达式渲染成 lower((email)::text)，这里只断言唯一的 lower(email)。
	for _, want := range []string{"UNIQUE", "lower(", "email"} {
		if !strings.Contains(lowerDef, want) {
			t.Fatalf("索引 users_email_lower_uidx 定义缺少 %q，实际: %s", want, lowerDef)
		}
	}
	if indexExists(t, conn, "users", "idx_users_email") {
		t.Fatal("旧索引 idx_users_email 仍然存在，期望被 lower(email) 唯一索引替换")
	}

	// 审核队列只关心 pending 且未软删的评论，按 (created_at, id) 升序。
	if !indexExists(t, conn, "comments", "idx_comments_pending_created_at_id") {
		t.Fatal("缺少索引 idx_comments_pending_created_at_id")
	}
	if !indexIsValid(t, conn, "idx_comments_pending_created_at_id") {
		t.Fatal("索引 idx_comments_pending_created_at_id 的 indisvalid=false")
	}
	pendingDef := indexDefinition(t, conn, "idx_comments_pending_created_at_id")
	for _, want := range []string{"created_at", "id", "pending", "deleted_at IS NULL"} {
		if !strings.Contains(pendingDef, want) {
			t.Fatalf("索引 idx_comments_pending_created_at_id 定义缺少 %q，实际: %s", want, pendingDef)
		}
	}
}

// assertUserProfileDropped 断言 000007 down 之后资料列、约束与两个索引消失，
// 旧的大小写敏感唯一索引恢复。
func assertUserProfileDropped(t *testing.T, conn *gorm.DB) {
	t.Helper()

	for _, col := range []string{
		"nickname", "avatar_file_id", "avatar_url", "role", "password_updated_at",
	} {
		if columnExists(t, conn, "users", col) {
			t.Fatalf("down 后 users.%s 仍然存在", col)
		}
	}
	if indexExists(t, conn, "users", "users_email_lower_uidx") {
		t.Fatal("down 后 users_email_lower_uidx 仍然存在")
	}
	if !indexExists(t, conn, "users", "idx_users_email") {
		t.Fatal("down 后没有恢复 idx_users_email")
	}
	if indexExists(t, conn, "comments", "idx_comments_pending_created_at_id") {
		t.Fatal("down 后 idx_comments_pending_created_at_id 仍然存在")
	}

	var n int64
	err := conn.Raw(`
		SELECT count(*) FROM pg_constraint
		WHERE conname = 'users_role_check' AND conrelid = ?::regclass`,
		testSchema+".users").Scan(&n).Error
	if err != nil {
		t.Fatalf("查询 users_role_check 失败: %v", err)
	}
	if n != 0 {
		t.Fatal("down 后 users_role_check 仍然存在")
	}
}

// assertNotificationDeliverySchema 断言 000008 的表结构、状态约束、外键与三个索引。
func assertNotificationDeliverySchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	cols := []struct {
		name      string
		dataType  string
		nullable  string
		defaultIn string
	}{
		{"id", "bigint", "NO", ""},
		{"event_id", "text", "NO", ""},
		{"event_type", "character varying", "NO", ""},
		{"user_id", "bigint", "NO", ""},
		{"recipient_email", "character varying", "NO", ""},
		{"template_data", "jsonb", "NO", "{}"},
		{"status", "character varying", "NO", "pending"},
		{"attempts", "integer", "NO", "0"},
		{"max_attempts", "integer", "NO", "4"},
		{"next_run_at", "timestamp with time zone", "NO", "now"},
		{"locked_at", "timestamp with time zone", "YES", ""},
		{"worker_id", "text", "YES", ""},
		{"last_error", "text", "YES", ""},
		{"sent_at", "timestamp with time zone", "YES", ""},
		{"created_at", "timestamp with time zone", "NO", "now"},
		{"updated_at", "timestamp with time zone", "NO", "now"},
	}
	for _, want := range cols {
		got := getColumn(t, conn, "notification_deliveries", want.name)
		if got.DataType != want.dataType {
			t.Fatalf("notification_deliveries.%s 类型 = %q，期望 %q", want.name, got.DataType, want.dataType)
		}
		if got.IsNullable != want.nullable {
			t.Fatalf("notification_deliveries.%s is_nullable = %q，期望 %q", want.name, got.IsNullable, want.nullable)
		}
		if want.defaultIn != "" && !strings.Contains(got.ColumnDefault, want.defaultIn) {
			t.Fatalf("notification_deliveries.%s 默认值 = %q，期望包含 %q", want.name, got.ColumnDefault, want.defaultIn)
		}
	}

	if !indexExists(t, conn, "notification_deliveries", "notification_deliveries_event_id_key") {
		t.Fatal("缺少 event_id 唯一约束")
	}
	// 领取索引只覆盖 pending，按 (next_run_at, id)。
	if !indexExists(t, conn, "notification_deliveries", "idx_notification_deliveries_claim") {
		t.Fatal("缺少索引 idx_notification_deliveries_claim")
	}
	claimDef := indexDefinition(t, conn, "idx_notification_deliveries_claim")
	for _, want := range []string{"next_run_at", "id", "pending"} {
		if !strings.Contains(claimDef, want) {
			t.Fatalf("索引 idx_notification_deliveries_claim 定义缺少 %q，实际: %s", want, claimDef)
		}
	}
	// stale 回收索引只覆盖 processing。
	if !indexExists(t, conn, "notification_deliveries", "idx_notification_deliveries_stale") {
		t.Fatal("缺少索引 idx_notification_deliveries_stale")
	}
	staleDef := indexDefinition(t, conn, "idx_notification_deliveries_stale")
	for _, want := range []string{"locked_at", "processing"} {
		if !strings.Contains(staleDef, want) {
			t.Fatalf("索引 idx_notification_deliveries_stale 定义缺少 %q，实际: %s", want, staleDef)
		}
	}
	if !indexExists(t, conn, "notification_deliveries", "idx_notification_deliveries_user") {
		t.Fatal("缺少索引 idx_notification_deliveries_user")
	}

	// user_id 外键 ON DELETE CASCADE（confdeltype='c'）。
	var fkDelete string
	err := conn.Raw(`
		SELECT confdeltype::text FROM pg_constraint
		WHERE conname = 'notification_deliveries_user_id_fkey'
		  AND conrelid = ?::regclass`,
		testSchema+".notification_deliveries").Scan(&fkDelete).Error
	if err != nil {
		t.Fatalf("查询 notification_deliveries 外键失败: %v", err)
	}
	if fkDelete != "c" {
		t.Fatalf("user_id 外键动作 = %q，期望 c（CASCADE）", fkDelete)
	}

	// status 只允许四个终态/中间态。
	var checkDef string
	err = conn.Raw(`
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'notification_deliveries_status_check'
		  AND conrelid = ?::regclass`,
		testSchema+".notification_deliveries").Scan(&checkDef).Error
	if err != nil {
		t.Fatalf("查询 notification_deliveries_status_check 失败: %v", err)
	}
	for _, want := range []string{"pending", "processing", "sent", "failed"} {
		if !strings.Contains(checkDef, want) {
			t.Fatalf("status CHECK 定义缺少 %q，实际: %s", want, checkDef)
		}
	}
}

// assertEmailVerificationSchema 断言 000009 的验证时间列、token 表、外键与四个索引。
func assertEmailVerificationSchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	verified := getColumn(t, conn, "users", "email_verified_at")
	if verified.DataType != "timestamp with time zone" {
		t.Fatalf("users.email_verified_at 类型 = %q，期望 timestamptz", verified.DataType)
	}
	if verified.IsNullable != "YES" {
		t.Fatal("users.email_verified_at 不可空，期望可空")
	}

	cols := []struct {
		name      string
		dataType  string
		nullable  string
		defaultIn string
	}{
		{"id", "bigint", "NO", ""},
		{"user_id", "bigint", "NO", ""},
		{"token_hash", "character", "NO", ""},
		{"expires_at", "timestamp with time zone", "NO", ""},
		{"used_at", "timestamp with time zone", "YES", ""},
		{"created_at", "timestamp with time zone", "NO", "now"},
	}
	for _, want := range cols {
		got := getColumn(t, conn, "email_verification_tokens", want.name)
		if got.DataType != want.dataType {
			t.Fatalf("email_verification_tokens.%s 类型 = %q，期望 %q", want.name, got.DataType, want.dataType)
		}
		if got.IsNullable != want.nullable {
			t.Fatalf("email_verification_tokens.%s is_nullable = %q，期望 %q", want.name, got.IsNullable, want.nullable)
		}
		if want.defaultIn != "" && !strings.Contains(got.ColumnDefault, want.defaultIn) {
			t.Fatalf("email_verification_tokens.%s 默认值 = %q，期望包含 %q", want.name, got.ColumnDefault, want.defaultIn)
		}
	}

	// token_hash 是 char(64)：information_schema 只给 character，长度单独断言。
	var hashLen *int64
	err := conn.Raw(`
		SELECT character_maximum_length FROM information_schema.columns
		WHERE table_schema = ? AND table_name = 'email_verification_tokens' AND column_name = 'token_hash'`,
		testSchema).Scan(&hashLen).Error
	if err != nil {
		t.Fatalf("查询 token_hash 长度失败: %v", err)
	}
	if hashLen == nil || *hashLen != 64 {
		t.Fatalf("token_hash 长度 = %v，期望 64", hashLen)
	}

	if !indexExists(t, conn, "email_verification_tokens", "email_verification_tokens_token_hash_key") {
		t.Fatal("缺少 token_hash 唯一约束")
	}
	// 部分唯一索引：只约束未使用 token，保证每用户最多一条。
	if !indexExists(t, conn, "email_verification_tokens", "email_verification_tokens_user_unused_uidx") {
		t.Fatal("缺少索引 email_verification_tokens_user_unused_uidx")
	}
	if !indexIsValid(t, conn, "email_verification_tokens_user_unused_uidx") {
		t.Fatal("索引 email_verification_tokens_user_unused_uidx 的 indisvalid=false")
	}
	unusedDef := indexDefinition(t, conn, "email_verification_tokens_user_unused_uidx")
	for _, want := range []string{"UNIQUE", "user_id", "used_at IS NULL"} {
		if !strings.Contains(unusedDef, want) {
			t.Fatalf("索引 email_verification_tokens_user_unused_uidx 定义缺少 %q，实际: %s", want, unusedDef)
		}
	}
	if !indexExists(t, conn, "email_verification_tokens", "email_verification_tokens_expires_at_idx") {
		t.Fatal("缺少索引 email_verification_tokens_expires_at_idx")
	}
	if !indexExists(t, conn, "email_verification_tokens", "email_verification_tokens_user_created_idx") {
		t.Fatal("缺少索引 email_verification_tokens_user_created_idx")
	}
	createdDef := indexDefinition(t, conn, "email_verification_tokens_user_created_idx")
	for _, want := range []string{"user_id", "created_at DESC"} {
		if !strings.Contains(createdDef, want) {
			t.Fatalf("索引 email_verification_tokens_user_created_idx 定义缺少 %q，实际: %s", want, createdDef)
		}
	}

	// user_id 外键 ON DELETE CASCADE（confdeltype='c'）。
	var fkDelete string
	err = conn.Raw(`
		SELECT confdeltype::text FROM pg_constraint
		WHERE conname = 'email_verification_tokens_user_id_fkey'
		  AND conrelid = ?::regclass`,
		testSchema+".email_verification_tokens").Scan(&fkDelete).Error
	if err != nil {
		t.Fatalf("查询 email_verification_tokens 外键失败: %v", err)
	}
	if fkDelete != "c" {
		t.Fatalf("email_verification_tokens.user_id 外键动作 = %q，期望 c（CASCADE）", fkDelete)
	}
}

// assertEmailVerificationDropped 断言 000009 down 后 token 表与验证时间列消失。
func assertEmailVerificationDropped(t *testing.T, conn *gorm.DB) {
	t.Helper()

	if tableExists(t, conn, "email_verification_tokens") {
		t.Fatal("down 后 email_verification_tokens 仍然存在")
	}
	if columnExists(t, conn, "users", "email_verified_at") {
		t.Fatal("down 后 users.email_verified_at 仍然存在")
	}
}

// assertTagsSchema 断言 000010 的 tags/post_tags 结构：
// name 唯一、复合主键 (post_id, tag_id)、两个级联外键、按 tag_id 反查的索引。
func assertTagsSchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	assertTables(t, conn, map[string]bool{
		"tags":      true,
		"post_tags": true,
	})

	nameCol := getColumn(t, conn, "tags", "name")
	if nameCol.DataType != "character varying" {
		t.Fatalf("tags.name 类型 = %q，期望 character varying", nameCol.DataType)
	}
	if nameCol.IsNullable != "NO" {
		t.Fatal("tags.name 可空，期望 NOT NULL")
	}
	var nameLen *int64
	err := conn.Raw(`
		SELECT character_maximum_length FROM information_schema.columns
		WHERE table_schema = ? AND table_name = 'tags' AND column_name = 'name'`,
		testSchema).Scan(&nameLen).Error
	if err != nil {
		t.Fatalf("查询 tags.name 长度失败: %v", err)
	}
	if nameLen == nil || *nameLen != 30 {
		t.Fatalf("tags.name 长度 = %v，期望 30", nameLen)
	}
	if !indexExists(t, conn, "tags", "tags_name_key") {
		t.Fatal("缺少 tags.name 唯一约束")
	}

	// 复合主键必须正好是 (post_id, tag_id)，列顺序决定最左前缀能加速哪类查询。
	var pkCols []string
	err = conn.Raw(`
		SELECT a.attname
		FROM pg_constraint c
		CROSS JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord)
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum
		WHERE c.conrelid = ?::regclass AND c.contype = 'p'
		ORDER BY k.ord`, testSchema+".post_tags").Scan(&pkCols).Error
	if err != nil {
		t.Fatalf("查询 post_tags 主键失败: %v", err)
	}
	if len(pkCols) != 2 || pkCols[0] != "post_id" || pkCols[1] != "tag_id" {
		t.Fatalf("post_tags 主键列 = %v，期望 [post_id tag_id]", pkCols)
	}

	// 两个外键都必须存在且 ON DELETE CASCADE（confdeltype='c'）。
	for _, fk := range []struct {
		name     string
		refTable string
	}{
		{"post_tags_post_id_fkey", "posts"},
		{"post_tags_tag_id_fkey", "tags"},
	} {
		var got struct {
			DeleteRule string
			RefTable   string
		}
		err := conn.Raw(`
			SELECT confdeltype::text AS delete_rule, confrelid::regclass::text AS ref_table
			FROM pg_constraint
			WHERE conname = ? AND conrelid = ?::regclass`,
			fk.name, testSchema+".post_tags").Scan(&got).Error
		if err != nil {
			t.Fatalf("查询外键 %s 失败: %v", fk.name, err)
		}
		if got.DeleteRule != "c" {
			t.Fatalf("外键 %s 动作 = %q，期望 c（CASCADE）", fk.name, got.DeleteRule)
		}
		if !strings.HasSuffix(got.RefTable, fk.refTable) {
			t.Fatalf("外键 %s 引用表 = %q，期望 %s", fk.name, got.RefTable, fk.refTable)
		}
	}

	// 复合主键最左列是 post_id，按 tag_id 反查需要单独索引。
	if !indexExists(t, conn, "post_tags", "idx_post_tags_tag_id") {
		t.Fatal("缺少索引 idx_post_tags_tag_id")
	}
	if !indexIsValid(t, conn, "idx_post_tags_tag_id") {
		t.Fatal("索引 idx_post_tags_tag_id 的 indisvalid=false")
	}
	if def := indexDefinition(t, conn, "idx_post_tags_tag_id"); !strings.Contains(def, "tag_id") {
		t.Fatalf("索引 idx_post_tags_tag_id 定义缺少 tag_id，实际: %s", def)
	}
}

// assertTagsDropped 断言 000010 down 之后标签两张表消失。
func assertTagsDropped(t *testing.T, conn *gorm.DB) {
	t.Helper()

	assertTables(t, conn, map[string]bool{
		"tags":      false,
		"post_tags": false,
	})
}

// assertPostLikesSchema 断言 000011 的 posts.like_count 与 post_likes 结构：
// 非负 CHECK、复合主键 (user_id, post_id)、两个级联外键、按 post_id 的索引。
func assertPostLikesSchema(t *testing.T, conn *gorm.DB) {
	t.Helper()

	assertTables(t, conn, map[string]bool{"post_likes": true})

	likeCount := getColumn(t, conn, "posts", "like_count")
	if likeCount.DataType != "bigint" {
		t.Fatalf("posts.like_count 类型 = %q，期望 bigint", likeCount.DataType)
	}
	if likeCount.IsNullable != "NO" {
		t.Fatal("posts.like_count 可空，期望 NOT NULL")
	}
	if !strings.Contains(likeCount.ColumnDefault, "0") {
		t.Fatalf("posts.like_count 默认值 = %q，期望 0", likeCount.ColumnDefault)
	}

	var checkDef string
	err := conn.Raw(`
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'posts_like_count_check' AND conrelid = ?::regclass`,
		testSchema+".posts").Scan(&checkDef).Error
	if err != nil {
		t.Fatalf("查询 posts_like_count_check 失败: %v", err)
	}
	if !strings.Contains(checkDef, "like_count >= 0") {
		t.Fatalf("posts_like_count_check 定义 = %q，期望包含 like_count >= 0", checkDef)
	}

	for _, col := range []string{"user_id", "post_id"} {
		info := getColumn(t, conn, "post_likes", col)
		if info.DataType != "bigint" {
			t.Fatalf("post_likes.%s 类型 = %q，期望 bigint", col, info.DataType)
		}
		if info.IsNullable != "NO" {
			t.Fatalf("post_likes.%s 可空，期望 NOT NULL", col)
		}
	}
	createdAt := getColumn(t, conn, "post_likes", "created_at")
	if createdAt.DataType != "timestamp with time zone" || createdAt.IsNullable != "NO" {
		t.Fatalf("post_likes.created_at = %+v，期望 NOT NULL timestamptz", createdAt)
	}
	if !strings.Contains(createdAt.ColumnDefault, "now()") {
		t.Fatalf("post_likes.created_at 默认值 = %q，期望 now()", createdAt.ColumnDefault)
	}

	var pkCols []string
	err = conn.Raw(`
		SELECT a.attname
		FROM pg_constraint c
		CROSS JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord)
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum
		WHERE c.conrelid = ?::regclass AND c.contype = 'p'
		ORDER BY k.ord`, testSchema+".post_likes").Scan(&pkCols).Error
	if err != nil {
		t.Fatalf("查询 post_likes 主键失败: %v", err)
	}
	if len(pkCols) != 2 || pkCols[0] != "user_id" || pkCols[1] != "post_id" {
		t.Fatalf("post_likes 主键列 = %v，期望 [user_id post_id]", pkCols)
	}

	for _, fk := range []struct {
		name     string
		refTable string
	}{
		{"post_likes_user_id_fkey", "users"},
		{"post_likes_post_id_fkey", "posts"},
	} {
		var got struct {
			DeleteRule string
			RefTable   string
		}
		err := conn.Raw(`
			SELECT confdeltype::text AS delete_rule, confrelid::regclass::text AS ref_table
			FROM pg_constraint
			WHERE conname = ? AND conrelid = ?::regclass`,
			fk.name, testSchema+".post_likes").Scan(&got).Error
		if err != nil {
			t.Fatalf("查询外键 %s 失败: %v", fk.name, err)
		}
		if got.DeleteRule != "c" {
			t.Fatalf("外键 %s 动作 = %q，期望 c（CASCADE）", fk.name, got.DeleteRule)
		}
		if !strings.HasSuffix(got.RefTable, fk.refTable) {
			t.Fatalf("外键 %s 引用表 = %q，期望 %s", fk.name, got.RefTable, fk.refTable)
		}
	}

	if !indexExists(t, conn, "post_likes", "idx_post_likes_post_id") {
		t.Fatal("缺少索引 idx_post_likes_post_id")
	}
	if !indexIsValid(t, conn, "idx_post_likes_post_id") {
		t.Fatal("索引 idx_post_likes_post_id 的 indisvalid=false")
	}
	if def := indexDefinition(t, conn, "idx_post_likes_post_id"); !strings.Contains(def, "post_id") {
		t.Fatalf("索引 idx_post_likes_post_id 定义缺少 post_id，实际: %s", def)
	}
}

// assertPostLikesDropped 断言 000011 down 后 post_likes 表与 posts.like_count 消失。
func assertPostLikesDropped(t *testing.T, conn *gorm.DB) {
	t.Helper()

	assertTables(t, conn, map[string]bool{"post_likes": false})
	if columnExists(t, conn, "posts", "like_count") {
		t.Fatal("down 后 posts.like_count 仍然存在")
	}
}

// TestMigrationUpDownUp 走一次完整生命周期：
// up 建全表/索引/生命周期列/查询索引/文件表/用户资料/通知投递/邮箱验证/标签/点赞 → down 7 回滚 000011–000005 → up 恢复；
// down 8 回滚到 000004 之前 → down 1 回滚 000003 → up 恢复。
func TestMigrationUpDownUp(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	// 1. up：十一个版本都执行，版本应为 11。
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertTables(t, conn, map[string]bool{
		"users":                     true,
		"posts":                     true,
		"comments":                  true,
		"files":                     true,
		"video_transcodes":          true,
		"outbox":                    true,
		"notification_deliveries":   true,
		"email_verification_tokens": true,
		"tags":                      true,
		"post_tags":                 true,
		"post_likes":                true,
	})
	assertCommentsSchema(t, conn)
	assertPostsLifecycleSchema(t, conn)
	assertQueryIndexes(t, conn)
	assertFileUploadSchema(t, conn)
	assertUserProfileSchema(t, conn)
	assertNotificationDeliverySchema(t, conn)
	assertEmailVerificationSchema(t, conn)
	assertTagsSchema(t, conn)
	assertPostLikesSchema(t, conn)
	if !indexExists(t, conn, "posts", "idx_posts_created_at_id") {
		t.Fatal("up 后缺少索引 idx_posts_created_at_id")
	}

	// 2. down 7：回滚 000011–000005，点赞表/标签/token 表/投递表/资料列/文件表/查询索引删除，扩展保留。
	if err := migrations.Down(dsn, 7); err != nil {
		t.Fatalf("回滚 000011–000005 失败: %v", err)
	}
	assertVersion(t, dsn, 4)
	assertTables(t, conn, map[string]bool{
		"tags":                      false,
		"post_tags":                 false,
		"email_verification_tokens": false,
		"notification_deliveries":   false,
		"files":                     false,
		"video_transcodes":          false,
		"outbox":                    false,
	})
	assertTagsDropped(t, conn)
	assertPostLikesDropped(t, conn)
	assertEmailVerificationDropped(t, conn)
	for _, idx := range []string{
		"idx_posts_title_trgm",
		"idx_posts_hot",
		"idx_comments_post_status_created_id",
	} {
		if indexExists(t, conn, "posts", idx) || indexExists(t, conn, "comments", idx) {
			t.Fatalf("down 3 后索引 %s 仍然存在", idx)
		}
	}
	if !extensionExists(t, conn, "pg_trgm") {
		t.Fatal("down 3 删除了 pg_trgm 扩展，期望保留")
	}
	assertUserProfileDropped(t, conn)
	// 000004 的结构与索引不受影响。
	assertPostsLifecycleSchema(t, conn)

	// 3. 再 up：000005–000011 恢复，索引重新有效。
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("重新 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertQueryIndexes(t, conn)
	assertFileUploadSchema(t, conn)
	assertUserProfileSchema(t, conn)
	assertNotificationDeliverySchema(t, conn)
	assertEmailVerificationSchema(t, conn)
	assertTagsSchema(t, conn)
	assertPostLikesSchema(t, conn)

	// 4. down 8：回滚 000011–000004，版本回到 3。
	if err := migrations.Down(dsn, 8); err != nil {
		t.Fatalf("回滚八步失败: %v", err)
	}
	assertVersion(t, dsn, 3)
	assertTables(t, conn, map[string]bool{
		"users":                     true,
		"posts":                     true,
		"comments":                  true,
		"tags":                      false,
		"post_tags":                 false,
		"email_verification_tokens": false,
		"notification_deliveries":   false,
		"files":                     false,
		"video_transcodes":          false,
		"outbox":                    false,
	})
	assertTagsDropped(t, conn)
	assertPostLikesDropped(t, conn)
	assertEmailVerificationDropped(t, conn)
	for _, col := range []string{"status", "view_count", "deleted_at", "like_count"} {
		if columnExists(t, conn, "posts", col) {
			t.Fatalf("down 4 后 posts.%s 仍然存在", col)
		}
	}
	for _, idx := range []string{
		"idx_posts_status_created_at_id",
		"idx_posts_user_id_created_at_id",
		"idx_posts_deleted_at",
		"idx_posts_title_trgm",
		"idx_posts_hot",
	} {
		if indexExists(t, conn, "posts", idx) {
			t.Fatalf("down 4 后索引 %s 仍然存在", idx)
		}
	}
	if indexExists(t, conn, "comments", "idx_comments_post_status_created_id") {
		t.Fatal("down 4 后评论查询索引仍然存在")
	}
	assertUserProfileDropped(t, conn)
	// 000003 的索引不受 000007–000004 down 影响。
	if !indexExists(t, conn, "posts", "idx_posts_created_at_id") {
		t.Fatal("down 4 误删了 idx_posts_created_at_id")
	}

	// 5. down 1：回滚 000003，版本回到 2。
	if err := migrations.Down(dsn, 1); err != nil {
		t.Fatalf("回滚 000003 失败: %v", err)
	}
	assertVersion(t, dsn, 2)
	if indexExists(t, conn, "posts", "idx_posts_created_at_id") {
		t.Fatal("down 1 后索引 idx_posts_created_at_id 仍然存在")
	}

	// 6. 最后再 up，恢复全量结构。
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("最后 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	if !indexExists(t, conn, "posts", "idx_posts_created_at_id") {
		t.Fatal("重新 up 后索引 idx_posts_created_at_id 没有恢复")
	}
	assertCommentsSchema(t, conn)
	assertPostsLifecycleSchema(t, conn)
	assertQueryIndexes(t, conn)
	assertFileUploadSchema(t, conn)
	assertUserProfileSchema(t, conn)
	assertNotificationDeliverySchema(t, conn)
	assertEmailVerificationSchema(t, conn)
	assertTagsSchema(t, conn)
	assertPostLikesSchema(t, conn)
}

// TestMigration000004Backfill 验证存量回填和新行默认值：
// 先退到版本 3 插入旧文章，再 up；旧行应为 published，新行不传 status 应为 draft。
func TestMigration000004Backfill(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	// 退掉 000011、000010、000009、000008、000007、000006、000005 和 000004，回到「没有 status 列」的版本 3。
	if err := migrations.Down(dsn, 8); err != nil {
		t.Fatalf("回滚 000011–000004 失败: %v", err)
	}
	assertVersion(t, dsn, 3)

	userID := insertPreProfileUser(t, conn, "legacy")
	var postID uint
	err := conn.Raw(`
		INSERT INTO posts (title, content, user_id)
		VALUES ('旧文章', '迁移前写入', ?) RETURNING id`, userID).Scan(&postID).Error
	if err != nil {
		t.Fatalf("插入旧文章失败: %v", err)
	}

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("应用 000004–000007 失败: %v", err)
	}

	// 000007 的幂等回填：存量用户 nickname = username，role = user。
	var legacyProfile struct {
		Nickname string
		Role     string
	}
	err = conn.Raw(`SELECT nickname, role FROM users WHERE id = ?`, userID).Scan(&legacyProfile).Error
	if err != nil {
		t.Fatalf("查询旧用户资料失败: %v", err)
	}
	if legacyProfile.Nickname != "legacy" {
		t.Fatalf("旧用户 nickname = %q，期望回填为 username", legacyProfile.Nickname)
	}
	if legacyProfile.Role != "user" {
		t.Fatalf("旧用户 role = %q，期望回填为 user", legacyProfile.Role)
	}

	var legacy struct {
		Status    string
		ViewCount int64
	}
	err = conn.Raw(`SELECT status, view_count FROM posts WHERE id = ?`, postID).Scan(&legacy).Error
	if err != nil {
		t.Fatalf("查询旧文章失败: %v", err)
	}
	if legacy.Status != "published" {
		t.Fatalf("旧文章 status = %q，期望回填为 published", legacy.Status)
	}
	if legacy.ViewCount != 0 {
		t.Fatalf("旧文章 view_count = %d，期望 0", legacy.ViewCount)
	}

	// 新插入且不指定 status：数据库默认值应给 draft。
	var fresh struct {
		Status    string
		ViewCount int64
	}
	err = conn.Raw(`
		INSERT INTO posts (title, content, user_id)
		VALUES ('新文章', '迁移后写入', ?) RETURNING status, view_count`, userID).Scan(&fresh).Error
	if err != nil {
		t.Fatalf("插入新文章失败: %v", err)
	}
	if fresh.Status != "draft" {
		t.Fatalf("新文章 status = %q，期望默认 draft", fresh.Status)
	}
	if fresh.ViewCount != 0 {
		t.Fatalf("新文章 view_count = %d，期望默认 0", fresh.ViewCount)
	}
}

// TestPostsStatusCheck status 只允许 draft / published。
func TestPostsStatusCheck(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	userID := insertUser(t, conn, "checkuser")

	err := conn.Exec(`
		INSERT INTO posts (title, content, user_id, status)
		VALUES ('坏状态', 'x', ?, 'archived')`, userID).Error
	if err == nil {
		t.Fatal("status='archived' 插入成功，期望被 CHECK 拒绝")
	}
	if !strings.Contains(err.Error(), "posts_status_check") {
		t.Fatalf("错误 = %v，期望提到 posts_status_check", err)
	}

	for _, status := range []string{"draft", "published"} {
		if err := conn.Exec(`
			INSERT INTO posts (title, content, user_id, status)
			VALUES (?, 'x', ?, ?)`, status+"-post", userID, status).Error; err != nil {
			t.Fatalf("status=%q 插入失败: %v", status, err)
		}
	}
}

// TestMigration000004DownIsLossy down 是破坏性的：软删除的文章会被物理删除。
func TestMigration000004DownIsLossy(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	userID := insertUser(t, conn, "lossy")
	var postID uint
	err := conn.Raw(`
		INSERT INTO posts (title, content, user_id)
		VALUES ('将被删除', 'x', ?) RETURNING id`, userID).Scan(&postID).Error
	if err != nil {
		t.Fatalf("插入文章失败: %v", err)
	}
	if err := conn.Exec(`UPDATE posts SET deleted_at = now() WHERE id = ?`, postID).Error; err != nil {
		t.Fatalf("软删除文章失败: %v", err)
	}

	if err := migrations.Down(dsn, 8); err != nil {
		t.Fatalf("回滚 000011–000004 失败: %v", err)
	}

	var n int64
	if err := conn.Raw(`SELECT count(*) FROM posts WHERE id = ?`, postID).Scan(&n).Error; err != nil {
		t.Fatalf("查询文章失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("down 后软删文章仍有 %d 行，期望被物理删除", n)
	}
}

// TestMigration000005DownKeepsData down 6 回滚 000010–000005：
// 标签表、三张文件表、投递表与 token 表随各自迁移删除，000005 只删三个查询索引；
// 数据行、000004 的结构与 pg_trgm 扩展都必须保留，再 up 后表与索引恢复。
func TestMigration000005DownKeepsData(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertQueryIndexes(t, conn)
	assertFileUploadSchema(t, conn)
	assertUserProfileSchema(t, conn)
	assertNotificationDeliverySchema(t, conn)
	assertEmailVerificationSchema(t, conn)
	assertTagsSchema(t, conn)

	userID := insertUser(t, conn, "keep-index-data")
	var postID uint
	err := conn.Raw(`
		INSERT INTO posts (title, content, user_id, status)
		VALUES ('保留文章', 'x', ?, 'published') RETURNING id`,
		userID).Scan(&postID).Error
	if err != nil {
		t.Fatalf("插入文章失败: %v", err)
	}
	if err := conn.Exec(`
		INSERT INTO comments (content, post_id, user_id)
		VALUES ('保留评论', ?, ?)`, postID, userID).Error; err != nil {
		t.Fatalf("插入评论失败: %v", err)
	}

	type counts struct {
		Posts    int64
		Comments int64
	}
	queryCounts := func() counts {
		var c counts
		err := conn.Raw(`
			SELECT (SELECT count(*) FROM posts) AS posts,
			       (SELECT count(*) FROM comments) AS comments`).Scan(&c).Error
		if err != nil {
			t.Fatalf("查询行数失败: %v", err)
		}
		return c
	}
	before := queryCounts()

	if err := migrations.Down(dsn, 7); err != nil {
		t.Fatalf("回滚 000011–000005 失败: %v", err)
	}
	assertVersion(t, dsn, 4)
	assertTables(t, conn, map[string]bool{
		"tags":                      false,
		"post_tags":                 false,
		"email_verification_tokens": false,
		"notification_deliveries":   false,
		"files":                     false,
		"video_transcodes":          false,
		"outbox":                    false,
	})
	assertTagsDropped(t, conn)
	assertPostLikesDropped(t, conn)
	assertEmailVerificationDropped(t, conn)
	assertUserProfileDropped(t, conn)

	for _, idx := range []string{
		"idx_posts_title_trgm",
		"idx_posts_hot",
	} {
		if indexExists(t, conn, "posts", idx) {
			t.Fatalf("down 后索引 %s 仍然存在", idx)
		}
	}
	if indexExists(t, conn, "comments", "idx_comments_post_status_created_id") {
		t.Fatal("down 后评论查询索引仍然存在")
	}
	if !extensionExists(t, conn, "pg_trgm") {
		t.Fatal("down 删除了 pg_trgm 扩展，期望保留")
	}

	after := queryCounts()
	if after != before {
		t.Fatalf("down 后行数变化: before=%+v after=%+v", before, after)
	}

	// 000004 的结构不受 000005 down 影响。
	assertPostsLifecycleSchema(t, conn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("重新 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertQueryIndexes(t, conn)
	assertFileUploadSchema(t, conn)
	assertUserProfileSchema(t, conn)
	assertNotificationDeliverySchema(t, conn)
	assertEmailVerificationSchema(t, conn)
	assertTagsSchema(t, conn)
}

// TestMigration000007Backfill 验证存量用户回填与新行约束：
// 先退到版本 6 插入旧用户，再 up；旧用户 nickname=username、role=user，
// 新用户不给 nickname 必须被拒绝，默认 role 为 user。
func TestMigration000007Backfill(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	// 退掉 000011、000010、000009、000008 与 000007，回到「没有资料列」的版本 6。
	if err := migrations.Down(dsn, 5); err != nil {
		t.Fatalf("回滚 000011/000010/000009/000008/000007 失败: %v", err)
	}
	assertVersion(t, dsn, 6)
	for _, col := range []string{"nickname", "avatar_file_id", "avatar_url", "role", "password_updated_at"} {
		if columnExists(t, conn, "users", col) {
			t.Fatalf("down 1 后 users.%s 仍然存在", col)
		}
	}

	userID := insertPreProfileUser(t, conn, "legacy-profile")

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("应用 000007–000010 失败: %v", err)
	}
	assertVersion(t, dsn, 11)

	var got struct {
		Nickname       string
		Role           string
		AvatarFileID   *int64
		AvatarURL      *string
		PasswordUpdate *string
	}
	err := conn.Raw(`
		SELECT nickname, role, avatar_file_id, avatar_url, password_updated_at
		FROM users WHERE id = ?`, userID).Scan(&got).Error
	if err != nil {
		t.Fatalf("查询回填结果失败: %v", err)
	}
	if got.Nickname != "legacy-profile" {
		t.Fatalf("nickname = %q，期望回填为 username", got.Nickname)
	}
	if got.Role != "user" {
		t.Fatalf("role = %q，期望回填为 user", got.Role)
	}
	if got.AvatarFileID != nil || got.AvatarURL != nil || got.PasswordUpdate != nil {
		t.Fatalf("资料可选列为空，实际: %+v", got)
	}

	// nickname NOT NULL 且没有默认值：显式省略必须失败。
	err = conn.Exec(`
		INSERT INTO users (username, email, password)
		VALUES ('no-nickname', 'no-nickname@example.com', 'hash')`).Error
	if err == nil {
		t.Fatal("省略 nickname 插入成功，期望 NOT NULL 拒绝")
	}

	// 新用户不写 role 时默认 user。
	var role string
	err = conn.Raw(`
		INSERT INTO users (username, email, password, nickname)
		VALUES ('fresh-profile', 'fresh-profile@example.com', 'hash', '新用户')
		RETURNING role`).Scan(&role).Error
	if err != nil {
		t.Fatalf("插入新用户失败: %v", err)
	}
	if role != "user" {
		t.Fatalf("新用户默认 role = %q，期望 user", role)
	}
}

// TestUsersRoleCheck role 只允许 user / admin。
func TestUsersRoleCheck(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	userID := insertUser(t, conn, "rolecheck")

	if err := conn.Exec(`UPDATE users SET role = 'root' WHERE id = ?`, userID).Error; err == nil {
		t.Fatal("role='root' 更新成功，期望被 CHECK 拒绝")
	} else if !strings.Contains(err.Error(), "users_role_check") {
		t.Fatalf("错误 = %v，期望提到 users_role_check", err)
	}

	for _, role := range []string{"user", "admin"} {
		if err := conn.Exec(`UPDATE users SET role = ? WHERE id = ?`, role, userID).Error; err != nil {
			t.Fatalf("role=%q 更新失败: %v", role, err)
		}
	}
}

// TestUsersEmailLowerUnique 邮箱唯一性按 lower(email) 判断，大小写不同也算重复。
func TestUsersEmailLowerUnique(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	if err := conn.Exec(`
		INSERT INTO users (username, email, password, nickname)
		VALUES ('case-a', 'Case@Example.com', 'hash', 'A')`).Error; err != nil {
		t.Fatalf("插入首个用户失败: %v", err)
	}
	err := conn.Exec(`
		INSERT INTO users (username, email, password, nickname)
		VALUES ('case-b', 'case@example.com', 'hash', 'B')`).Error
	if err == nil {
		t.Fatal("大小写不同的同邮箱插入成功，期望被唯一索引拒绝")
	}
	if !strings.Contains(err.Error(), "users_email_lower_uidx") {
		t.Fatalf("错误 = %v，期望提到 users_email_lower_uidx", err)
	}
}

// TestMigration000009Backfill 验证 000009：
// 回到版本 8 插入旧用户与投递行，再 up；旧用户回填为已验证，投递行保留；
// token 表只允许每用户一条未使用 token，token_hash 全局唯一，删除用户级联删除 token。
func TestMigration000009Backfill(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	if err := migrations.Down(dsn, 3); err != nil {
		t.Fatalf("回滚 000011、000010 与 000009 失败: %v", err)
	}
	assertVersion(t, dsn, 8)
	assertEmailVerificationDropped(t, conn)
	assertTagsDropped(t, conn)

	userID := insertUser(t, conn, "legacy-verify")
	var deliveryID uint
	err := conn.Raw(`
		INSERT INTO notification_deliveries (event_id, event_type, user_id, recipient_email)
		VALUES ('register_welcome:legacy-verify', 'register_welcome', ?, 'legacy-verify@example.com')
		RETURNING id`, userID).Scan(&deliveryID).Error
	if err != nil {
		t.Fatalf("插入投递行失败: %v", err)
	}

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("重新 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertEmailVerificationSchema(t, conn)
	assertTagsSchema(t, conn)

	var verified bool
	err = conn.Raw(`SELECT email_verified_at IS NOT NULL FROM users WHERE id = ?`, userID).Scan(&verified).Error
	if err != nil {
		t.Fatalf("查询验证状态失败: %v", err)
	}
	if !verified {
		t.Fatal("存量用户 email_verified_at 未被回填，升级后会被门禁锁死")
	}

	var deliveries int64
	err = conn.Raw(`SELECT count(*) FROM notification_deliveries WHERE id = ?`, deliveryID).Scan(&deliveries).Error
	if err != nil {
		t.Fatalf("查询投递行失败: %v", err)
	}
	if deliveries != 1 {
		t.Fatalf("000009 后投递行数量 = %d，期望 1", deliveries)
	}

	insertToken := func(hash string) error {
		return conn.Exec(`
			INSERT INTO email_verification_tokens (user_id, token_hash, expires_at)
			VALUES (?, ?, now() + interval '24 hours')`, userID, hash).Error
	}
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	if err := insertToken(hashA); err != nil {
		t.Fatalf("插入首个未使用 token 失败: %v", err)
	}
	// 每用户最多一条未使用 token。
	if err := insertToken(hashB); err == nil {
		t.Fatal("同一用户第二条未使用 token 插入成功，期望被部分唯一索引拒绝")
	} else if !strings.Contains(err.Error(), "email_verification_tokens_user_unused_uidx") {
		t.Fatalf("错误 = %v，期望提到 email_verification_tokens_user_unused_uidx", err)
	}

	// 旧 token 标记已使用后，允许再插入一条未使用 token。
	if err := conn.Exec(`
		UPDATE email_verification_tokens SET used_at = now()
		WHERE user_id = ? AND used_at IS NULL`, userID).Error; err != nil {
		t.Fatalf("标记旧 token 已使用失败: %v", err)
	}
	if err := insertToken(hashB); err != nil {
		t.Fatalf("标记旧 token 后插入新 token 失败: %v", err)
	}

	// token_hash 全局唯一：另一个用户也不能复用同一哈希。
	otherUserID := insertUser(t, conn, "other-verify")
	err = conn.Exec(`
		INSERT INTO email_verification_tokens (user_id, token_hash, expires_at)
		VALUES (?, ?, now() + interval '24 hours')`, otherUserID, hashB).Error
	if err == nil {
		t.Fatal("重复 token_hash 插入成功，期望被唯一约束拒绝")
	}
	if !strings.Contains(err.Error(), "email_verification_tokens_token_hash_key") {
		t.Fatalf("错误 = %v，期望提到 token_hash 唯一约束", err)
	}

	// 删除用户级联删除 token。
	if err := conn.Exec(`DELETE FROM users WHERE id = ?`, userID).Error; err != nil {
		t.Fatalf("删除用户失败: %v", err)
	}
	var remaining int64
	err = conn.Raw(`SELECT count(*) FROM email_verification_tokens WHERE user_id = ?`, userID).Scan(&remaining).Error
	if err != nil {
		t.Fatalf("查询级联删除失败: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("删除用户后仍有 %d 条 token，期望级联删除", remaining)
	}
}

// TestTagsMigrationUpDownUp 验证 000010（连同更新版本 000011）的升降级：
// up 后开始记录标签；down 2 回滚 000011 和 000010，只删点赞与标签相关对象，posts 数据保留（有损的是标签与点赞）；
// 再 up 结构恢复、标签与点赞数据为空，可以重新建立关联。
func TestTagsMigrationUpDownUp(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertTagsSchema(t, conn)

	userID := insertUser(t, conn, "tags-lifecycle")
	var postID uint
	err := conn.Raw(`
		INSERT INTO posts (title, content, user_id, status)
		VALUES ('带标签的文章', 'x', ?, 'published') RETURNING id`, userID).Scan(&postID).Error
	if err != nil {
		t.Fatalf("插入文章失败: %v", err)
	}
	var tagID uint
	err = conn.Raw(`INSERT INTO tags (name) VALUES ('go') RETURNING id`).Scan(&tagID).Error
	if err != nil {
		t.Fatalf("插入标签失败: %v", err)
	}
	if err := conn.Exec(`INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)`, postID, tagID).Error; err != nil {
		t.Fatalf("插入关联失败: %v", err)
	}

	if err := migrations.Down(dsn, 2); err != nil {
		t.Fatalf("回滚 000011 与 000010 失败: %v", err)
	}
	assertVersion(t, dsn, 9)
	assertTagsDropped(t, conn)
	assertPostLikesDropped(t, conn)

	var posts int64
	err = conn.Raw(`SELECT count(*) FROM posts WHERE id = ?`, postID).Scan(&posts).Error
	if err != nil {
		t.Fatalf("查询文章失败: %v", err)
	}
	if posts != 1 {
		t.Fatalf("down 000010 后文章数量 = %d，期望 1（标签回滚不影响 posts）", posts)
	}

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("重新 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertTagsSchema(t, conn)
	assertPostLikesSchema(t, conn)

	var tags int64
	if err := conn.Raw(`SELECT count(*) FROM tags`).Scan(&tags).Error; err != nil {
		t.Fatalf("查询标签数量失败: %v", err)
	}
	if tags != 0 {
		t.Fatalf("down 是有损回滚，重新 up 后 tags 应为空，实际 %d 行", tags)
	}
	// 结构恢复后可以重新写入标签并关联文章。
	if err := conn.Exec(`
		INSERT INTO tags (name) VALUES ('redis')`).Error; err != nil {
		t.Fatalf("重新 up 后插入标签失败: %v", err)
	}
}

// TestPostTagsCompositePrimaryKey 复合主键 (post_id, tag_id) 防止同一文章重复关联同一标签，
// 但同一标签可以关联到不同文章。
func TestPostTagsCompositePrimaryKey(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	userID := insertUser(t, conn, "tags-pk")
	insertPost := func(title string) uint {
		var id uint
		err := conn.Raw(`
			INSERT INTO posts (title, content, user_id)
			VALUES (?, 'x', ?) RETURNING id`, title, userID).Scan(&id).Error
		if err != nil {
			t.Fatalf("插入文章失败: %v", err)
		}
		return id
	}
	firstPostID := insertPost("第一篇")
	secondPostID := insertPost("第二篇")

	var tagID uint
	err := conn.Raw(`INSERT INTO tags (name) VALUES ('go') RETURNING id`).Scan(&tagID).Error
	if err != nil {
		t.Fatalf("插入标签失败: %v", err)
	}

	if err := conn.Exec(`INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)`, firstPostID, tagID).Error; err != nil {
		t.Fatalf("首次关联失败: %v", err)
	}
	err = conn.Exec(`INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)`, firstPostID, tagID).Error
	if err == nil {
		t.Fatal("重复关联同一 (post_id, tag_id) 成功，期望被复合主键拒绝")
	}
	if !strings.Contains(err.Error(), "post_tags_pkey") {
		t.Fatalf("错误 = %v，期望提到 post_tags_pkey", err)
	}

	// 同一标签关联到另一篇文章是合法的。
	if err := conn.Exec(`INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)`, secondPostID, tagID).Error; err != nil {
		t.Fatalf("同一标签关联第二篇文章失败: %v", err)
	}
}

// TestPostTagsCascadeOnPostDelete ON DELETE CASCADE 只删关联行：
// 删文章后标签还在，删标签后文章还在。
func TestPostTagsCascadeOnPostDelete(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	userID := insertUser(t, conn, "tags-cascade")
	insertPost := func(title string) uint {
		var id uint
		err := conn.Raw(`
			INSERT INTO posts (title, content, user_id)
			VALUES (?, 'x', ?) RETURNING id`, title, userID).Scan(&id).Error
		if err != nil {
			t.Fatalf("插入文章失败: %v", err)
		}
		return id
	}
	deletedPostID := insertPost("将被删除")
	keptPostID := insertPost("保留的文章")

	insertTag := func(name string) uint {
		var id uint
		err := conn.Raw(`INSERT INTO tags (name) VALUES (?) RETURNING id`, name).Scan(&id).Error
		if err != nil {
			t.Fatalf("插入标签失败: %v", err)
		}
		return id
	}
	goTagID := insertTag("go")
	redisTagID := insertTag("redis")

	for _, pair := range [][2]uint{
		{deletedPostID, goTagID},
		{deletedPostID, redisTagID},
		{keptPostID, goTagID},
	} {
		if err := conn.Exec(`INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)`, pair[0], pair[1]).Error; err != nil {
			t.Fatalf("插入关联失败: %v", err)
		}
	}

	countLinks := func() int64 {
		var n int64
		if err := conn.Raw(`SELECT count(*) FROM post_tags`).Scan(&n).Error; err != nil {
			t.Fatalf("查询关联数量失败: %v", err)
		}
		return n
	}

	// 删文章：只删它的两条关联，标签本身与其它文章的关联都保留。
	if err := conn.Exec(`DELETE FROM posts WHERE id = ?`, deletedPostID).Error; err != nil {
		t.Fatalf("删除文章失败: %v", err)
	}
	if got := countLinks(); got != 1 {
		t.Fatalf("删除文章后关联行数量 = %d，期望 1", got)
	}
	var tagsAfterPostDelete int64
	if err := conn.Raw(`SELECT count(*) FROM tags`).Scan(&tagsAfterPostDelete).Error; err != nil {
		t.Fatalf("查询标签数量失败: %v", err)
	}
	if tagsAfterPostDelete != 2 {
		t.Fatalf("删除文章后标签数量 = %d，期望 2（标签复用）", tagsAfterPostDelete)
	}

	// 删标签：只删 go 的剩余关联，文章本身不受影响。
	if err := conn.Exec(`DELETE FROM tags WHERE id = ?`, goTagID).Error; err != nil {
		t.Fatalf("删除标签失败: %v", err)
	}
	if got := countLinks(); got != 0 {
		t.Fatalf("删除标签后关联行数量 = %d，期望 0", got)
	}
	var keptPosts int64
	err := conn.Raw(`SELECT count(*) FROM posts WHERE id = ?`, keptPostID).Scan(&keptPosts).Error
	if err != nil {
		t.Fatalf("查询保留文章失败: %v", err)
	}
	if keptPosts != 1 {
		t.Fatalf("删除标签后文章数量 = %d，期望 1（文章不随标签删除）", keptPosts)
	}
}

// TestPostLikesMigrationUpDownUp 验证 000011 的升降级与有损语义：
// down 1 只删 post_likes 与 posts.like_count，posts 其余数据保留；
// 再 up 结构恢复、点赞记录为空、存量文章的 like_count 回到默认 0。
func TestPostLikesMigrationUpDownUp(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertPostLikesSchema(t, conn)

	userID := insertUser(t, conn, "likes-lifecycle")
	var postID uint
	err := conn.Raw(`
		INSERT INTO posts (title, content, user_id, status)
		VALUES ('被点赞的文章', 'x', ?, 'published') RETURNING id`, userID).Scan(&postID).Error
	if err != nil {
		t.Fatalf("插入文章失败: %v", err)
	}
	if err := conn.Exec(`UPDATE posts SET like_count = 7 WHERE id = ?`, postID).Error; err != nil {
		t.Fatalf("设置点赞数失败: %v", err)
	}
	if err := conn.Exec(`INSERT INTO post_likes (user_id, post_id) VALUES (?, ?)`, userID, postID).Error; err != nil {
		t.Fatalf("插入点赞失败: %v", err)
	}

	if err := migrations.Down(dsn, 1); err != nil {
		t.Fatalf("回滚 000011 失败: %v", err)
	}
	assertVersion(t, dsn, 10)
	assertPostLikesDropped(t, conn)

	var posts int64
	if err := conn.Raw(`SELECT count(*) FROM posts WHERE id = ?`, postID).Scan(&posts).Error; err != nil {
		t.Fatalf("查询文章失败: %v", err)
	}
	if posts != 1 {
		t.Fatalf("down 000011 后文章数量 = %d，期望 1（点赞回滚不影响 posts）", posts)
	}

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("重新 up 失败: %v", err)
	}
	assertVersion(t, dsn, 11)
	assertPostLikesSchema(t, conn)

	var likes int64
	if err := conn.Raw(`SELECT count(*) FROM post_likes`).Scan(&likes).Error; err != nil {
		t.Fatalf("查询点赞数量失败: %v", err)
	}
	if likes != 0 {
		t.Fatalf("down 是有损回滚，重新 up 后 post_likes 应为空，实际 %d 行", likes)
	}
	var likeCount int64
	if err := conn.Raw(`SELECT like_count FROM posts WHERE id = ?`, postID).Scan(&likeCount).Error; err != nil {
		t.Fatalf("查询 like_count 失败: %v", err)
	}
	if likeCount != 0 {
		t.Fatalf("重新 up 后 posts.like_count = %d，期望默认 0", likeCount)
	}
}

// TestPostLikesPrimaryKeyAndCascade 复合主键 (user_id, post_id) 拒绝重复点赞；
// 同一用户可点赞不同文章；物理删除用户或文章时对应点赞行被级联删除。
func TestPostLikesPrimaryKeyAndCascade(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	aliceID := insertUser(t, conn, "likes-alice")
	bobID := insertUser(t, conn, "likes-bob")
	insertPost := func(title string) uint {
		var id uint
		err := conn.Raw(`
			INSERT INTO posts (title, content, user_id)
			VALUES (?, 'x', ?) RETURNING id`, title, aliceID).Scan(&id).Error
		if err != nil {
			t.Fatalf("插入文章失败: %v", err)
		}
		return id
	}
	firstPostID := insertPost("第一篇")
	secondPostID := insertPost("第二篇")

	if err := conn.Exec(`INSERT INTO post_likes (user_id, post_id) VALUES (?, ?)`, aliceID, firstPostID).Error; err != nil {
		t.Fatalf("首次点赞失败: %v", err)
	}
	err := conn.Exec(`INSERT INTO post_likes (user_id, post_id) VALUES (?, ?)`, aliceID, firstPostID).Error
	if err == nil {
		t.Fatal("重复点赞同一 (user_id, post_id) 成功，期望被复合主键拒绝")
	}
	if !strings.Contains(err.Error(), "post_likes_pkey") {
		t.Fatalf("错误 = %v，期望提到 post_likes_pkey", err)
	}
	// 同一用户点赞另一篇、另一用户点赞同一篇都合法。
	if err := conn.Exec(`INSERT INTO post_likes (user_id, post_id) VALUES (?, ?)`, aliceID, secondPostID).Error; err != nil {
		t.Fatalf("同一用户点赞第二篇失败: %v", err)
	}
	if err := conn.Exec(`INSERT INTO post_likes (user_id, post_id) VALUES (?, ?)`, bobID, firstPostID).Error; err != nil {
		t.Fatalf("另一用户点赞第一篇失败: %v", err)
	}

	// 删文章：该文章的点赞行级联删除，另一篇的点赞保留。
	if err := conn.Exec(`DELETE FROM posts WHERE id = ?`, firstPostID).Error; err != nil {
		t.Fatalf("删除文章失败: %v", err)
	}
	var remaining int64
	if err := conn.Raw(`SELECT count(*) FROM post_likes WHERE post_id = ?`, firstPostID).Scan(&remaining).Error; err != nil {
		t.Fatalf("查询文章级联删除失败: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("删除文章后仍有 %d 条点赞，期望全部级联删除", remaining)
	}

	// 删用户：该用户的剩余点赞级联删除。
	// 注意 posts.user_id 外键没有 ON DELETE CASCADE，所以用没有文章的用户 carol 验证。
	carolID := insertUser(t, conn, "likes-carol")
	if err := conn.Exec(`INSERT INTO post_likes (user_id, post_id) VALUES (?, ?)`, carolID, secondPostID).Error; err != nil {
		t.Fatalf("carol 点赞失败: %v", err)
	}
	if err := conn.Exec(`DELETE FROM users WHERE id = ?`, carolID).Error; err != nil {
		t.Fatalf("删除用户失败: %v", err)
	}
	if err := conn.Raw(`SELECT count(*) FROM post_likes WHERE user_id = ?`, carolID).Scan(&remaining).Error; err != nil {
		t.Fatalf("查询用户级联删除失败: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("删除用户后仍有 %d 条点赞，期望全部级联删除", remaining)
	}
	// 不影响其他用户在第二篇文章上的点赞。
	if err := conn.Raw(`SELECT count(*) FROM post_likes WHERE post_id = ?`, secondPostID).Scan(&remaining).Error; err != nil {
		t.Fatalf("查询剩余点赞失败: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("删除 carol 后第二篇点赞数 = %d，期望保留 alice 的 1 条", remaining)
	}
}

// TestPostsLikeCountCheck posts.like_count 默认 0，且 CHECK 拒绝负数。
func TestPostsLikeCountCheck(t *testing.T) {
	dsn := setupMigrationSchema(t)
	conn := openScopedDB(t, dsn)

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行 up 失败: %v", err)
	}

	userID := insertUser(t, conn, "like-count-check")
	var postID uint
	err := conn.Raw(`
		INSERT INTO posts (title, content, user_id)
		VALUES ('计数文章', 'x', ?) RETURNING id`, userID).Scan(&postID).Error
	if err != nil {
		t.Fatalf("插入文章失败: %v", err)
	}
	var likeCount int64
	if err := conn.Raw(`SELECT like_count FROM posts WHERE id = ?`, postID).Scan(&likeCount).Error; err != nil {
		t.Fatalf("查询默认 like_count 失败: %v", err)
	}
	if likeCount != 0 {
		t.Fatalf("新文章默认 like_count = %d，期望 0", likeCount)
	}
	if err := conn.Exec(`UPDATE posts SET like_count = -1 WHERE id = ?`, postID).Error; err == nil {
		t.Fatal("like_count = -1 更新成功，期望被 CHECK 拒绝")
	} else if !strings.Contains(err.Error(), "posts_like_count_check") {
		t.Fatalf("错误 = %v，期望提到 posts_like_count_check", err)
	}
}
