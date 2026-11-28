package service

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"blog/db"
	"blog/models"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

// newTestAuthService 连接 blog_test、迁移、清空数据，返回可用的 AuthService。
// 没有设置 TEST_DATABASE_URL 时跳过测试。
func newTestAuthService(t *testing.T) *AuthService {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	conn, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if err := conn.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	// posts 表有外键指向 users，用 CASCADE 一起清
	if err := conn.Exec("TRUNCATE TABLE users RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理测试数据失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("TRUNCATE TABLE users RESTART IDENTITY CASCADE")
	})

	return NewAuthService(conn, "test-secret")
}

func TestRegisterSuccess(t *testing.T) {
	svc := newTestAuthService(t)

	// 输入故意带空格和大写，验证归一化
	user, err := svc.Register(" Porter ", " Porter@Example.com ", "123456")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	if user.ID == 0 {
		t.Fatal("用户 ID 没有被数据库回填")
	}
	if user.Username != "porter" || user.Email != "porter@example.com" {
		t.Fatalf("归一化不对: username=%q email=%q", user.Username, user.Email)
	}
	if user.Password == "123456" {
		t.Fatal("密码是明文入库")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte("123456")); err != nil {
		t.Fatalf("库里的密码不是 123456 的 bcrypt 哈希: %v", err)
	}
}

// 用户名重复：先占住 porter，再用同样用户名、不同邮箱注册
func TestRegisterDuplicateUsername(t *testing.T) {
	svc := newTestAuthService(t)

	if _, err := svc.Register("porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register("porter", "b@example.com", "123456")
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("err = %v, 期望 ErrUsernameTaken", err)
	}
}

// 邮箱重复：用户名不同，但邮箱已被占用
func TestRegisterDuplicateEmail(t *testing.T) {
	svc := newTestAuthService(t)

	if _, err := svc.Register("porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register("porter2", "a@example.com", "123456")
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("err = %v, 期望 ErrEmailTaken", err)
	}
}

// 大小写变体：归一化后应视为同一个用户名
func TestRegisterCaseInsensitive(t *testing.T) {
	svc := newTestAuthService(t)

	if _, err := svc.Register("Porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register("porter", "b@example.com", "123456")
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("err = %v, 期望 ErrUsernameTaken", err)
	}
}

// 首尾空格：trim 后与已注册的 porter 冲突
func TestRegisterTrimmedVariant(t *testing.T) {
	svc := newTestAuthService(t)

	if _, err := svc.Register("porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register(" porter ", "b@example.com", "123456")
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("err = %v, 期望 ErrUsernameTaken", err)
	}
}

// 非法输入：不应写库，统一返回 ErrInvalidInput
func TestRegisterInvalidInput(t *testing.T) {
	svc := newTestAuthService(t)

	tests := []struct {
		name     string
		username string
		email    string
		password string
	}{
		{name: "用户名太短", username: "ab", email: "porter@example.com", password: "123456"},
		{name: "用户名含中文", username: "用户abc", email: "porter@example.com", password: "123456"},
		{name: "邮箱没有@", username: "porter", email: "porter.example.com", password: "123456"},
		{name: "邮箱域名没有点", username: "porter", email: "porter@example", password: "123456"},
		{name: "密码太短", username: "porter", email: "porter@example.com", password: "12345"},
		{name: "密码太长", username: "porter", email: "porter@example.com", password: strings.Repeat("a", 73)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := svc.Register(tt.username, tt.email, tt.password)
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, 期望 ErrInvalidInput", err)
			}

			// spec：校验失败不得写入数据库
			var count int64
			if err := svc.db.Model(&models.User{}).Count(&count).Error; err != nil {
				t.Fatalf("统计用户数失败: %v", err)
			}
			if count != 0 {
				t.Fatalf("校验失败却写入了 %d 条记录", count)
			}
		})
	}
}

// 并发同名：两个请求同时插入，唯一索引保证只有一个成功
func TestRegisterConcurrent(t *testing.T) {
	svc := newTestAuthService(t)

	start := make(chan struct{}) // 让两个 goroutine 尽量同时开始
	errs := make(chan error, 2)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			// 邮箱不同，确保冲突只可能来自 username
			_, err := svc.Register("porter", fmt.Sprintf("porter%d@example.com", i), "123456")
			errs <- err
		}(i)
	}

	close(start)
	wg.Wait()
	close(errs)

	var success, taken int
	for err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrUsernameTaken):
			taken++
		default:
			t.Fatalf("意外错误: %v", err)
		}
	}

	if success != 1 || taken != 1 {
		t.Fatalf("success=%d taken=%d, 期望各 1", success, taken)
	}

	// spec：并发注册同一 username，数据库中只有一条记录
	var count int64
	if err := svc.db.Model(&models.User{}).Where("username = ?", "porter").Count(&count).Error; err != nil {
		t.Fatalf("统计用户数失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("库中 porter 记录数 = %d, 期望 1", count)
	}
}

// 查库失败（不是"记录不存在"）时必须返回错误，不能当成"可以注册"。
func TestRegisterQueryError(t *testing.T) {
	svc := newTestAuthService(t)

	// 关掉底层连接池，模拟数据库不可用。
	sqlDB, err := svc.db.DB()
	if err != nil {
		t.Fatalf("获取底层 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试连接失败: %v", err)
	}

	user, err := svc.Register("tester", "tester@example.com", "123456")

	if err == nil {
		t.Fatal("数据库不可用却返回成功")
	}
	if errors.Is(err, ErrUsernameTaken) || errors.Is(err, ErrEmailTaken) {
		t.Fatalf("查询错误被误判成重复注册: %v", err)
	}
	if user != nil {
		t.Fatalf("出错时不应返回用户，实际: %+v", user)
	}
}

// 唯一约束映射：约束名 → 业务错误；未知冲突原样返回。
func TestMapUniqueViolation(t *testing.T) {
	conflict := func(constraint string) error {
		return &pgconn.PgError{Code: "23505", ConstraintName: constraint}
	}

	tests := []struct {
		name string
		err  error
		want error // nil 表示不映射，应原样返回
	}{
		{"用户名约束", conflict("idx_users_username"), ErrUsernameTaken},
		{"邮箱约束", conflict("idx_users_email"), ErrEmailTaken},
		{"未知约束", conflict("idx_posts_slug"), nil},
		{"非 23505", &pgconn.PgError{Code: "23503", ConstraintName: "idx_users_email"}, nil},
		{"普通错误", errors.New("connection refused"), nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mapUniqueViolation(tt.err)

			if tt.want != nil {
				if !errors.Is(got, tt.want) {
					t.Fatalf("got = %v, 期望 %v", got, tt.want)
				}
				return
			}
			// 不映射时必须是同一个 error，不能被吞掉或替换。
			if got != tt.err {
				t.Fatalf("got = %v, 期望原样返回 %v", got, tt.err)
			}
		})
	}
}
