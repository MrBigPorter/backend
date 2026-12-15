package app

import (
	"net/url"
	"os"
	"testing"

	"blog/db"
	"blog/migrations"
)

// app_test 与其它包分开，避免并行测试互相删表。
const testSchema = "app_test"

// testDSNWithSchema 重建独立 schema，返回带 search_path 的 DSN。
// migrate=false 时只建空 schema，用来验证「未迁移」的启动检查。
func testDSNWithSchema(t *testing.T, migrate bool) string {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试数据库失败: %v", err)
	}

	if err := admin.Exec("DROP SCHEMA IF EXISTS " + testSchema + " CASCADE").Error; err != nil {
		t.Fatalf("清理测试 schema 失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + testSchema).Error; err != nil {
		t.Fatalf("创建测试 schema 失败: %v", err)
	}
	// 建完 schema 立刻关闭管理连接池，避免后台 connectionOpener goroutine
	// 干扰 goleak 生命周期检查；清理时再开短连接 drop schema。
	if sqlDB, err := admin.DB(); err == nil {
		sqlDB.Close()
	}
	t.Cleanup(func() {
		cleanup, err := db.New(dsn)
		if err != nil {
			t.Errorf("清理测试 schema 时连接测试库失败: %v", err)
			return
		}
		if err := cleanup.Exec("DROP SCHEMA IF EXISTS " + testSchema + " CASCADE").Error; err != nil {
			t.Errorf("清理测试 schema 失败: %v", err)
		}
		if sqlDB, err := cleanup.DB(); err == nil {
			sqlDB.Close()
		}
	})

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", testSchema)
	u.RawQuery = q.Encode()
	scoped := u.String()

	if migrate {
		if err := migrations.Up(scoped); err != nil {
			t.Fatalf("执行迁移失败: %v", err)
		}
	}
	return scoped
}
