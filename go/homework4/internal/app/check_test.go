package app

import (
	"errors"
	"strings"
	"testing"

	"blog/db"
)

func TestCheckSchemaOK(t *testing.T) {
	dsn := testDSNWithSchema(t, true)

	conn, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	defer func() {
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	}()

	if err := checkSchema(conn); err != nil {
		t.Fatalf("checkSchema() = %v, want nil", err)
	}
}

func TestCheckSchemaMissingTables(t *testing.T) {
	dsn := testDSNWithSchema(t, false) // 空 schema，一张表都没有

	conn, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	defer func() {
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	}()

	err = checkSchema(conn)
	if !errors.Is(err, errSchemaNotMigrated) {
		t.Fatalf("checkSchema() = %v, want errSchemaNotMigrated", err)
	}
}

func TestCheckSchemaMissingUploadTables(t *testing.T) {
	for _, table := range []string{"files", "video_transcodes", "outbox"} {
		t.Run(table, func(t *testing.T) {
			dsn := testDSNWithSchema(t, true)

			conn, err := db.New(dsn)
			if err != nil {
				t.Fatalf("连接测试 schema 失败: %v", err)
			}
			defer func() {
				if sqlDB, err := conn.DB(); err == nil {
					sqlDB.Close()
				}
			}()

			// CASCADE：video_transcodes 的外键依赖 files。
			if err := conn.Exec("DROP TABLE " + table + " CASCADE").Error; err != nil {
				t.Fatalf("删除表 %s 失败: %v", table, err)
			}

			err = checkSchema(conn)
			if !errors.Is(err, errSchemaNotMigrated) {
				t.Fatalf("checkSchema() = %v, want errSchemaNotMigrated", err)
			}
			if !strings.Contains(err.Error(), table) {
				t.Fatalf("checkSchema() error = %v, want includes table %q", err, table)
			}
		})
	}
}

func TestCheckSchemaMissingPostLikesTable(t *testing.T) {
	dsn := testDSNWithSchema(t, true)

	conn, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	defer func() {
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	}()

	if err := conn.Exec("DROP TABLE post_likes").Error; err != nil {
		t.Fatalf("删除 post_likes 表失败: %v", err)
	}

	err = checkSchema(conn)
	if !errors.Is(err, errSchemaNotMigrated) {
		t.Fatalf("checkSchema() = %v, want errSchemaNotMigrated", err)
	}
	if !strings.Contains(err.Error(), "post_likes") {
		t.Fatalf("checkSchema() error = %v, want includes table %q", err, "post_likes")
	}
}

func TestCheckSchemaMissingPostColumn(t *testing.T) {
	for _, col := range []string{"status", "view_count", "deleted_at", "like_count"} {
		t.Run(col, func(t *testing.T) {
			dsn := testDSNWithSchema(t, true)

			conn, err := db.New(dsn)
			if err != nil {
				t.Fatalf("连接测试 schema 失败: %v", err)
			}
			defer func() {
				if sqlDB, err := conn.DB(); err == nil {
					sqlDB.Close()
				}
			}()

			// CASCADE：CHECK 约束和索引依赖这些列，不级联删不掉。
			if err := conn.Exec("ALTER TABLE posts DROP COLUMN " + col + " CASCADE").Error; err != nil {
				t.Fatalf("删除列 %s 失败: %v", col, err)
			}

			err = checkSchema(conn)
			if !errors.Is(err, errSchemaNotMigrated) {
				t.Fatalf("checkSchema() = %v, want errSchemaNotMigrated", err)
			}
			if !strings.Contains(err.Error(), col) {
				t.Fatalf("checkSchema() error = %v, want includes column %q", err, col)
			}
		})
	}
}
