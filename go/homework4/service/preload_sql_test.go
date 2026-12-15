package service

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"

	"blog/db"
	"blog/migrations"
	"blog/pkg/logger"
	"blog/pkg/pagination"
	"blog/repository"

	"gorm.io/gorm"
)

func openPublicSQLTestDB(t *testing.T) (*gorm.DB, *bytes.Buffer) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	var buf bytes.Buffer
	l, err := logger.New(logger.Options{
		Level:  slog.LevelInfo,
		Format: "text",
		Writer: &buf,
	})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	conn, err := db.New(dsn, db.WithSlogLogger(l, slog.LevelInfo))
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	if err := conn.Exec("TRUNCATE TABLE comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理测试数据失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("TRUNCATE TABLE comments, posts, users RESTART IDENTITY CASCADE")
	})

	return conn, &buf
}

func assertUserQueryOnlyPublicColumns(t *testing.T, logOutput string) {
	t.Helper()

	// 一次查询的日志是一行，先找到查 users 表的那一行（可能是单独查 users，
	// 也可能是公开详情的 posts JOIN users）。
	var userLine string
	for _, line := range strings.Split(logOutput, "\n") {
		if strings.Contains(line, `FROM \"users\"`) ||
			strings.Contains(line, `FROM "users"`) ||
			strings.Contains(line, "FROM users") ||
			strings.Contains(line, `JOIN \"users\"`) ||
			strings.Contains(line, `JOIN "users"`) ||
			strings.Contains(line, "JOIN users") {
			userLine = line
			break
		}
	}
	if userLine == "" {
		t.Fatalf("没有捕获到 users 查询:\n%s", logOutput)
	}

	if !strings.Contains(userLine, "username") {
		t.Fatalf("users 查询没有选择 username: %s", userLine)
	}
	for _, forbidden := range []string{"password", "email", "*"} {
		if strings.Contains(userLine, forbidden) {
			t.Fatalf("users 查询不应包含 %q: %s", forbidden, userLine)
		}
	}
}

func TestPreloadUserSelectsPublicColumns(t *testing.T) {
	conn, buf := openPublicSQLTestDB(t)
	postSvc := NewPostService(repository.NewPostRepository(conn))
	commentSvc := NewCommentService(repository.NewCommentRepository(conn), repository.NewPostRepository(conn))

	user := mustCreateCommentUser(t, conn, "alice")
	post := mustCreateCommentPost(t, conn, user.ID, "标题")

	t.Run("article", func(t *testing.T) {
		buf.Reset()
		if _, err := postSvc.Get(context.Background(), post.ID); err != nil {
			t.Fatalf("查询文章失败: %v", err)
		}
		assertUserQueryOnlyPublicColumns(t, buf.String())
	})

	t.Run("comment", func(t *testing.T) {
		if _, err := commentSvc.Create(context.Background(), user.ID, post.ID, "评论"); err != nil {
			t.Fatalf("创建评论失败: %v", err)
		}

		buf.Reset()
		if _, err := commentSvc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10)); err != nil {
			t.Fatalf("查询评论失败: %v", err)
		}
		assertUserQueryOnlyPublicColumns(t, buf.String())
	})
}
