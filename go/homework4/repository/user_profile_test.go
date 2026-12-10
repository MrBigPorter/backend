package repository_test

// 本文件验收迭代 4 第 2 组新增的仓库方法：
// 资料读取、昵称、改密、头像绑定/解绑、评论审核队列、管理员改删文章。

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"gorm.io/gorm"
)

func mustReadUser(t *testing.T, conn *gorm.DB, id uint) models.User {
	t.Helper()

	var user models.User
	if err := conn.First(&user, "id = ?", id).Error; err != nil {
		t.Fatalf("读取用户 %d 失败: %v", id, err)
	}
	return user
}

func mustCreateAvatarFile(t *testing.T, conn *gorm.DB, userID uint) *models.File {
	t.Helper()

	return mustCreateFile(t, conn, userID,
		withFilePurpose(models.FilePurposeAvatar),
		withFileStatus(models.FileStatusReady))
}

func TestUserRepositoryFindProfileByID(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")

	t.Run("返回资料列并隐藏内部列", func(t *testing.T) {
		got, err := repo.FindProfileByID(context.Background(), alice.ID)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Username != "alice" || got.Nickname != "alice" {
			t.Fatalf("用户名/昵称不对: %+v", got)
		}
		if got.Email != "alice@example.com" {
			t.Fatalf("邮箱不对: %q", got.Email)
		}
		if got.Role != models.RoleUser {
			t.Fatalf("role = %q, 期望数据库默认值 %q", got.Role, models.RoleUser)
		}
		// 规格要求资料响应恰好八个字段；时间字段被漏选时 GORM 会留零值。
		if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
			t.Fatalf("created_at/updated_at 不应为零值: %+v", got)
		}
		// 这三列不在投影里，读出来必须是零值，证明没有被 select 出来。
		if got.Password != "" {
			t.Fatalf("password 不应被读取: %q", got.Password)
		}
		if got.TokenVersion != 0 {
			t.Fatalf("token_version 不应被读取: %d", got.TokenVersion)
		}
		if got.AvatarFileID != nil {
			t.Fatalf("avatar_file_id 不应被读取: %v", *got.AvatarFileID)
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		_, err := repo.FindProfileByID(context.Background(), 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

func TestUserRepositoryFindPasswordByID(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")

	got, err := repo.FindPasswordByID(context.Background(), alice.ID)
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if got.Password != "hash-alice" {
		t.Fatalf("password = %q", got.Password)
	}
	if got.Username != "" {
		t.Fatalf("username 不应被读取: %q", got.Username)
	}

	if _, err := repo.FindPasswordByID(context.Background(), 999999); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("不存在的用户应返回 ErrNotFound, got %v", err)
	}
}

func TestUserRepositoryUpdateNickname(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")

	n, err := repo.UpdateNickname(context.Background(), alice.ID, "爱丽丝")
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("影响行数 = %d, 期望 1", n)
	}

	user := mustReadUser(t, conn, alice.ID)
	if user.Nickname != "爱丽丝" {
		t.Fatalf("nickname = %q", user.Nickname)
	}
	// 只改一列：其他字段保持原样。
	if user.Username != "alice" || user.Password != "hash-alice" {
		t.Fatalf("只应更新昵称，实际行: %+v", user)
	}

	n, err = repo.UpdateNickname(context.Background(), 999999, "ghost")
	if err != nil {
		t.Fatalf("不存在的用户不应报数据库错误: %v", err)
	}
	if n != 0 {
		t.Fatalf("影响行数 = %d, 期望 0", n)
	}
}

func TestUserRepositoryChangePassword(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")
	ctx := context.Background()

	t.Run("旧哈希正确时成功并让 token 失效", func(t *testing.T) {
		n, err := repo.ChangePassword(ctx, alice.ID, "hash-alice", "new-hash")
		if err != nil {
			t.Fatalf("改密失败: %v", err)
		}
		if n != 1 {
			t.Fatalf("影响行数 = %d, 期望 1", n)
		}

		user := mustReadUser(t, conn, alice.ID)
		if user.Password != "new-hash" {
			t.Fatalf("password = %q", user.Password)
		}
		if user.TokenVersion != 1 {
			t.Fatalf("token_version = %d, 期望 1", user.TokenVersion)
		}
		if user.PasswordUpdatedAt == nil {
			t.Fatal("password_updated_at 应被写入")
		}
	})

	t.Run("旧哈希不对时不写任何列", func(t *testing.T) {
		n, err := repo.ChangePassword(ctx, alice.ID, "hash-alice", "another-hash")
		if err != nil {
			t.Fatalf("不应报数据库错误: %v", err)
		}
		if n != 0 {
			t.Fatalf("影响行数 = %d, 期望 0", n)
		}

		user := mustReadUser(t, conn, alice.ID)
		if user.Password != "new-hash" || user.TokenVersion != 1 {
			t.Fatalf("失败的条件更新不应改行: %+v", user)
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		n, err := repo.ChangePassword(ctx, 999999, "x", "y")
		if err != nil {
			t.Fatalf("不应报数据库错误: %v", err)
		}
		if n != 0 {
			t.Fatalf("影响行数 = %d, 期望 0", n)
		}
	})

	// 并发改密：旧哈希相同，只有一个请求能命中 password = oldHash。
	t.Run("并发只有一个成功", func(t *testing.T) {
		bob := createUser(t, conn, "bob")
		const goroutines = 8

		var success atomic.Int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < goroutines; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				// 新哈希控制在 varchar(60) 内，模拟真实的 bcrypt 长度。
				n, err := repo.ChangePassword(ctx, bob.ID, "hash-bob", fmt.Sprintf("new-hash-%d", i))
				if err != nil {
					t.Errorf("并发改密报错: %v", err)
					return
				}
				if n == 1 {
					success.Add(1)
				}
			}(i)
		}
		close(start)
		wg.Wait()

		if got := success.Load(); got != 1 {
			t.Fatalf("成功次数 = %d, 期望 1", got)
		}
		// 只成功了 1 次，所以版本只加 1。
		if user := mustReadUser(t, conn, bob.ID); user.TokenVersion != 1 {
			t.Fatalf("token_version = %d, 期望 1", user.TokenVersion)
		}
	})
}

func TestUserRepositoryBindAvatar(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")
	ctx := context.Background()

	first := mustCreateAvatarFile(t, conn, alice.ID)
	second := mustCreateAvatarFile(t, conn, alice.ID)

	t.Run("首次绑定", func(t *testing.T) {
		old, err := repo.BindAvatar(ctx, alice.ID, first.ID, "https://cdn.test/avatar/1")
		if err != nil {
			t.Fatalf("绑定失败: %v", err)
		}
		if old != nil {
			t.Fatalf("首次绑定不应有旧文件, got %v", *old)
		}

		user := mustReadUser(t, conn, alice.ID)
		if user.AvatarFileID == nil || *user.AvatarFileID != first.ID {
			t.Fatalf("avatar_file_id = %v", user.AvatarFileID)
		}
		if user.AvatarURL == nil || *user.AvatarURL != "https://cdn.test/avatar/1" {
			t.Fatalf("avatar_url = %v", user.AvatarURL)
		}
		if f := mustFindFile(t, conn, first.ID); f.AttachedAt == nil {
			t.Fatal("新文件应打上 attached_at")
		}
	})

	t.Run("换头像时旧文件被解绑", func(t *testing.T) {
		old, err := repo.BindAvatar(ctx, alice.ID, second.ID, "https://cdn.test/avatar/2")
		if err != nil {
			t.Fatalf("换头像失败: %v", err)
		}
		if old == nil || *old != first.ID {
			t.Fatalf("旧文件 ID = %v, 期望 %d", old, first.ID)
		}

		if f := mustFindFile(t, conn, second.ID); f.AttachedAt == nil {
			t.Fatal("新文件应打上 attached_at")
		}
		if f := mustFindFile(t, conn, first.ID); f.AttachedAt != nil {
			t.Fatal("旧文件应被清掉 attached_at")
		}
	})

	t.Run("重复绑定同一文件", func(t *testing.T) {
		old, err := repo.BindAvatar(ctx, alice.ID, second.ID, "https://cdn.test/avatar/2")
		if err != nil {
			t.Fatalf("重复绑定失败: %v", err)
		}
		if old == nil || *old != second.ID {
			t.Fatalf("旧文件 ID = %v, 期望 %d", old, second.ID)
		}
		if f := mustFindFile(t, conn, second.ID); f.AttachedAt == nil {
			t.Fatal("同一文件应保持 attached_at，而不是被自己清掉")
		}
	})

	t.Run("不合法的文件整体回滚", func(t *testing.T) {
		bobFile := mustCreateAvatarFile(t, conn, bob.ID) // 别人的头像文件
		attachment := mustCreateFile(t, conn, alice.ID,
			withFilePurpose(models.FilePurposeAttachment),
			withFileStatus(models.FileStatusReady)) // 用途不对
		pending := mustCreateFile(t, conn, alice.ID,
			withFilePurpose(models.FilePurposeAvatar)) // 还没 ready
		removed := mustCreateAvatarFile(t, conn, alice.ID)
		if err := conn.Delete(removed).Error; err != nil {
			t.Fatalf("软删除文件失败: %v", err)
		}

		before := mustReadUser(t, conn, alice.ID)

		for name, fileID := range map[string]uint{
			"别人的文件":  bobFile.ID,
			"用途不是头像": attachment.ID,
			"尚未就绪":   pending.ID,
			"已删除":    removed.ID,
		} {
			if _, err := repo.BindAvatar(ctx, alice.ID, fileID, "https://cdn.test/bad"); !errors.Is(err, repository.ErrNotFound) {
				t.Fatalf("%s: err = %v, 期望 ErrNotFound", name, err)
			}
		}

		after := mustReadUser(t, conn, alice.ID)
		if *after.AvatarFileID != *before.AvatarFileID || *after.AvatarURL != *before.AvatarURL {
			t.Fatalf("失败的绑定不应改用户: before=%+v after=%+v", before, after)
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		file := mustCreateAvatarFile(t, conn, bob.ID)
		if _, err := repo.BindAvatar(ctx, 999999, file.ID, "u"); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

// 并发换头像：最终只能有一个文件处于 attached 状态，且与 users 行一致。
func TestUserRepositoryBindAvatarConcurrent(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")
	files := []*models.File{
		mustCreateAvatarFile(t, conn, alice.ID),
		mustCreateAvatarFile(t, conn, alice.ID),
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, file := range files {
		wg.Add(1)
		go func(i int, fileID uint) {
			defer wg.Done()
			<-start
			if _, err := repo.BindAvatar(context.Background(), alice.ID, fileID, "u"); err != nil {
				t.Errorf("第 %d 个并发绑定失败: %v", i, err)
			}
		}(i, file.ID)
	}
	close(start)
	wg.Wait()

	user := mustReadUser(t, conn, alice.ID)
	if user.AvatarFileID == nil {
		t.Fatal("并发绑定后应有头像")
	}

	attached := 0
	for _, file := range files {
		f := mustFindFile(t, conn, file.ID)
		if f.AttachedAt != nil {
			attached++
			if f.ID != *user.AvatarFileID {
				t.Fatalf("attached 的文件 %d 与 users.avatar_file_id=%d 不一致", f.ID, *user.AvatarFileID)
			}
		}
	}
	if attached != 1 {
		t.Fatalf("attached 文件数 = %d, 期望 1", attached)
	}
}

// 绑定与文件删除同时到达：只允许两种结局，且都不能留下「文件已删、用户还挂着它」。
//   - 绑定先赢：删除返回 ErrFileInUse（handler 映射 409），文件仍是用户头像；
//   - 删除先赢：绑定返回 ErrNotFound，文件已软删，用户不再指向它。
//
// 不要求两种结局都出现：goroutine 调度可能一边倒，这里只逐轮校验不变量。
func TestUserRepositoryBindAvatarVsDelete(t *testing.T) {
	repo, conn := newTestEnv(t)
	files := repository.NewFileRepository(conn)
	alice := createUser(t, conn, "alice")
	ctx := context.Background()

	const rounds = 50
	boundWins, deleteWins := 0, 0
	for i := 0; i < rounds; i++ {
		file := mustCreateAvatarFile(t, conn, alice.ID)

		var (
			bindErr error
			delErr  error
			wg      sync.WaitGroup
		)
		// 两路各有一个起跑信号：偶数轮同时放行（删除通常先赢），
		// 奇数轮让绑定先跑 2ms（确保至少覆盖一次「绑定先赢 → 删除 ErrFileInUse」）。
		bindStart := make(chan struct{})
		deleteStart := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-bindStart
			_, bindErr = repo.BindAvatar(ctx, alice.ID, file.ID, "u")
		}()
		go func() {
			defer wg.Done()
			<-deleteStart
			delErr = files.DeleteFile(ctx, file.ID, alice.ID)
		}()
		close(bindStart)
		if i%2 == 1 {
			time.Sleep(2 * time.Millisecond)
		}
		close(deleteStart)
		wg.Wait()

		stored := mustFindFile(t, conn, file.ID)
		user := mustReadUser(t, conn, alice.ID)

		switch {
		case bindErr == nil:
			// 绑定先提交：attached_at 已写入，删除必须被挡下。
			if !errors.Is(delErr, repository.ErrFileInUse) {
				t.Fatalf("第 %d 轮：绑定成功但删除 err = %v，期望 ErrFileInUse", i, delErr)
			}
			if stored.DeletedAt.Valid || stored.AttachedAt == nil {
				t.Fatalf("第 %d 轮：绑定成功后文件状态不对: deleted=%v attached=%v",
					i, stored.DeletedAt.Valid, stored.AttachedAt)
			}
			if user.AvatarFileID == nil || *user.AvatarFileID != file.ID {
				t.Fatalf("第 %d 轮：users.avatar_file_id = %v，期望 %d", i, user.AvatarFileID, file.ID)
			}
			boundWins++
		case errors.Is(bindErr, repository.ErrNotFound):
			// 删除先提交：绑定看不到未删除的文件，必须失败且不留下指针。
			if delErr != nil {
				t.Fatalf("第 %d 轮：删除先赢时删除 err = %v，期望 nil", i, delErr)
			}
			if !stored.DeletedAt.Valid {
				t.Fatalf("第 %d 轮：删除先赢但文件未被软删", i)
			}
			if user.AvatarFileID != nil && *user.AvatarFileID == file.ID {
				t.Fatalf("第 %d 轮：文件已删但用户仍指向它", i)
			}
			deleteWins++
		default:
			t.Fatalf("第 %d 轮：绑定返回意外错误 %v（删除 err = %v）", i, bindErr, delErr)
		}
	}

	t.Logf("50 轮中绑定先赢 %d 轮，删除先赢 %d 轮", boundWins, deleteWins)
}

func TestUserRepositoryClearAvatar(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")
	ctx := context.Background()
	file := mustCreateAvatarFile(t, conn, alice.ID)

	if _, err := repo.BindAvatar(ctx, alice.ID, file.ID, "https://cdn.test/a"); err != nil {
		t.Fatalf("准备头像失败: %v", err)
	}

	t.Run("解绑", func(t *testing.T) {
		old, err := repo.ClearAvatar(ctx, alice.ID)
		if err != nil {
			t.Fatalf("解绑失败: %v", err)
		}
		if old == nil || *old != file.ID {
			t.Fatalf("old = %v, 期望 %d", old, file.ID)
		}

		user := mustReadUser(t, conn, alice.ID)
		if user.AvatarFileID != nil || user.AvatarURL != nil {
			t.Fatalf("头像列应被清空: %+v", user)
		}
		if f := mustFindFile(t, conn, file.ID); f.AttachedAt != nil {
			t.Fatal("文件应被清掉 attached_at")
		}
	})

	t.Run("没有头像时幂等", func(t *testing.T) {
		old, err := repo.ClearAvatar(ctx, alice.ID)
		if err != nil {
			t.Fatalf("二次解绑不应报错: %v", err)
		}
		if old != nil {
			t.Fatalf("old = %v, 期望 nil", *old)
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		if _, err := repo.ClearAvatar(ctx, 999999); !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

func TestCommentRepositoryListByStatus(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	alice := createUser(t, conn, "alice")
	livePost := createPost(t, conn, alice.ID, "活文章")
	deadPost := createPost(t, conn, alice.ID, "已删文章")
	softDeletePost(t, conn, deadPost)

	pending1 := createComment(t, conn, alice.ID, livePost.ID, "待审一", models.CommentStatusPending)
	pending2 := createComment(t, conn, alice.ID, livePost.ID, "待审二", models.CommentStatusPending)
	createComment(t, conn, alice.ID, livePost.ID, "已通过", models.CommentStatusApproved)
	createComment(t, conn, alice.ID, deadPost.ID, "死文章下的待审", models.CommentStatusPending)
	deleted := createComment(t, conn, alice.ID, livePost.ID, "已删除", models.CommentStatusPending)
	if err := conn.Delete(&models.Comment{}, deleted.ID).Error; err != nil {
		t.Fatalf("软删除评论失败: %v", err)
	}

	t.Run("只返回指定状态且排除死文章和已删评论", func(t *testing.T) {
		comments, total, err := repo.ListByStatus(context.Background(), models.CommentStatusPending, 10, 0)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 2 {
			t.Fatalf("total = %d, 期望 2", total)
		}
		if len(comments) != 2 {
			t.Fatalf("本页 %d 条, 期望 2", len(comments))
		}
		if comments[0].ID != pending1.ID || comments[1].ID != pending2.ID {
			t.Fatalf("顺序应为先提交的在前: %d, %d", comments[0].ID, comments[1].ID)
		}
		if comments[0].User.Nickname != "alice" {
			t.Fatalf("作者投影应带昵称: %+v", comments[0].User)
		}
	})

	t.Run("分页", func(t *testing.T) {
		comments, total, err := repo.ListByStatus(context.Background(), models.CommentStatusPending, 1, 1)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 2 {
			t.Fatalf("total = %d, 期望 2", total)
		}
		if len(comments) != 1 || comments[0].ID != pending2.ID {
			t.Fatalf("第二页应为 %d, got %+v", pending2.ID, comments)
		}
	})

	t.Run("没有记录返回空切片", func(t *testing.T) {
		comments, total, err := repo.ListByStatus(context.Background(), models.CommentStatusRejected, 10, 0)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if total != 0 || comments == nil || len(comments) != 0 {
			t.Fatalf("total=%d comments=%v, 期望空切片", total, comments)
		}
	})
}

func TestCommentRepositoryReview(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewCommentRepository(conn)
	alice := createUser(t, conn, "alice")
	post := createPost(t, conn, alice.ID, "文章")
	ctx := context.Background()

	t.Run("pending 通过", func(t *testing.T) {
		comment := createComment(t, conn, alice.ID, post.ID, "待审", models.CommentStatusPending)

		n, err := repo.Review(ctx, comment.ID, models.CommentStatusPending, models.CommentStatusApproved)
		if err != nil {
			t.Fatalf("审核失败: %v", err)
		}
		if n != 1 {
			t.Fatalf("影响行数 = %d, 期望 1", n)
		}

		var got models.Comment
		if err := conn.First(&got, comment.ID).Error; err != nil {
			t.Fatalf("读取失败: %v", err)
		}
		if got.Status != models.CommentStatusApproved {
			t.Fatalf("status = %q", got.Status)
		}

		// 第二个管理员再点一次：状态已不是 pending，命中 0 行。
		n, err = repo.Review(ctx, comment.ID, models.CommentStatusPending, models.CommentStatusRejected)
		if err != nil {
			t.Fatalf("重复审核不应报数据库错误: %v", err)
		}
		if n != 0 {
			t.Fatalf("重复审核影响行数 = %d, 期望 0", n)
		}
	})

	t.Run("文章已删除时不能审核", func(t *testing.T) {
		deadPost := createPost(t, conn, alice.ID, "将删文章")
		comment := createComment(t, conn, alice.ID, deadPost.ID, "待审", models.CommentStatusPending)
		softDeletePost(t, conn, deadPost)

		n, err := repo.Review(ctx, comment.ID, models.CommentStatusPending, models.CommentStatusApproved)
		if err != nil {
			t.Fatalf("不应报数据库错误: %v", err)
		}
		if n != 0 {
			t.Fatalf("影响行数 = %d, 期望 0", n)
		}
	})

	t.Run("评论已删除时不能审核", func(t *testing.T) {
		comment := createComment(t, conn, alice.ID, post.ID, "将删评论", models.CommentStatusPending)
		if err := conn.Delete(&models.Comment{}, comment.ID).Error; err != nil {
			t.Fatalf("软删除失败: %v", err)
		}

		n, err := repo.Review(ctx, comment.ID, models.CommentStatusPending, models.CommentStatusApproved)
		if err != nil {
			t.Fatalf("不应报数据库错误: %v", err)
		}
		if n != 0 {
			t.Fatalf("影响行数 = %d, 期望 0", n)
		}
	})
}

func TestPostRepositoryAdminOps(t *testing.T) {
	_, conn := newTestEnv(t)
	repo := repository.NewPostRepository(conn)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")
	ctx := context.Background()

	t.Run("管理员可更新他人文章", func(t *testing.T) {
		post := createPost(t, conn, alice.ID, "原标题")

		n, err := repo.UpdateFieldsAsAdmin(ctx, post.ID, map[string]any{"title": "管理员改过"})
		if err != nil {
			t.Fatalf("更新失败: %v", err)
		}
		if n != 1 {
			t.Fatalf("影响行数 = %d, 期望 1", n)
		}

		var got models.Post
		if err := conn.First(&got, post.ID).Error; err != nil {
			t.Fatalf("读取失败: %v", err)
		}
		if got.Title != "管理员改过" || got.UserID != alice.ID {
			t.Fatalf("字段不对: %+v", got)
		}
	})

	t.Run("管理员可删除他人文章且重复删除返回 0", func(t *testing.T) {
		post := createPost(t, conn, bob.ID, "bob 的文章")

		n, err := repo.DeleteAsAdmin(ctx, post.ID)
		if err != nil {
			t.Fatalf("删除失败: %v", err)
		}
		if n != 1 {
			t.Fatalf("影响行数 = %d, 期望 1", n)
		}

		n, err = repo.DeleteAsAdmin(ctx, post.ID)
		if err != nil {
			t.Fatalf("重复删除不应报错: %v", err)
		}
		if n != 0 {
			t.Fatalf("重复删除影响行数 = %d, 期望 0", n)
		}
	})

	t.Run("已删除文章不能再更新", func(t *testing.T) {
		post := createPost(t, conn, bob.ID, "待删文章")
		softDeletePost(t, conn, post)

		n, err := repo.UpdateFieldsAsAdmin(ctx, post.ID, map[string]any{"title": "不该生效"})
		if err != nil {
			t.Fatalf("不应报数据库错误: %v", err)
		}
		if n != 0 {
			t.Fatalf("影响行数 = %d, 期望 0", n)
		}
	})

	t.Run("文章不存在", func(t *testing.T) {
		if n, err := repo.DeleteAsAdmin(ctx, 999999); err != nil || n != 0 {
			t.Fatalf("n=%d err=%v, 期望 0/nil", n, err)
		}
	})
}

func strPtr(s string) *string { return &s }

func TestUserRepositoryUpdateProfile(t *testing.T) {
	repo, conn := newTestEnv(t)
	alice := createUser(t, conn, "alice")
	bob := createUser(t, conn, "bob")
	ctx := context.Background()

	first := mustCreateAvatarFile(t, conn, alice.ID)
	second := mustCreateAvatarFile(t, conn, alice.ID)

	t.Run("只改昵称", func(t *testing.T) {
		old, err := repo.UpdateProfile(ctx, alice.ID, nil, strPtr("Alice"), "")
		if err != nil {
			t.Fatalf("改昵称失败: %v", err)
		}
		if old != nil {
			t.Fatalf("没换头像时 oldFileID 应为 nil, got %v", *old)
		}
		if user := mustReadUser(t, conn, alice.ID); user.Nickname != "Alice" || user.AvatarFileID != nil {
			t.Fatalf("只改昵称影响了其他字段: %+v", user)
		}
	})

	t.Run("只换头像", func(t *testing.T) {
		fileID := first.ID
		old, err := repo.UpdateProfile(ctx, alice.ID, &fileID, nil, "https://cdn.test/avatar/1")
		if err != nil {
			t.Fatalf("换头像失败: %v", err)
		}
		if old != nil {
			t.Fatalf("首次绑定不应有旧文件, got %v", *old)
		}
		user := mustReadUser(t, conn, alice.ID)
		if user.AvatarFileID == nil || *user.AvatarFileID != first.ID {
			t.Fatalf("avatar_file_id = %v", user.AvatarFileID)
		}
		if user.AvatarURL == nil || *user.AvatarURL != "https://cdn.test/avatar/1" {
			t.Fatalf("avatar_url = %v", user.AvatarURL)
		}
		if user.Nickname != "Alice" {
			t.Fatalf("只换头像时 nickname 被改成 %q", user.Nickname)
		}
		if f := mustFindFile(t, conn, first.ID); f.AttachedAt == nil {
			t.Fatal("新文件应打上 attached_at")
		}
	})

	t.Run("昵称和头像一起改", func(t *testing.T) {
		fileID := second.ID
		old, err := repo.UpdateProfile(ctx, alice.ID, &fileID, strPtr("Alice2"), "https://cdn.test/avatar/2")
		if err != nil {
			t.Fatalf("同时更新失败: %v", err)
		}
		if old == nil || *old != first.ID {
			t.Fatalf("旧文件 ID = %v, 期望 %d", old, first.ID)
		}
		user := mustReadUser(t, conn, alice.ID)
		if user.Nickname != "Alice2" || user.AvatarFileID == nil || *user.AvatarFileID != second.ID {
			t.Fatalf("同时更新未全部生效: %+v", user)
		}
		if f := mustFindFile(t, conn, first.ID); f.AttachedAt != nil {
			t.Fatal("旧文件应被清掉 attached_at")
		}
		if f := mustFindFile(t, conn, second.ID); f.AttachedAt == nil {
			t.Fatal("新文件应打上 attached_at")
		}
	})

	t.Run("文件非法时昵称一起回滚", func(t *testing.T) {
		others := mustCreateAvatarFile(t, conn, bob.ID)
		fileID := others.ID
		_, err := repo.UpdateProfile(ctx, alice.ID, &fileID, strPtr("hacked"), "https://cdn.test/hacked")
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
		user := mustReadUser(t, conn, alice.ID)
		if user.Nickname != "Alice2" {
			t.Fatalf("回滚失败，nickname = %q", user.Nickname)
		}
		if user.AvatarFileID == nil || *user.AvatarFileID != second.ID {
			t.Fatalf("回滚失败，avatar_file_id = %v", user.AvatarFileID)
		}
		if f := mustFindFile(t, conn, others.ID); f.AttachedAt != nil {
			t.Fatal("非法文件不应被打上 attached_at")
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		fileID := first.ID
		_, err := repo.UpdateProfile(ctx, 999999, &fileID, strPtr("x"), "https://cdn.test/x")
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}
