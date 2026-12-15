package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/db"
	"blog/migrations"
	"blog/models"
	"blog/pkg/pagination"
	"blog/repository"

	"gorm.io/gorm"
)

// commentTestEnv 把 service 和底层连接放在一起。
// 测试既可以通过嵌入的 *CommentService 调业务方法，也可以用 db 直接造数据。
type commentTestEnv struct {
	*CommentService
	db    *gorm.DB
	sqlDB *sql.DB
}

// newTestCommentService 连接 blog_test，用正式迁移建表，清空数据。
// 用 migrations.Up 而不是 AutoMigrate，才能拿到 comments.post_id 的 ON DELETE CASCADE。
// 接受 testing.TB 以便测试与基准共用。
func newTestCommentService(t testing.TB) *commentTestEnv {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}

	conn, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层连接池失败: %v", err)
	}
	// 与生产同量级的上限：并发用例会排队而不是把 Postgres 的 max_connections 打满。
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(10)
	if err := conn.Exec("TRUNCATE TABLE outbox, comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理测试数据失败: %v", err)
	}
	t.Cleanup(func() {
		if err := conn.Exec("TRUNCATE TABLE outbox, comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
			// 部分故障用例会主动关闭 sqlDB 模拟数据库不可用；此时用短连接补做清理。
			cleanupConn, openErr := db.New(dsn)
			if openErr != nil {
				t.Errorf("清理测试数据失败: %v；重连测试库失败: %v", err, openErr)
			} else {
				if err := cleanupConn.Exec("TRUNCATE TABLE outbox, comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
					t.Errorf("重新连接后清理测试数据失败: %v", err)
				}
				if cleanupDB, dbErr := cleanupConn.DB(); dbErr != nil {
					t.Errorf("获取清理连接池失败: %v", dbErr)
				} else if err := cleanupDB.Close(); err != nil {
					t.Errorf("关闭清理连接池失败: %v", err)
				}
			}
		}
		if err := sqlDB.Close(); err != nil {
			t.Errorf("关闭测试库连接池失败: %v", err)
		}
	})

	return &commentTestEnv{
		CommentService: NewCommentService(
			repository.NewCommentRepository(conn),
			repository.NewPostRepository(conn),
		),
		db:    conn,
		sqlDB: sqlDB,
	}
}

// mustCreateCommentUser 直接写库创建用户。
func mustCreateCommentUser(t testing.TB, conn *gorm.DB, username string) *models.User {
	t.Helper()

	user := models.User{
		Username: username,
		Nickname: username,
		Email:    username + "@example.com",
		Password: "test-hash",
	}
	if err := conn.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	return &user
}

// mustCreateCommentPost 直接写库创建文章。
func mustCreateCommentPost(t testing.TB, conn *gorm.DB, userID uint, title string) *models.Post {
	t.Helper()

	return mustCreateCommentPostWithStatus(t, conn, userID, title, models.PostStatusPublished)
}

// mustCreateCommentPostWithStatus 创建指定状态的文章，用于草稿/已发布两侧的用例。
func mustCreateCommentPostWithStatus(t testing.TB, conn *gorm.DB, userID uint, title, status string) *models.Post {
	t.Helper()

	post := models.Post{
		Title:   title,
		Content: "test content",
		UserID:  userID,
		Status:  status,
	}
	if err := conn.Create(&post).Error; err != nil {
		t.Fatalf("创建测试文章失败: %v", err)
	}
	return &post
}

func countCommentRows(t testing.TB, conn *gorm.DB) int64 {
	t.Helper()

	var n int64
	if err := conn.Unscoped().Model(&models.Comment{}).Count(&n).Error; err != nil {
		t.Fatalf("统计 comments 失败: %v", err)
	}
	return n
}

func TestCreateComment(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")

	comment, err := svc.Create(context.Background(), author.ID, post.ID, "  你好，世界  ")
	if err != nil {
		t.Fatalf("创建评论失败: %v", err)
	}

	if comment.ID == 0 {
		t.Fatal("评论 ID 没有被数据库回填")
	}
	if comment.Content != "你好，世界" {
		t.Fatalf("content = %q, 期望 trim 后的 %q", comment.Content, "你好，世界")
	}
	// 迭代 4 / 6.1：新评论默认 pending，等待管理员审核。
	if comment.Status != models.CommentStatusPending {
		t.Fatalf("status = %q, 期望默认 %q", comment.Status, models.CommentStatusPending)
	}
	if comment.PostID != post.ID {
		t.Fatalf("post_id = %d, 期望 %d", comment.PostID, post.ID)
	}
	if comment.UserID != author.ID {
		t.Fatalf("user_id = %d, 期望 %d", comment.UserID, author.ID)
	}
	if comment.User.Username != "alice" {
		t.Fatalf("username = %q, 期望 alice（Preload 未生效）", comment.User.Username)
	}
	if comment.CreatedAt.IsZero() {
		t.Fatal("created_at 未回填")
	}

	// 落库后再查一次，确认 status 与 content 与返回值一致。
	var stored models.Comment
	if err := svc.db.First(&stored, comment.ID).Error; err != nil {
		t.Fatalf("读取评论失败: %v", err)
	}
	if stored.Status != models.CommentStatusPending || stored.Content != "你好，世界" {
		t.Fatalf("落库内容不符: %+v", stored)
	}

	// 6.1：pending 不出现在公开列表，但出现在管理员审核队列。
	public, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("公开列表失败: %v", err)
	}
	if public.Total != 0 || len(public.Items) != 0 {
		t.Fatalf("公开列表 total=%d items=%d，期望 0（pending 不可见）", public.Total, len(public.Items))
	}

	queue, total, err := repository.NewCommentRepository(svc.db).
		ListByStatus(context.Background(), models.CommentStatusPending, 10, 0)
	if err != nil {
		t.Fatalf("审核队列查询失败: %v", err)
	}
	if total != 1 || len(queue) != 1 || queue[0].ID != comment.ID {
		t.Fatalf("审核队列 total=%d len=%d，期望只含新评论 %d", total, len(queue), comment.ID)
	}
}

func TestCreateCommentInvalidContent(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")

	cases := []struct {
		name    string
		content string
	}{
		{"空字符串", ""},
		{"只有空格", "    "},
		{"换行和制表符", "\n\t  \r\n"},
		{"超过 1000 字符", strings.Repeat("你", 1001)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Create(context.Background(), author.ID, post.ID, tc.content)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, 期望 ErrInvalidInput", err)
			}
		})
	}

	if n := countCommentRows(t, svc.db); n != 0 {
		t.Fatalf("非法内容不应落库，实际有 %d 条", n)
	}
}

func TestCreateCommentLengthBoundary(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")

	// 1000 个字符正好是上限，应按字符（rune）计数而不是字节。
	content := strings.Repeat("你", 1000)
	comment, err := svc.Create(context.Background(), author.ID, post.ID, content)
	if err != nil {
		t.Fatalf("1000 字符应允许，实际错误: %v", err)
	}
	if comment.Content != content {
		t.Fatalf("content 长度 = %d, 期望 1000", len([]rune(comment.Content)))
	}
}

// TestCreateCommentPostNotFound 覆盖公开读路径的三种不可见状态：
// 草稿、已软删、不存在，都不能创建评论，也不能落库。
func TestCreateCommentPostNotFound(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")

	draft := mustCreateCommentPostWithStatus(t, svc.db, author.ID, "草稿", models.PostStatusDraft)
	deleted := mustCreateCommentPost(t, svc.db, author.ID, "已删除")
	if err := svc.db.Delete(deleted).Error; err != nil {
		t.Fatalf("软删除测试文章失败: %v", err)
	}

	cases := []struct {
		name   string
		postID uint
	}{
		{name: "草稿", postID: draft.ID},
		{name: "已软删", postID: deleted.ID},
		{name: "不存在", postID: 999999},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Create(context.Background(), author.ID, tc.postID, "hello")
			if !errors.Is(err, ErrPostNotFound) {
				t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
			}
			if n := countCommentRows(t, svc.db); n != 0 {
				t.Fatalf("文章不可见时不应落库，实际有 %d 条", n)
			}
		})
	}
}

func TestListCommentsByPost(t *testing.T) {
	svc := newTestCommentService(t)
	alice := mustCreateCommentUser(t, svc.db, "alice")
	bob := mustCreateCommentUser(t, svc.db, "bob")
	post := mustCreateCommentPost(t, svc.db, alice.ID, "目标文章")
	otherPost := mustCreateCommentPost(t, svc.db, alice.ID, "其它文章")

	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)

	// 直接用库写入，方便固定时间和状态。
	rows := []models.Comment{
		{PostID: post.ID, UserID: bob.ID, Content: "第二条", Status: models.CommentStatusApproved, CreatedAt: base.Add(2 * time.Minute)},
		{PostID: post.ID, UserID: alice.ID, Content: "第一条", Status: models.CommentStatusApproved, CreatedAt: base.Add(time.Minute)},
		{PostID: post.ID, UserID: alice.ID, Content: "待审核", Status: models.CommentStatusPending, CreatedAt: base},
		{PostID: post.ID, UserID: alice.ID, Content: "已拒绝", Status: models.CommentStatusRejected, CreatedAt: base},
		{PostID: otherPost.ID, UserID: alice.ID, Content: "别的文章", Status: models.CommentStatusApproved, CreatedAt: base},
	}
	for i := range rows {
		if err := svc.db.Create(&rows[i]).Error; err != nil {
			t.Fatalf("写入测试评论失败: %v", err)
		}
	}
	// 软删除一条 approved，列表不应返回。
	deleted := rows[0]
	if err := svc.db.Delete(&deleted).Error; err != nil {
		t.Fatalf("软删除测试评论失败: %v", err)
	}

	page, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询评论失败: %v", err)
	}

	if len(page.Items) != 1 {
		t.Fatalf("返回 %d 条评论, 期望 1 条（approved 且未删除）: %+v", len(page.Items), page.Items)
	}
	if page.Total != 1 {
		t.Fatalf("total = %d, 期望 1（pending/rejected/软删/别的文章都不计）", page.Total)
	}
	if page.Items[0].Content != "第一条" {
		t.Fatalf("content = %q, 期望 第一条", page.Items[0].Content)
	}
	if page.Items[0].User.Username != "alice" {
		t.Fatalf("username = %q, 期望 alice（Preload 未生效）", page.Items[0].User.Username)
	}
}

func TestListCommentsOrder(t *testing.T) {
	svc := newTestCommentService(t)
	alice := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, alice.ID, "排序文章")

	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	// 先写晚的，再写早的，验证返回按 created_at ASC。
	late := models.Comment{PostID: post.ID, UserID: alice.ID, Content: "晚", Status: models.CommentStatusApproved, CreatedAt: base.Add(time.Minute)}
	early := models.Comment{PostID: post.ID, UserID: alice.ID, Content: "早", Status: models.CommentStatusApproved, CreatedAt: base}
	for _, c := range []*models.Comment{&late, &early} {
		if err := svc.db.Create(c).Error; err != nil {
			t.Fatalf("写入测试评论失败: %v", err)
		}
	}

	page, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询评论失败: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("返回 %d 条, 期望 2 条", len(page.Items))
	}
	if page.Items[0].Content != "早" || page.Items[1].Content != "晚" {
		t.Fatalf("排序错误: %q, %q（期望 早, 晚）", page.Items[0].Content, page.Items[1].Content)
	}
}

// TestListCommentsSameCreatedAtOrder 同一时间的评论按 id ASC 兜底。
// 故意按 3、1、2 插入：没有 id 排序时，PostgreSQL 的返回顺序不受控。
func TestListCommentsSameCreatedAtOrder(t *testing.T) {
	svc := newTestCommentService(t)
	alice := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, alice.ID, "同时间评论")

	createdAt := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for _, id := range []uint{3, 1, 2} {
		comment := models.Comment{
			ID:        id,
			PostID:    post.ID,
			UserID:    alice.ID,
			Content:   fmt.Sprintf("评论%d", id),
			Status:    models.CommentStatusApproved,
			CreatedAt: createdAt,
		}
		if err := svc.db.Create(&comment).Error; err != nil {
			t.Fatalf("写入测试评论失败: %v", err)
		}
	}

	page, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询评论失败: %v", err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("返回 %d 条, 期望 3 条", len(page.Items))
	}

	got := make([]uint, 0, len(page.Items))
	for _, c := range page.Items {
		got = append(got, c.ID)
	}
	want := []uint{1, 2, 3}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("id 顺序 = %v, 期望 %v（created_at 相同时按 id ASC）", got, want)
		}
	}
}

func TestListCommentsEmpty(t *testing.T) {
	svc := newTestCommentService(t)
	alice := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, alice.ID, "没有评论")

	page, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询评论失败: %v", err)
	}
	if page.Items == nil {
		t.Fatal("空结果应为非 nil 切片，否则 JSON 会输出 null")
	}
	if len(page.Items) != 0 || page.Total != 0 {
		t.Fatalf("返回 %d 条 total=%d, 期望 0 条", len(page.Items), page.Total)
	}
}

// TestListCommentsPaged 验证分页窗口：第一页、最后一页、越界页都带真实 total。
func TestListCommentsPaged(t *testing.T) {
	svc := newTestCommentService(t)
	alice := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, alice.ID, "分页文章")

	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for i := 0; i < 5; i++ {
		comment := models.Comment{
			PostID:    post.ID,
			UserID:    alice.ID,
			Content:   fmt.Sprintf("评论%d", i+1),
			Status:    models.CommentStatusApproved,
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
		}
		if err := svc.db.Create(&comment).Error; err != nil {
			t.Fatalf("写入测试评论失败: %v", err)
		}
	}

	first, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 2))
	if err != nil {
		t.Fatalf("第一页查询失败: %v", err)
	}
	if first.Total != 5 || first.Page != 1 || first.Size != 2 {
		t.Fatalf("第一页元数据不对: total=%d page=%d size=%d", first.Total, first.Page, first.Size)
	}
	if len(first.Items) != 2 || first.Items[0].Content != "评论1" || first.Items[1].Content != "评论2" {
		t.Fatalf("第一页内容不对: %+v", first.Items)
	}

	last, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(3, 2))
	if err != nil {
		t.Fatalf("最后一页查询失败: %v", err)
	}
	if last.Total != 5 || len(last.Items) != 1 || last.Items[0].Content != "评论5" {
		t.Fatalf("最后一页不对: total=%d %+v", last.Total, last.Items)
	}

	empty, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(99, 10))
	if err != nil {
		t.Fatalf("越界页查询失败: %v", err)
	}
	if empty.Total != 5 || empty.Items == nil || len(empty.Items) != 0 {
		t.Fatalf("越界页应为 [] 且 total=5，得到 %#v total=%d", empty.Items, empty.Total)
	}
}

// TestListCommentsPostNotFound 覆盖草稿、已软删、不存在三种文章。
// 草稿上故意放一条 approved 评论，证明过滤发生在「查文章」而不是「查评论」。
func TestListCommentsPostNotFound(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")

	draft := mustCreateCommentPostWithStatus(t, svc.db, author.ID, "草稿", models.PostStatusDraft)
	draftComment := models.Comment{
		PostID:  draft.ID,
		UserID:  author.ID,
		Content: "草稿下的评论",
		Status:  models.CommentStatusApproved,
	}
	if err := svc.db.Create(&draftComment).Error; err != nil {
		t.Fatalf("创建草稿评论失败: %v", err)
	}

	deleted := mustCreateCommentPost(t, svc.db, author.ID, "已删除")
	deletedComment := models.Comment{
		PostID:  deleted.ID,
		UserID:  author.ID,
		Content: "已删文章下的评论",
		Status:  models.CommentStatusApproved,
	}
	if err := svc.db.Create(&deletedComment).Error; err != nil {
		t.Fatalf("创建已删文章评论失败: %v", err)
	}
	if err := svc.db.Delete(deleted).Error; err != nil {
		t.Fatalf("软删除测试文章失败: %v", err)
	}

	cases := []struct {
		name   string
		postID uint
	}{
		{name: "草稿", postID: draft.ID},
		{name: "已软删", postID: deleted.ID},
		{name: "不存在", postID: 999999},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, err := svc.ListByPost(context.Background(), tc.postID, pagination.Normalize(1, 10))
			if !errors.Is(err, ErrPostNotFound) {
				t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
			}
			if page.Items != nil {
				t.Fatalf("文章不可见时不应返回评论: %+v", page.Items)
			}
		})
	}
}

// TestCommentPostQueryDatabaseError 确认数据库故障不会被误判成「文章不存在」。
func TestCommentPostQueryDatabaseError(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")

	sqlDB, err := svc.db.DB()
	if err != nil {
		t.Fatalf("获取底层连接池失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭连接池失败: %v", err)
	}

	if _, err := svc.Create(context.Background(), author.ID, post.ID, "hello"); err == nil || errors.Is(err, ErrPostNotFound) {
		t.Fatalf("Create err = %v，数据库故障不应返回 nil 或 ErrPostNotFound", err)
	}
	if _, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10)); err == nil || errors.Is(err, ErrPostNotFound) {
		t.Fatalf("ListByPost err = %v，数据库故障不应返回 nil 或 ErrPostNotFound", err)
	}
}

func TestDeleteComment(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	other := mustCreateCommentUser(t, svc.db, "bob")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")
	comment := mustCreateComment(t, svc, author.ID, post.ID, "要删除的评论")

	// 非作者不能删。
	if err := svc.Delete(context.Background(), other.ID, comment.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("非作者删除 err = %v, 期望 ErrForbidden", err)
	}

	// 作者软删除。
	if err := svc.Delete(context.Background(), author.ID, comment.ID); err != nil {
		t.Fatalf("作者删除失败: %v", err)
	}

	// API 不可见，但原始行仍在且 deleted_at 有值。
	page, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询评论失败: %v", err)
	}
	if len(page.Items) != 0 || page.Total != 0 {
		t.Fatalf("软删除后列表仍有 %d 条 total=%d", len(page.Items), page.Total)
	}

	var raw models.Comment
	if err := svc.db.Unscoped().First(&raw, comment.ID).Error; err != nil {
		t.Fatalf("原始行应保留，查询失败: %v", err)
	}
	if !raw.DeletedAt.Valid {
		t.Fatal("deleted_at 未写入")
	}

	// 重复删除 / 不存在都返回 ErrCommentNotFound。
	if err := svc.Delete(context.Background(), author.ID, comment.ID); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("重复删除 err = %v, 期望 ErrCommentNotFound", err)
	}
	if err := svc.Delete(context.Background(), author.ID, 999999); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("不存在的评论 err = %v, 期望 ErrCommentNotFound", err)
	}
}

func TestDeleteCommentConcurrent(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "标题")
	comment := mustCreateComment(t, svc, author.ID, post.ID, "并发删除")

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- svc.Delete(context.Background(), author.ID, comment.ID)
		}()
	}
	wg.Wait()
	close(errs)

	var okCount, notFoundCount int
	for err := range errs {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, ErrCommentNotFound):
			notFoundCount++
		default:
			t.Fatalf("并发删除出现意外错误: %v", err)
		}
	}
	if okCount != 1 || notFoundCount != 1 {
		t.Fatalf("并发删除结果 = 成功 %d / 404 %d，期望各 1", okCount, notFoundCount)
	}
}

// 迭代 2 起文章是软删除：Delete 只写 deleted_at，文章行和评论行都保留，
// 但公开接口看不到这篇文章。迭代 1「硬删级联带走评论」的断言已不成立。
func TestDeletePostCascadesComments(t *testing.T) {
	svc := newTestCommentService(t)
	author := mustCreateCommentUser(t, svc.db, "alice")
	post := mustCreateCommentPost(t, svc.db, author.ID, "将被删除")
	mustCreateComment(t, svc, author.ID, post.ID, "评论一")
	mustCreateComment(t, svc, author.ID, post.ID, "评论二")

	postSvc := NewPostService(repository.NewPostRepository(svc.db))
	if err := postSvc.Delete(context.Background(), false, author.ID, post.ID); err != nil {
		t.Fatalf("删除文章失败: %v", err)
	}

	// 文章行还在，只是 deleted_at 非空（软删）。
	var stored models.Post
	if err := svc.db.Unscoped().First(&stored, post.ID).Error; err != nil {
		t.Fatalf("软删后文章行应保留: %v", err)
	}
	if !stored.DeletedAt.Valid {
		t.Fatal("文章 deleted_at 应为非空")
	}

	// 评论行也保留：软删不触发数据库级联。
	if n := countCommentRows(t, svc.db); n != 2 {
		t.Fatalf("软删后评论应保留 2 条，实际 %d 条", n)
	}

	// 对外不可见：公开文章接口和评论接口都应 404。
	if _, err := postSvc.Get(context.Background(), post.ID); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("软删后 Get 应返回 ErrPostNotFound，实际 %v", err)
	}
	if _, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10)); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("软删后 ListByPost 应返回 ErrPostNotFound，实际 %v", err)
	}
}

// deleteAfterFindPostRepo 包装 PostRepository：FindPublishedByID 成功返回后立刻动 posts 表，
// 复现「存在性检查通过 → 插入评论前文章被删」这个几毫秒的时间窗。
// 只对 targetID 生效，且只触发一次。
type deleteAfterFindPostRepo struct {
	repository.PostRepository
	targetID uint
	deleteFn func(postID uint)
	once     sync.Once
}

func (r *deleteAfterFindPostRepo) FindPublishedByID(ctx context.Context, id uint) (*models.Post, error) {
	post, err := r.PostRepository.FindPublishedByID(ctx, id)
	if err == nil && id == r.targetID {
		r.once.Do(func() { r.deleteFn(id) })
	}
	return post, err
}

// 3.8 场景一：检查通过后文章被软删。
// posts 行还在，外键仍满足，评论会插进去；但文章与评论对外都不可见，
// 且之后的创建直接 404。关键是全程不出现内部错误（500）。
func TestCreateCommentPostSoftDeletedAfterCheck(t *testing.T) {
	env := newTestCommentService(t)
	author := mustCreateCommentUser(t, env.db, "alice")
	post := mustCreateCommentPost(t, env.db, author.ID, "检查后软删")

	repo := &deleteAfterFindPostRepo{
		PostRepository: repository.NewPostRepository(env.db),
		targetID:       post.ID,
		deleteFn: func(id uint) {
			if err := env.db.Exec("UPDATE posts SET deleted_at = now() WHERE id = ?", id).Error; err != nil {
				t.Errorf("软删文章失败: %v", err)
			}
		},
	}
	svc := NewCommentService(repository.NewCommentRepository(env.db), repo)

	comment, err := svc.Create(context.Background(), author.ID, post.ID, "竞态评论")
	if err != nil {
		t.Fatalf("软删竞态不应报错（软删行仍满足外键），实际 %v", err)
	}
	if comment == nil || comment.ID == 0 {
		t.Fatalf("评论应创建成功，实际 %+v", comment)
	}

	// 返回成功的评论，不能通过已删文章的接口访问。
	if _, err := svc.ListByPost(context.Background(), post.ID, pagination.Normalize(1, 10)); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("已删文章下评论应不可访问，实际 %v", err)
	}
	// 后续创建在存在性检查阶段就 404。
	if _, err := svc.Create(context.Background(), author.ID, post.ID, "再来一条"); !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("后续创建应返回 ErrPostNotFound，实际 %v", err)
	}
}

// 3.8 场景二：检查通过后文章行被真删（宕机/人工清理等极端情况）。
// 插入评论会触发 23503 外键错误，必须映射成 ErrPostNotFound（404），不能是 500。
func TestCreateCommentPostGoneBeforeInsert(t *testing.T) {
	env := newTestCommentService(t)
	author := mustCreateCommentUser(t, env.db, "alice")
	post := mustCreateCommentPost(t, env.db, author.ID, "检查后真删")

	repo := &deleteAfterFindPostRepo{
		PostRepository: repository.NewPostRepository(env.db),
		targetID:       post.ID,
		deleteFn: func(id uint) {
			if err := env.db.Exec("DELETE FROM posts WHERE id = ?", id).Error; err != nil {
				t.Errorf("硬删文章失败: %v", err)
			}
		},
	}
	svc := NewCommentService(repository.NewCommentRepository(env.db), repo)

	_, err := svc.Create(context.Background(), author.ID, post.ID, "竞态评论")
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("外键错误应映射为 ErrPostNotFound，实际 %v", err)
	}
	if n := countCommentRows(t, env.db); n != 0 {
		t.Fatalf("失败后不应有评论落库，实际 %d 条", n)
	}
}

// mustCreateComment 走 service 创建评论，失败直接终止测试。
func mustCreateComment(t testing.TB, env *commentTestEnv, userID, postID uint, content string) *models.Comment {
	t.Helper()

	comment, err := env.Create(context.Background(), userID, postID, content)
	if err != nil {
		t.Fatalf("创建测试评论失败: %v", err)
	}
	return comment
}
