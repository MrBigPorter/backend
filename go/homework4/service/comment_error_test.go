package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"blog/models"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

func TestMapCommentCreateError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{
			name: "post 外键映射为文章不存在",
			err:  &pgconn.PgError{Code: "23503", ConstraintName: "comments_post_id_fkey"},
			want: ErrPostNotFound,
		},
		{
			name: "约束名含 post_id 也能兜底",
			err:  &pgconn.PgError{Code: "23503", ConstraintName: "custom_post_id_fk"},
			want: ErrPostNotFound,
		},
		{
			name: "user 外键不映射",
			err:  &pgconn.PgError{Code: "23503", ConstraintName: "comments_user_id_fkey"},
		},
		{
			name: "唯一约束不映射",
			err:  &pgconn.PgError{Code: "23505", ConstraintName: "users_username_key"},
		},
		{
			name: "非 PG 错误原样返回",
			err:  errors.New("boom"),
		},
		{
			name: "包装后的 PG 错误也能识别",
			err:  fmt.Errorf("create comment: %w", &pgconn.PgError{Code: "23503", ConstraintName: "comments_post_id_fkey"}),
			want: ErrPostNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapCommentCreateError(tc.err)
			if tc.want == nil {
				if got != tc.err {
					t.Fatalf("err = %v，期望原样返回", got)
				}
				return
			}
			if !errors.Is(got, tc.want) {
				t.Fatalf("err = %v，期望 %v", got, tc.want)
			}
		})
	}
}

func TestMapCommentCreateErrorWithRealForeignKey(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "fk-author")
	post := mustCreateCommentPost(t, svc.db, author.ID, "fk-post")

	// 绕过 service 的预检查直接写库，确认真实约束名能被识别。
	err := svc.db.Create(&models.Comment{
		PostID:  999999999,
		UserID:  author.ID,
		Content: "x",
		Status:  models.CommentStatusApproved,
	}).Error
	if err == nil {
		t.Fatal("不存在的文章应该触发外键错误")
	}
	if !errors.Is(mapCommentCreateError(err), ErrPostNotFound) {
		t.Fatalf("文章外键没有被映射: %v", err)
	}

	// 用户外键失败不能误报成文章不存在。
	err = svc.db.Create(&models.Comment{
		PostID:  post.ID,
		UserID:  999999999,
		Content: "x",
		Status:  models.CommentStatusApproved,
	}).Error
	if err == nil {
		t.Fatal("不存在的用户应该触发外键错误")
	}
	if errors.Is(mapCommentCreateError(err), ErrPostNotFound) {
		t.Fatalf("用户外键被误映射成文章不存在: %v", err)
	}
}

// TestCreateCommentMapsForeignKeyRace 用 GORM 回调确定性地模拟竞态：
// service 查文章成功之后、插入评论之前，文章被另一个请求删除。
func TestCreateCommentMapsForeignKeyRace(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "race-author")
	post := mustCreateCommentPost(t, svc.db, author.ID, "race-post")

	var once sync.Once
	err := svc.db.Callback().Create().Before("gorm:create").Register("test:delete_post_before_comment", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*models.Comment); !ok {
			return
		}
		once.Do(func() {
			if delErr := tx.Exec("DELETE FROM posts WHERE id = ?", post.ID).Error; delErr != nil {
				t.Errorf("删除文章失败: %v", delErr)
			}
		})
	})
	if err != nil {
		t.Fatalf("注册回调失败: %v", err)
	}
	t.Cleanup(func() {
		svc.db.Callback().Create().Remove("test:delete_post_before_comment")
	})

	_, err = svc.Create(context.Background(), author.ID, post.ID, "竞态评论")
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v，期望 ErrPostNotFound", err)
	}
}
