package repository_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// openLoggedSession 给连接挂一个把 SQL 写进内存的日志器。
// 测试结束后 buf 里就是这次执行过的所有 SQL。
func openLoggedSession(t *testing.T, conn *gorm.DB) (*gorm.DB, *bytes.Buffer) {
	t.Helper()

	var buf bytes.Buffer
	l := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	gl := gormlogger.NewSlogLogger(l, gormlogger.Config{
		LogLevel:                  gormlogger.Info,
		ParameterizedQueries:      true,
		IgnoreRecordNotFoundError: true,
	})
	return conn.Session(&gorm.Session{Logger: gl}), &buf
}

// usersQueryLine 从日志里找出查 users 表的那一行。
func usersQueryLine(t *testing.T, logOutput string) string {
	t.Helper()

	for _, line := range strings.Split(logOutput, "\n") {
		if strings.Contains(line, `FROM \"users\"`) ||
			strings.Contains(line, `FROM "users"`) ||
			strings.Contains(line, "FROM users") {
			return line
		}
	}
	t.Fatalf("没有捕获到 users 查询:\n%s", logOutput)
	return ""
}

// checkPublicUserSQL 检查 users 查询是否只包含公开列。
// 返回 nil 表示通过；返回 error 说明查询退化了。
func checkPublicUserSQL(line string) error {
	// password、email、token_version 泄漏隐私或凭据；
	// role 泄漏权限结构；avatar_file_id 是内部绑定关系，外键 ID 不该出现在响应里。
	for _, forbidden := range []string{"*", "password", "email", "token_version", "role", "avatar_file_id"} {
		if strings.Contains(line, forbidden) {
			return errors.New("users 查询包含 " + forbidden)
		}
	}
	// 作者展示至少要有 username，迭代 4 起还要有昵称和头像 URL。
	for _, required := range []string{"username", "nickname", "avatar_url"} {
		if !strings.Contains(line, required) {
			return errors.New("users 查询没有选择 " + required)
		}
	}
	return nil
}

func TestUserQueryOnlySelectsPublicColumns(t *testing.T) {
	_, conn := newTestEnv(t)
	logged, buf := openLoggedSession(t, conn)
	postRepo := repository.NewPostRepository(logged)
	commentRepo := repository.NewCommentRepository(logged)

	user := createUser(t, conn, "alice")
	post := createPost(t, conn, user.ID, "标题")
	comment := createComment(t, conn, user.ID, post.ID, "评论", models.CommentStatusApproved)

	t.Run("文章作者", func(t *testing.T) {
		buf.Reset()
		if _, err := postRepo.FindByID(context.Background(), post.ID); err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		line := usersQueryLine(t, buf.String())
		if err := checkPublicUserSQL(line); err != nil {
			t.Fatalf("%v\nSQL: %s", err, line)
		}
	})

	t.Run("评论作者", func(t *testing.T) {
		buf.Reset()
		if _, err := commentRepo.FindByID(context.Background(), comment.ID); err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		line := usersQueryLine(t, buf.String())
		if err := checkPublicUserSQL(line); err != nil {
			t.Fatalf("%v\nSQL: %s", err, line)
		}
	})

	// 证明检查器不是永远通过：故意写一个没有投影的 Preload，
	// 它生成的 SELECT * 必须被 checkPublicUserSQL 抓住。
	t.Run("检查器能发现退化", func(t *testing.T) {
		var p models.Post
		buf.Reset()
		if err := logged.Preload("User").First(&p, "id = ?", post.ID).Error; err != nil {
			t.Fatalf("查询失败: %v", err)
		}

		line := usersQueryLine(t, buf.String())
		if err := checkPublicUserSQL(line); err == nil {
			t.Fatalf("检查器没有发现 SELECT *: %s", line)
		} else {
			t.Logf("检查器正确发现: %v", err)
		}
	})
}
