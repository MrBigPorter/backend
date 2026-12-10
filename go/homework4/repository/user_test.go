package repository_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"sync"
	"testing"

	"blog/db"
	"blog/migrations"
	"blog/models"
	"blog/repository"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// repository 测试使用独立 schema，避免和 service/handlers 包并行跑时互相 TRUNCATE。
const testSchema = "repository_test"

// 测试连接池上限：并发用例（50 轮）够用，又不会和其他包同时跑时耗尽 max_connections。
const (
	testPoolMaxOpen = 16
	testPoolMaxIdle = 4
)

// newTestEnv 建独立 schema、跑正式迁移，返回仓库和底层连接。
// 连接给测试造数据、查最终状态用。
func newTestEnv(t *testing.T) (repository.UserRepository, *gorm.DB) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过 repository 测试")
	}

	// 1. 先用默认 schema 建出独立 schema。
	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if err := admin.Exec("DROP SCHEMA IF EXISTS " + testSchema + " CASCADE").Error; err != nil {
		t.Fatalf("清理测试 schema 失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + testSchema).Error; err != nil {
		t.Fatalf("创建测试 schema 失败: %v", err)
	}
	if sqlDB, err := admin.DB(); err == nil {
		sqlDB.Close()
	}

	// 2. 把 search_path 指到独立 schema，迁移和查询都只影响这里。
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", testSchema)
	u.RawQuery = q.Encode()

	if err := migrations.Up(u.String()); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}

	conn, err := db.New(u.String(), db.WithPool(db.PoolConfig{
		MaxOpenConns: testPoolMaxOpen,
		MaxIdleConns: testPoolMaxIdle,
	}))
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}
	if err := conn.Exec("TRUNCATE TABLE comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清空测试表失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("TRUNCATE TABLE comments, posts, users RESTART IDENTITY CASCADE")
		// 每个用例都会新建连接池；不关的话，整包几十个用例会把
		// Postgres 的 max_connections（默认 100）耗尽，并行跑其他包时连不上。
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	})

	return repository.NewUserRepository(conn), conn
}

func createUser(t *testing.T, conn *gorm.DB, username string) *models.User {
	t.Helper()

	user := models.User{
		Username: username,
		Nickname: username,
		Email:    username + "@example.com",
		Password: "hash-" + username,
	}
	if err := conn.Create(&user).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	return &user
}

func TestUserRepositoryFindByAccount(t *testing.T) {
	repo, conn := newTestEnv(t)
	user := createUser(t, conn, "alice")

	t.Run("用户名登录", func(t *testing.T) {
		got, err := repo.FindByAccount(context.Background(), "alice")
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.ID != user.ID {
			t.Fatalf("id = %d, 期望 %d", got.ID, user.ID)
		}
		// 登录必须拿到密码哈希，否则 bcrypt 无法比对。
		if got.Password != "hash-alice" {
			t.Fatalf("password = %q, 期望 hash-alice", got.Password)
		}
		// 登录响应的 DTO 还需要 email 和 created_at，整行查询必须带回来。
		if got.Email != "alice@example.com" {
			t.Fatalf("email = %q", got.Email)
		}
		if got.CreatedAt.IsZero() {
			t.Fatal("created_at 没有被读出来")
		}
	})

	t.Run("邮箱登录", func(t *testing.T) {
		got, err := repo.FindByAccount(context.Background(), "alice@example.com")
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.ID != user.ID {
			t.Fatalf("id = %d, 期望 %d", got.ID, user.ID)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindByAccount(context.Background(), "nobody")
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("SQL 注入不生效", func(t *testing.T) {
		// 参数化查询会把整串当普通字符串，不会变成 OR 1=1。
		_, err := repo.FindByAccount(context.Background(), "alice' OR 1=1 --")
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("context 已取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		got, err := repo.FindByAccount(ctx, "alice")
		if got != nil {
			t.Fatalf("取消后不应返回数据: %+v", got)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, 期望 context.Canceled", err)
		}
	})
}

func TestUserRepositoryFindByUsernameOrEmail(t *testing.T) {
	repo, conn := newTestEnv(t)
	createUser(t, conn, "alice")

	t.Run("命中时只读公开列", func(t *testing.T) {
		got, err := repo.FindByUsernameOrEmail(context.Background(), "alice", "alice@example.com")
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if got.Username != "alice" || got.Email != "alice@example.com" {
			t.Fatalf("返回字段不对: %+v", got)
		}
		// 注册查重不需要密码，Select 没查 password 列。
		if got.Password != "" {
			t.Fatalf("查重不应读取密码: %q", got.Password)
		}
	})

	t.Run("不存在", func(t *testing.T) {
		_, err := repo.FindByUsernameOrEmail(context.Background(), "bob", "bob@example.com")
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("SQL 注入不生效", func(t *testing.T) {
		_, err := repo.FindByUsernameOrEmail(context.Background(), "' OR 1=1 --", "x@example.com")
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})
}

func TestUserRepositoryCreate(t *testing.T) {
	repo, conn := newTestEnv(t)
	createUser(t, conn, "alice") // 给“唯一冲突”子测试准备已存在的用户名

	t.Run("成功回填 ID", func(t *testing.T) {
		user := &models.User{
			Username: "bob",
			Nickname: "bob",
			Email:    "bob@example.com",
			Password: "hash",
		}
		if err := repo.Create(context.Background(), user); err != nil {
			t.Fatalf("创建失败: %v", err)
		}
		if user.ID == 0 {
			t.Fatal("ID 没有被回填")
		}

		var count int64
		if err := conn.Model(&models.User{}).Where("id = ?", user.ID).Count(&count).Error; err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		if count != 1 {
			t.Fatalf("数据库里应有一条记录，实际 %d", count)
		}
	})

	t.Run("唯一冲突原样返回", func(t *testing.T) {
		dup := &models.User{
			Username: "alice",
			Nickname: "alice",
			Email:    "other@example.com",
			Password: "hash",
		}
		err := repo.Create(context.Background(), dup)
		if err == nil {
			t.Fatal("重复用户名应该失败")
		}
		// repository 不翻译 23505，留给 service 按约束名映射业务错误。
		if errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("唯一冲突不应变成 ErrNotFound: %v", err)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
			t.Fatalf("err = %v, 期望 PostgreSQL 23505", err)
		}
	})

	t.Run("context 已取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		user := &models.User{
			Username: "bob",
			Nickname: "bob",
			Email:    "bob@example.com",
			Password: "hash",
		}
		if err := repo.Create(ctx, user); err == nil {
			t.Fatal("取消的 context 不应写入成功")
		}
	})
}

func TestUserRepositoryIncrementTokenVersion(t *testing.T) {
	repo, conn := newTestEnv(t)
	user := createUser(t, conn, "alice")

	t.Run("连续自增", func(t *testing.T) {
		for want := uint(1); want <= 3; want++ {
			got, err := repo.IncrementTokenVersion(context.Background(), user.ID)
			if err != nil {
				t.Fatalf("第 %d 次自增失败: %v", want, err)
			}
			if got != want {
				t.Fatalf("第 %d 次返回 %d", want, got)
			}
		}
	})

	t.Run("用户不存在", func(t *testing.T) {
		_, err := repo.IncrementTokenVersion(context.Background(), 999999)
		if !errors.Is(err, repository.ErrNotFound) {
			t.Fatalf("err = %v, 期望 ErrNotFound", err)
		}
	})

	t.Run("context 已取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		got, err := repo.IncrementTokenVersion(ctx, user.ID)
		if err == nil {
			t.Fatal("取消的 context 不应执行更新")
		}
		if got != 0 {
			t.Fatalf("失败时版本号 = %d, 期望 0", got)
		}
	})
}

// TestUserRepositoryDatabaseUnavailable 模拟依赖故障：
// 连接池被关掉后，repository 应把错误返回，而不是 panic 或返回空数据。
func TestUserRepositoryDatabaseUnavailable(t *testing.T) {
	repo, conn := newTestEnv(t)

	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取连接池失败: %v", err)
	}
	sqlDB.Close()

	got, err := repo.FindByAccount(context.Background(), "alice")
	if err == nil {
		t.Fatal("连接池已关闭，查询应该失败")
	}
	if got != nil {
		t.Fatalf("失败时不应返回数据: %+v", got)
	}
}

func TestUserRepositoryIncrementTokenVersionConcurrent(t *testing.T) {
	repo, conn := newTestEnv(t)
	user := createUser(t, conn, "alice")

	const workers = 20

	var wg sync.WaitGroup
	errs := make(chan error, workers)
	versions := make(chan uint, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := repo.IncrementTokenVersion(context.Background(), user.ID)
			if err != nil {
				errs <- err
				return
			}
			versions <- v
		}()
	}
	wg.Wait()
	close(errs)
	close(versions)

	for err := range errs {
		t.Fatalf("并发自增失败: %v", err)
	}

	// 20 次自增应该拿到 20 个不同版本，不能有两次返回同一个数。
	seen := map[uint]bool{}
	for v := range versions {
		seen[v] = true
	}
	if len(seen) != workers {
		t.Fatalf("版本号不唯一: %v", seen)
	}

	var final uint
	if err := conn.Model(&models.User{}).Select("token_version").Where("id = ?", user.ID).Scan(&final).Error; err != nil {
		t.Fatalf("查询最终版本失败: %v", err)
	}
	if final != workers {
		t.Fatalf("最终 token_version = %d, 期望 %d", final, workers)
	}
}
