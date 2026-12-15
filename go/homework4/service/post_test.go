package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"blog/db"
	"blog/migrations"
	"blog/models"
	"blog/pkg/pagination"
	"blog/repository"

	"gorm.io/gorm"
)

// postTestEnv 把 service 和底层连接放在一起。
// 测试既可以通过嵌入的 *PostService 调业务方法，也可以用 db 直接造数据、注册 GORM 回调。
type postTestEnv struct {
	*PostService
	db    *gorm.DB
	sqlDB *sql.DB
}

// newTestPostService 连接 blog_test、迁移、清空数据，返回可用的测试环境。
// 没有设置 TEST_DATABASE_URL 时跳过测试；接受 testing.TB 以便测试与基准共用。
func newTestPostService(t testing.TB) *postTestEnv {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	conn, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	if err := conn.Exec("TRUNCATE TABLE comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理测试数据失败: %v", err)
	}
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取底层连接池失败: %v", err)
	}
	// 与生产同量级的上限：100 并发用例走排队，避免测试进程把 Postgres 连接打满。
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(10)
	// 每个用例一个连接池；只 TRUNCATE 不 Close 会让压测时连接数持续累积。
	t.Cleanup(func() {
		if err := conn.Exec("TRUNCATE TABLE comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
			// 部分故障用例会主动关闭 sqlDB 模拟数据库不可用；此时用短连接补做清理。
			cleanupConn, openErr := db.New(dsn)
			if openErr != nil {
				t.Errorf("清理测试数据失败: %v；重连测试库失败: %v", err, openErr)
			} else {
				if err := cleanupConn.Exec("TRUNCATE TABLE comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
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

	return &postTestEnv{
		PostService: NewPostService(repository.NewPostRepository(conn)),
		db:          conn,
		sqlDB:       sqlDB,
	}
}

// mustCreateUser 直接写库创建用户，省去走注册流程。
func mustCreateUser(t testing.TB, env *postTestEnv, username string) *models.User {
	t.Helper()

	user := models.User{
		Username: username,
		Nickname: username,
		Email:    username + "@example.com",
		Password: "test-hash",
	}
	if err := env.db.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	return &user
}

func strPtr(s string) *string {
	return &s
}

// mustCreatePost 走 Create 创建文章并置为已发布，失败直接终止测试。
// 迭代 2 的公开读路径只返回 published；草稿夹具在 3.3 单独加。
func mustCreatePost(t testing.TB, env *postTestEnv, userID uint, title, content string) *models.Post {
	t.Helper()

	post, err := env.Create(context.Background(), userID, title, content, nil)
	if err != nil {
		t.Fatalf("创建测试文章失败: %v", err)
	}
	if err := env.db.Model(&models.Post{}).Where("id = ?", post.ID).
		Update("status", models.PostStatusPublished).Error; err != nil {
		t.Fatalf("发布测试文章失败: %v", err)
	}
	post.Status = models.PostStatusPublished
	return post
}

// mustCreateDraftPost 走 Create 创建草稿（库默认值），失败直接终止测试。
func mustCreateDraftPost(t testing.TB, env *postTestEnv, userID uint, title, content string) *models.Post {
	t.Helper()

	post, err := env.Create(context.Background(), userID, title, content, nil)
	if err != nil {
		t.Fatalf("创建草稿失败: %v", err)
	}
	return post
}

func TestCreatePost(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	// 标题带首尾空格、内容带空格和换行，验证 trim 只作用于标题。
	post, err := svc.Create(context.Background(), user.ID, "  第一篇  ", "  第一行\n第二行  ", nil)
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	if post.ID == 0 {
		t.Fatal("文章 ID 没有被数据库回填")
	}
	if post.Title != "第一篇" {
		t.Fatalf("title = %q, 期望 %q", post.Title, "第一篇")
	}
	if post.Content != "  第一行\n第二行  " {
		t.Fatalf("content 被改写: %q", post.Content)
	}
	if post.UserID != user.ID {
		t.Fatalf("user_id = %d, 期望 %d", post.UserID, user.ID)
	}
	if post.User.Username != user.Username {
		t.Fatalf("username = %q, 期望 %q", post.User.Username, user.Username)
	}

	// 边界：200 个字符的标题可以创建。
	title200 := strings.Repeat("世", 200)
	post2, err := svc.Create(context.Background(), user.ID, title200, "内容", nil)
	if err != nil {
		t.Fatalf("200 字符标题创建失败: %v", err)
	}
	if post2.Title != title200 {
		t.Fatalf("200 字符标题被改写, 长度 = %d", len([]rune(post2.Title)))
	}
}

func TestCreatePostInvalid(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	tests := []struct {
		name    string
		title   string
		content string
	}{
		{"标题为空", "", "内容"},
		{"标题为空白", "  \n\t", "内容"},
		{"标题超过200字符", strings.Repeat("世", 201), "内容"},
		{"内容为空", "标题", ""},
		{"内容为空白", "标题", "  \n\t"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			post, err := svc.Create(context.Background(), user.ID, tt.title, tt.content, nil)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, 期望 ErrInvalidInput", err)
			}
			if post != nil {
				t.Fatalf("失败时不应返回文章: %+v", post)
			}

			var count int64
			if err := svc.db.Model(&models.Post{}).Count(&count).Error; err != nil {
				t.Fatalf("统计文章数失败: %v", err)
			}
			if count != 0 {
				t.Fatalf("校验失败却写入了 %d 条文章", count)
			}
		})
	}
}

func TestCreatePostStatus(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	// 从库里读真实 status，确认落库值而不只是结构体字段。
	dbStatus := func(t *testing.T, id uint) string {
		t.Helper()
		var p models.Post
		if err := svc.db.Unscoped().First(&p, id).Error; err != nil {
			t.Fatalf("读取文章 %d 失败: %v", id, err)
		}
		return p.Status
	}

	t.Run("未传默认 draft", func(t *testing.T) {
		post, err := svc.Create(context.Background(), user.ID, "标题", "内容", nil)
		if err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		if post.Status != models.PostStatusDraft {
			t.Fatalf("status = %q, 期望 draft", post.Status)
		}
		if got := dbStatus(t, post.ID); got != models.PostStatusDraft {
			t.Fatalf("落库 status = %q, 期望 draft", got)
		}
	})

	for _, status := range []string{models.PostStatusDraft, models.PostStatusPublished} {
		status := status
		t.Run("显式 "+status, func(t *testing.T) {
			post, err := svc.Create(context.Background(), user.ID, "标题", "内容", strPtr(status))
			if err != nil {
				t.Fatalf("创建失败: %v", err)
			}
			if post.Status != status {
				t.Fatalf("status = %q, 期望 %q", post.Status, status)
			}
			if got := dbStatus(t, post.ID); got != status {
				t.Fatalf("落库 status = %q, 期望 %q", got, status)
			}
		})
	}

	for _, status := range []string{"", "archived", "DRAFT"} {
		status := status
		name := status
		if name == "" {
			name = "空串"
		}
		t.Run("非法值 "+name, func(t *testing.T) {
			post, err := svc.Create(context.Background(), user.ID, "标题", "内容", strPtr(status))
			if !errors.Is(err, ErrInvalidStatus) {
				t.Fatalf("err = %v, 期望 ErrInvalidStatus", err)
			}
			if post != nil {
				t.Fatalf("失败时不应返回文章: %+v", post)
			}
		})
	}
}

func TestListPosts(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	// 空表必须返回非 nil 空切片，序列化才是 []。
	page, err := svc.List(context.Background(), "", pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询空列表失败: %v", err)
	}
	posts := page.Items
	if posts == nil {
		t.Fatal("空列表返回了 nil，期望非 nil 空切片")
	}
	if len(posts) != 0 {
		t.Fatalf("空表返回 %d 条文章", len(posts))
	}

	p1 := mustCreatePost(t, svc, user.ID, "第一篇", "内容1")
	p2 := mustCreatePost(t, svc, user.ID, "第二篇", "内容2")
	p3 := mustCreatePost(t, svc, user.ID, "第三篇", "内容3")

	page, err = svc.List(context.Background(), "", pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询列表失败: %v", err)
	}
	posts = page.Items
	if len(posts) != 3 {
		t.Fatalf("返回 %d 条文章, 期望 3", len(posts))
	}

	wantIDs := []uint{p3.ID, p2.ID, p1.ID}
	for i, want := range wantIDs {
		if posts[i].ID != want {
			t.Fatalf("第 %d 条 id = %d, 期望 %d（应按创建时间/ID 倒序）", i, posts[i].ID, want)
		}
		if posts[i].User.Username != user.Username {
			t.Fatalf("第 %d 条 username = %q, 期望 %q", i, posts[i].User.Username, user.Username)
		}
	}
}

func TestListMine(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	other := mustCreateUser(t, svc, "other")

	// 没文章时返回非 nil 空切片，序列化才是 []。
	empty, err := svc.ListMine(context.Background(), owner.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询空列表失败: %v", err)
	}
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Fatalf("空列表 = %#v, 期望非 nil 空切片", empty.Items)
	}
	if empty.Total != 0 {
		t.Fatalf("空列表 total = %d, want 0", empty.Total)
	}

	// 作者自己的草稿、已发布、已删除，以及他人的文章。
	draft := mustCreateDraftPost(t, svc, owner.ID, "我的草稿", "草稿内容")
	published := mustCreatePost(t, svc, owner.ID, "我的已发布", "发布内容")
	deleted := mustCreateDraftPost(t, svc, owner.ID, "将删除", "内容")
	if err := svc.Delete(context.Background(), false, owner.ID, deleted.ID); err != nil {
		t.Fatalf("删除辅助文章失败: %v", err)
	}
	mustCreatePost(t, svc, other.ID, "别人的文章", "内容")

	posts, err := svc.ListMine(context.Background(), owner.ID, pagination.Normalize(1, 10))
	if err != nil {
		t.Fatalf("查询作者列表失败: %v", err)
	}
	// created_at DESC, id DESC：published 晚于 draft 创建，所以排前面。
	wantIDs := []uint{published.ID, draft.ID}
	if posts.Total != int64(len(wantIDs)) {
		t.Fatalf("total = %d, 期望 %d", posts.Total, len(wantIDs))
	}
	if len(posts.Items) != len(wantIDs) {
		t.Fatalf("返回 %d 条, 期望 %d: %+v", len(posts.Items), len(wantIDs), posts.Items)
	}
	for i, want := range wantIDs {
		if posts.Items[i].ID != want {
			t.Fatalf("第 %d 条 id = %d, 期望 %d（应按创建时间/ID 倒序）", i, posts.Items[i].ID, want)
		}
		if posts.Items[i].User.Username != owner.Username {
			t.Fatalf("第 %d 条 username = %q, 期望 %q", i, posts.Items[i].User.Username, owner.Username)
		}
	}
	if posts.Items[1].Status != models.PostStatusDraft {
		t.Fatalf("作者列表应包含草稿，status = %q", posts.Items[1].Status)
	}
}

// 3.10：作者列表分页——首页、末页、越界页、空结果。
func TestListMinePaged(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")

	// 空结果：items 非 nil，total 为 0。
	empty, err := svc.ListMine(context.Background(), owner.ID, pagination.Normalize(1, 2))
	if err != nil {
		t.Fatalf("空结果查询失败: %v", err)
	}
	if empty.Items == nil || len(empty.Items) != 0 || empty.Total != 0 {
		t.Fatalf("空结果不对: %+v", empty)
	}

	// 5 篇：3 草稿 + 2 已发布。
	var created []uint
	for i := 0; i < 3; i++ {
		created = append(created, mustCreateDraftPost(t, svc, owner.ID, "草稿", "内容").ID)
	}
	for i := 0; i < 2; i++ {
		created = append(created, mustCreatePost(t, svc, owner.ID, "已发布", "内容").ID)
	}
	// 倒序期望：最后创建的排最前。
	want := []uint{created[4], created[3], created[2], created[1], created[0]}

	first, err := svc.ListMine(context.Background(), owner.ID, pagination.Normalize(1, 2))
	if err != nil {
		t.Fatalf("首页查询失败: %v", err)
	}
	if first.Total != 5 || first.Page != 1 || first.Size != 2 || len(first.Items) != 2 {
		t.Fatalf("首页不对: total=%d page=%d size=%d len=%d", first.Total, first.Page, first.Size, len(first.Items))
	}
	if first.Items[0].ID != want[0] || first.Items[1].ID != want[1] {
		t.Fatalf("首页顺序不对: %d, %d", first.Items[0].ID, first.Items[1].ID)
	}

	last, err := svc.ListMine(context.Background(), owner.ID, pagination.Normalize(3, 2))
	if err != nil {
		t.Fatalf("末页查询失败: %v", err)
	}
	if last.Total != 5 || len(last.Items) != 1 || last.Items[0].ID != want[4] {
		t.Fatalf("末页不对: total=%d items=%+v", last.Total, last.Items)
	}

	out, err := svc.ListMine(context.Background(), owner.ID, pagination.Normalize(99, 2))
	if err != nil {
		t.Fatalf("越界页查询失败: %v", err)
	}
	if out.Total != 5 {
		t.Fatalf("越界页 total = %d, want 5", out.Total)
	}
	if out.Items == nil || len(out.Items) != 0 {
		t.Fatalf("越界页 items = %#v, want []", out.Items)
	}
}

func TestGetMine(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	other := mustCreateUser(t, svc, "other")

	draft := mustCreateDraftPost(t, svc, owner.ID, "我的草稿", "草稿内容")
	published := mustCreatePost(t, svc, owner.ID, "我的已发布", "发布内容")
	deleted := mustCreatePost(t, svc, owner.ID, "将删除", "内容")
	if err := svc.Delete(context.Background(), false, owner.ID, deleted.ID); err != nil {
		t.Fatalf("删除辅助文章失败: %v", err)
	}

	tests := []struct {
		name    string
		userID  uint
		postID  uint
		wantErr error
	}{
		{"作者读自己的草稿", owner.ID, draft.ID, nil},
		{"作者读自己的已发布", owner.ID, published.ID, nil},
		{"他人读草稿返回 404", other.ID, draft.ID, ErrPostNotFound},
		{"他人读已发布也返回 404", other.ID, published.ID, ErrPostNotFound},
		{"文章不存在", owner.ID, 99999, ErrPostNotFound},
		{"作者读已删除文章", owner.ID, deleted.ID, ErrPostNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			post, err := svc.GetMine(context.Background(), tt.userID, tt.postID)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, 期望 %v", err, tt.wantErr)
				}
				if post != nil {
					t.Fatalf("出错时返回了文章: %+v", post)
				}
				return
			}
			if err != nil {
				t.Fatalf("查询失败: %v", err)
			}
			if post.ID != tt.postID {
				t.Fatalf("id = %d, 期望 %d", post.ID, tt.postID)
			}
			// 作者入口必须返回完整内容。
			if post.Content == "" {
				t.Fatal("作者详情缺少 content")
			}
		})
	}
}

func TestGetPost(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")
	created := mustCreatePost(t, svc, user.ID, "第一篇", "hello")

	post, err := svc.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if post.ID != created.ID || post.Title != "第一篇" || post.Content != "hello" {
		t.Fatalf("查询结果不对: %+v", post)
	}
	if post.User.Username != user.Username {
		t.Fatalf("username = %q, 期望 %q", post.User.Username, user.Username)
	}

	// 不存在映射成业务错误，不是 404 之外的数据库错误。
	_, err = svc.Get(context.Background(), 99999)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
	}
}

func TestUpdatePostPartial(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	tests := []struct {
		name        string
		title       *string
		content     *string
		wantTitle   string
		wantContent string
	}{
		{"只改标题", strPtr("新标题"), nil, "新标题", "旧内容"},
		{"只改内容", nil, strPtr("新内容"), "旧标题", "新内容"},
		{"两个都改", strPtr("新标题"), strPtr("新内容"), "新标题", "新内容"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			post := mustCreatePost(t, svc, user.ID, "旧标题", "旧内容")

			updated, err := svc.Update(context.Background(), false, user.ID, post.ID, tt.title, tt.content)
			if err != nil {
				t.Fatalf("更新失败: %v", err)
			}
			if updated.Title != tt.wantTitle || updated.Content != tt.wantContent {
				t.Fatalf("返回 title=%q content=%q, 期望 %q/%q",
					updated.Title, updated.Content, tt.wantTitle, tt.wantContent)
			}
			if updated.User.Username != user.Username {
				t.Fatalf("username = %q, 期望 %q", updated.User.Username, user.Username)
			}

			// 再查一次，确认真的落库。
			var stored models.Post
			if err := svc.db.First(&stored, post.ID).Error; err != nil {
				t.Fatalf("回查失败: %v", err)
			}
			if stored.Title != tt.wantTitle || stored.Content != tt.wantContent {
				t.Fatalf("库中 title=%q content=%q, 期望 %q/%q",
					stored.Title, stored.Content, tt.wantTitle, tt.wantContent)
			}
		})
	}
}

func TestUpdatePostConcurrent(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	for i := 0; i < 50; i++ {
		post := mustCreatePost(t, svc, user.ID, "旧标题", "旧内容")

		var wg sync.WaitGroup
		var errTitle, errContent error
		start := make(chan struct{})
		wg.Add(2)

		go func() {
			defer wg.Done()
			<-start
			_, errTitle = svc.Update(context.Background(), false, user.ID, post.ID, strPtr("新标题"), nil)
		}()

		go func() {
			defer wg.Done()
			<-start
			_, errContent = svc.Update(context.Background(), false, user.ID, post.ID, nil, strPtr("新内容"))
		}()

		// 两个 goroutine 都准备好后再同时放行，尽量缩小启动时间差。
		close(start)
		wg.Wait()

		if errTitle != nil {
			t.Fatalf("第 %d 轮更新 title 失败: %v", i, errTitle)
		}
		if errContent != nil {
			t.Fatalf("第 %d 轮更新 content 失败: %v", i, errContent)
		}

		got, err := svc.Get(context.Background(), post.ID)
		if err != nil {
			t.Fatalf("第 %d 轮回查失败: %v", i, err)
		}
		if got.Title != "新标题" || got.Content != "新内容" {
			t.Fatalf("第 %d 轮丢字段: title=%q content=%q, 期望 %q/%q",
				i, got.Title, got.Content, "新标题", "新内容")
		}
	}
}

func TestUpdatePostInvalid(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	tests := []struct {
		name    string
		title   *string
		content *string
	}{
		{"两个字段都没传", nil, nil},
		{"标题为空", strPtr(""), nil},
		{"标题为空白", strPtr("  \n"), nil},
		{"内容为空", nil, strPtr("")},
		{"内容为空白", nil, strPtr(" \t\n")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			post := mustCreatePost(t, svc, user.ID, "原标题", "原内容")

			_, err := svc.Update(context.Background(), false, user.ID, post.ID, tt.title, tt.content)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, 期望 ErrInvalidInput", err)
			}

			var stored models.Post
			if err := svc.db.First(&stored, post.ID).Error; err != nil {
				t.Fatalf("回查失败: %v", err)
			}
			if stored.Title != "原标题" || stored.Content != "原内容" {
				t.Fatalf("校验失败却修改了数据: title=%q content=%q", stored.Title, stored.Content)
			}
		})
	}
}

func TestUpdatePostForbidden(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	other := mustCreateUser(t, svc, "other")
	post := mustCreatePost(t, svc, owner.ID, "原标题", "原内容")

	_, err := svc.Update(context.Background(), false, other.ID, post.ID, strPtr("篡改"), nil)
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v, 期望 ErrForbidden", err)
	}

	var stored models.Post
	if err := svc.db.First(&stored, post.ID).Error; err != nil {
		t.Fatalf("回查失败: %v", err)
	}
	if stored.Title != "原标题" {
		t.Fatalf("非作者更新后标题变成 %q", stored.Title)
	}
}

func TestUpdatePostNotFound(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	// 文章不存在时优先 404，即使请求者也不是作者。
	_, err := svc.Update(context.Background(), false, user.ID, 99999, strPtr("新标题"), nil)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
	}
}

// 可见性矩阵：非作者对草稿必须 404（不泄露存在），对已发布才 403。
func TestUpdatePostVisibility(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	other := mustCreateUser(t, svc, "other")

	t.Run("非作者更新草稿返回 404", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, owner.ID, "草稿标题", "草稿内容")

		_, err := svc.Update(context.Background(), false, other.ID, post.ID, strPtr("篡改"), nil)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
		}
		assertPostUnchanged(t, svc, post.ID, "草稿标题", "草稿内容")
	})

	t.Run("非作者更新已发布返回 403", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "发布标题", "发布内容")

		_, err := svc.Update(context.Background(), false, other.ID, post.ID, strPtr("篡改"), nil)
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("err = %v, 期望 ErrForbidden", err)
		}
		assertPostUnchanged(t, svc, post.ID, "发布标题", "发布内容")
	})

	t.Run("作者更新自己的草稿", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, owner.ID, "草稿标题", "草稿内容")

		updated, err := svc.Update(context.Background(), false, owner.ID, post.ID, strPtr("新标题"), nil)
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if updated.Title != "新标题" {
			t.Fatalf("title = %q, 期望 新标题", updated.Title)
		}
	})
}

// assertPostUnchanged 直接查库，确认失败请求没有改动数据。
func assertPostUnchanged(t *testing.T, svc *postTestEnv, postID uint, wantTitle, wantContent string) {
	t.Helper()

	var stored models.Post
	if err := svc.db.First(&stored, postID).Error; err != nil {
		t.Fatalf("回查失败: %v", err)
	}
	if stored.Title != wantTitle || stored.Content != wantContent {
		t.Fatalf("数据被改动: title=%q content=%q, 期望 %q/%q",
			stored.Title, stored.Content, wantTitle, wantContent)
	}
}

func TestDeletePost(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	other := mustCreateUser(t, svc, "other")

	t.Run("作者删除", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "待删除", "内容")

		if err := svc.Delete(context.Background(), false, owner.ID, post.ID); err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if _, err := svc.Get(context.Background(), post.ID); !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("删除后 Get err = %v, 期望 ErrPostNotFound", err)
		}
	})

	t.Run("非作者删除", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "别人的文章", "内容")

		err := svc.Delete(context.Background(), false, other.ID, post.ID)
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("err = %v, 期望 ErrForbidden", err)
		}
		if _, err := svc.Get(context.Background(), post.ID); err != nil {
			t.Fatalf("非作者删除后文章不应消失: %v", err)
		}
	})

	t.Run("删除不存在的文章", func(t *testing.T) {
		err := svc.Delete(context.Background(), false, owner.ID, 99999)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
		}
	})

	t.Run("重复删除", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "重复删除", "内容")

		if err := svc.Delete(context.Background(), false, owner.ID, post.ID); err != nil {
			t.Fatalf("第一次删除失败: %v", err)
		}
		err := svc.Delete(context.Background(), false, owner.ID, post.ID)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("第二次删除 err = %v, 期望 ErrPostNotFound", err)
		}
	})
}

// 删除的可见性矩阵：草稿对非作者 404，已发布对非作者 403。
func TestDeletePostVisibility(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	other := mustCreateUser(t, svc, "other")

	t.Run("非作者删除草稿返回 404", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, owner.ID, "草稿标题", "草稿内容")

		err := svc.Delete(context.Background(), false, other.ID, post.ID)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
		}
		// 没有被软删除，正常查询仍能看到。
		assertPostUnchanged(t, svc, post.ID, "草稿标题", "草稿内容")
	})

	t.Run("非作者删除已发布返回 403", func(t *testing.T) {
		post := mustCreatePost(t, svc, owner.ID, "发布标题", "发布内容")

		err := svc.Delete(context.Background(), false, other.ID, post.ID)
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("err = %v, 期望 ErrForbidden", err)
		}
		assertPostUnchanged(t, svc, post.ID, "发布标题", "发布内容")
	})

	t.Run("作者删除自己的草稿", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, owner.ID, "待删除草稿", "内容")

		if err := svc.Delete(context.Background(), false, owner.ID, post.ID); err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if _, err := svc.GetMine(context.Background(), owner.ID, post.ID); !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("删除后 GetMine err = %v, 期望 ErrPostNotFound", err)
		}
	})
}

// 在查询和删除之间用另一条连接删掉文章，覆盖 RowsAffected == 0 的兜底分支。
func TestDeletePostConcurrentDelete(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	post := mustCreatePost(t, svc, owner.ID, "并发删除", "内容")

	sqlDB, err := svc.db.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}

	// Delete 里的 First 执行完后，立刻用独立连接删掉同一行，
	// 模拟另一个请求在“查到”和“删除”之间完成删除。
	if err := svc.db.Callback().Query().After("gorm:query").Register("test:delete_after_find", func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*models.Post)
		if !ok || dest.ID != post.ID {
			return
		}
		if _, err := sqlDB.Exec("DELETE FROM posts WHERE id = $1", post.ID); err != nil {
			t.Errorf("模拟并发删除失败: %v", err)
		}
	}); err != nil {
		t.Fatalf("注册查询回调失败: %v", err)
	}

	// 查到文章 → 作者校验通过 → 条件删除影响 0 行 → 兜底返回 404。
	err = svc.Delete(context.Background(), false, owner.ID, post.ID)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v, 期望 ErrPostNotFound（RowsAffected == 0）", err)
	}
}

// 文章已写入，但创建后的回查失败时，应返回错误而不是成功的半成品。
func TestCreatePostRequeryError(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	// 回查时 Dest 是已带 ID 的 *models.Post；首次 Create 不走查询回调。
	forced := errors.New("forced requery error")
	if err := svc.db.Callback().Query().Before("gorm:query").Register("test:fail_requery", func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*models.Post)
		if !ok || dest.ID == 0 {
			return
		}
		tx.AddError(forced)
	}); err != nil {
		t.Fatalf("注册查询回调失败: %v", err)
	}

	post, err := svc.Create(context.Background(), user.ID, "标题", "内容", nil)
	if err == nil {
		t.Fatal("回查失败却返回成功")
	}
	if post != nil {
		t.Fatalf("失败时不应返回文章: %+v", post)
	}
	if errors.Is(err, ErrInvalidInput) {
		t.Fatalf("回查错误被误判成参数错误: %v", err)
	}

	// 写入已经发生：这是“创建成功但响应失败”的已知行为。
	var count int64
	if err := svc.db.Model(&models.Post{}).Count(&count).Error; err != nil {
		t.Fatalf("统计文章数失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("文章数 = %d, 期望 1（Insert 已执行）", count)
	}
}

// 回查 miss（记录不存在）应映射成 ErrPostNotFound，不能被误映射成评论错误。
func TestCreatePostRequeryNotFound(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")

	// 只拦截「创建后带 ID 的回查」，让 FindByID 返回 ErrNotFound。
	if err := svc.db.Callback().Query().Before("gorm:query").Register("test:requery_not_found", func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*models.Post)
		if !ok || dest.ID == 0 {
			return
		}
		tx.AddError(gorm.ErrRecordNotFound)
	}); err != nil {
		t.Fatalf("注册查询回调失败: %v", err)
	}

	post, err := svc.Create(context.Background(), user.ID, "标题", "内容", nil)
	if !errors.Is(err, ErrPostNotFound) {
		t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
	}
	if post != nil {
		t.Fatalf("失败时不应返回文章: %+v", post)
	}
}

// 保存语句失败时返回原始错误，且数据保持原样。
func TestUpdatePostSaveError(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")
	post := mustCreatePost(t, svc, user.ID, "原标题", "原内容")

	// 查询和作者校验都通过后，让 UPDATE 语句本身报错。
	forced := errors.New("forced save error")
	if err := svc.db.Callback().Update().Before("gorm:update").Register("test:fail_save", func(tx *gorm.DB) {
		tx.AddError(forced)
	}); err != nil {
		t.Fatalf("注册更新回调失败: %v", err)
	}

	updated, err := svc.Update(context.Background(), false, user.ID, post.ID, strPtr("新标题"), nil)
	if err == nil {
		t.Fatal("Save 失败却返回成功")
	}
	if updated != nil {
		t.Fatalf("失败时不应返回文章: %+v", updated)
	}
	if errors.Is(err, ErrPostNotFound) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrInvalidInput) {
		t.Fatalf("保存错误被误判成业务错误: %v", err)
	}

	var stored models.Post
	if err := svc.db.First(&stored, post.ID).Error; err != nil {
		t.Fatalf("回查失败: %v", err)
	}
	if stored.Title != "原标题" {
		t.Fatalf("保存失败后标题变成 %q", stored.Title)
	}
}

// 删除语句本身失败时返回原始错误，不能伪装成 404/403。
func TestDeletePostDeleteError(t *testing.T) {
	svc := newTestPostService(t)
	owner := mustCreateUser(t, svc, "owner")
	post := mustCreatePost(t, svc, owner.ID, "删除失败", "内容")

	// 查询和作者校验都通过后，让 DELETE 语句本身报错。
	forced := errors.New("forced delete error")
	if err := svc.db.Callback().Delete().Before("gorm:delete").Register("test:fail_delete", func(tx *gorm.DB) {
		tx.AddError(forced)
	}); err != nil {
		t.Fatalf("注册删除回调失败: %v", err)
	}

	err := svc.Delete(context.Background(), false, owner.ID, post.ID)
	if err == nil {
		t.Fatal("DELETE 失败却返回成功")
	}
	if errors.Is(err, ErrPostNotFound) || errors.Is(err, ErrForbidden) {
		t.Fatalf("删除错误被误判成业务错误: %v", err)
	}
}

// 数据库不可用时，五个方法都应返回错误，且不能被误判成 404/403/400。
func TestPostDatabaseError(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "porter")
	post := mustCreatePost(t, svc, user.ID, "标题", "内容")

	sqlDB, err := svc.db.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试连接失败: %v", err)
	}

	assertDBError := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: 数据库不可用却返回成功", name)
		}
		if errors.Is(err, ErrPostNotFound) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: 数据库错误被误判成业务错误: %v", name, err)
		}
	}

	_, err = svc.Create(context.Background(), user.ID, "标题", "内容", nil)
	assertDBError("Create", err)

	_, err = svc.List(context.Background(), "", pagination.Normalize(1, 10))
	assertDBError("List", err)

	_, err = svc.Get(context.Background(), post.ID)
	assertDBError("Get", err)

	_, err = svc.Update(context.Background(), false, user.ID, post.ID, strPtr("新标题"), nil)
	assertDBError("Update", err)

	err = svc.Delete(context.Background(), false, user.ID, post.ID)
	assertDBError("Delete", err)

	err = svc.Publish(context.Background(), user.ID, post.ID)
	assertDBError("Publish", err)

	// 作者读取：不能把数据库故障误判成 404。
	_, err = svc.GetMine(context.Background(), user.ID, post.ID)
	assertDBError("GetMine", err)

	_, err = svc.ListMine(context.Background(), user.ID, pagination.Normalize(1, 10))
	assertDBError("ListMine", err)
}

func TestPublishPost(t *testing.T) {
	svc := newTestPostService(t)
	alice := mustCreateUser(t, svc, "alice")
	bob := mustCreateUser(t, svc, "bob")

	statusOf := func(t *testing.T, id uint) string {
		t.Helper()
		var p models.Post
		if err := svc.db.Unscoped().First(&p, id).Error; err != nil {
			t.Fatalf("读取文章 %d 失败: %v", id, err)
		}
		return p.Status
	}

	t.Run("作者发布草稿", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, alice.ID, "草稿", "内容")

		if err := svc.Publish(context.Background(), alice.ID, post.ID); err != nil {
			t.Fatalf("发布失败: %v", err)
		}
		if got := statusOf(t, post.ID); got != models.PostStatusPublished {
			t.Fatalf("status = %q, 期望 published", got)
		}
		// 发布后公开详情可见。
		if _, err := svc.Get(context.Background(), post.ID); err != nil {
			t.Fatalf("发布后公开查询失败: %v", err)
		}
	})

	t.Run("重复发布幂等", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, alice.ID, "幂等", "内容")
		if err := svc.Publish(context.Background(), alice.ID, post.ID); err != nil {
			t.Fatalf("第一次发布失败: %v", err)
		}
		if err := svc.Publish(context.Background(), alice.ID, post.ID); err != nil {
			t.Fatalf("第二次发布应幂等返回 nil, 得到 %v", err)
		}
		if got := statusOf(t, post.ID); got != models.PostStatusPublished {
			t.Fatalf("status = %q, 期望 published", got)
		}
	})

	t.Run("非作者发布草稿返回 404", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, alice.ID, "他人草稿", "内容")

		err := svc.Publish(context.Background(), bob.ID, post.ID)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
		}
		if got := statusOf(t, post.ID); got != models.PostStatusDraft {
			t.Fatalf("非作者发布不应改变状态: %q", got)
		}
	})

	t.Run("非作者发布已发布文章返回 403", func(t *testing.T) {
		post := mustCreatePost(t, svc, alice.ID, "他人已发布", "内容")

		err := svc.Publish(context.Background(), bob.ID, post.ID)
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("err = %v, 期望 ErrForbidden", err)
		}
		if got := statusOf(t, post.ID); got != models.PostStatusPublished {
			t.Fatalf("status 应保持 published: %q", got)
		}
	})

	t.Run("发布不存在的文章", func(t *testing.T) {
		err := svc.Publish(context.Background(), alice.ID, 999999)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
		}
	})

	t.Run("发布已软删除的文章", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, alice.ID, "已删除", "内容")
		if err := svc.db.Delete(&models.Post{ID: post.ID}).Error; err != nil {
			t.Fatalf("软删除失败: %v", err)
		}

		err := svc.Publish(context.Background(), alice.ID, post.ID)
		if !errors.Is(err, ErrPostNotFound) {
			t.Fatalf("err = %v, 期望 ErrPostNotFound", err)
		}
	})

	t.Run("context 已取消", func(t *testing.T) {
		post := mustCreateDraftPost(t, svc, alice.ID, "取消", "内容")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := svc.Publish(ctx, alice.ID, post.ID); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, 期望 context.Canceled", err)
		}
	})
}

func TestPublishPostConcurrent(t *testing.T) {
	svc := newTestPostService(t)
	user := mustCreateUser(t, svc, "alice")
	post := mustCreateDraftPost(t, svc, user.ID, "并发发布", "内容")

	const n = 20
	start := make(chan struct{})
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- svc.Publish(context.Background(), user.ID, post.ID)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("并发发布返回错误: %v", err)
		}
	}

	var got models.Post
	if err := svc.db.Unscoped().First(&got, post.ID).Error; err != nil {
		t.Fatalf("读取文章失败: %v", err)
	}
	if got.Status != models.PostStatusPublished {
		t.Fatalf("最终 status = %q, 期望 published", got.Status)
	}
}
