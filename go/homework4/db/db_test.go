package db_test

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"

	"blog/db"
	"blog/pkg/logger"

	"gorm.io/gorm"
)

func openTestDB(t *testing.T, level slog.Level) (*gorm.DB, *bytes.Buffer) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	var buf bytes.Buffer
	l, err := logger.New(logger.Options{Level: level, Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	conn, err := db.New(dsn, db.WithSlogLogger(l, level))
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	return conn, &buf
}

func TestWithSlogLoggerParameterizedSQL(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelInfo)

	var n int64
	// 用 GORM 构建的查询（而非 Raw），才会走 ParamsFilter 去掉参数值。
	if err := conn.Table("pg_class").Where("oid = ?", int64(987654321)).Count(&n).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "component=gorm") {
		t.Fatalf("SQL 日志缺少 component=gorm: %s", out)
	}
	if !strings.Contains(out, "oid = $1") {
		t.Fatalf("SQL 日志没有保留占位符: %s", out)
	}
	if strings.Contains(out, "987654321") {
		t.Fatalf("SQL 日志泄露了真实参数值: %s", out)
	}
}

func TestWithSlogLoggerSlowQuery(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelWarn)

	// 快查询在 Warn 级别下应该完全不输出。
	if err := conn.Exec("SELECT 1").Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if out := buf.String(); strings.Contains(out, "SQL executed") {
		t.Fatalf("Warn 级别不应记录快查询: %s", out)
	}

	buf.Reset()
	if err := conn.Exec("SELECT pg_sleep(0.25)").Error; err != nil {
		t.Fatalf("慢查询执行失败: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "SQL executed") {
		t.Fatalf("慢查询没有记 WARN: %s", out)
	}
}

func TestWithSlogLoggerError(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelWarn)

	if err := conn.Exec("SELECT * FROM table_that_does_not_exist").Error; err == nil {
		t.Fatal("查询不存在的表应该报错")
	}

	if out := buf.String(); !strings.Contains(out, "level=ERROR") {
		t.Fatalf("SQL 错误没有记 ERROR: %s", out)
	}
}
