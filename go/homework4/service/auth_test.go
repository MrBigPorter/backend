package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"blog/db"
	"blog/migrations"
	"blog/models"
	"blog/pkg/cache"
	"blog/pkg/storage"
	"blog/repository"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// 测试连接池上限：并发用例（50 轮）够用，又不会和其他包同时跑时耗尽 max_connections。
const (
	testPoolMaxOpen = 16
	testPoolMaxIdle = 4
)

// authTestEnv 把 service 和底层连接放在一起。
// 测试既可以通过嵌入的 *AuthService 调业务方法，也可以用 db 直接造数据、查状态。
type authTestEnv struct {
	*AuthService
	// userSvc 是迭代 4 第 4 组的用户资料/头像服务，与 AuthService 共用连接。
	userSvc *UserService
	db      *gorm.DB
}

// newTestAuthService 连接 blog_test、迁移、清空数据，返回可用的测试环境。
// 没有设置 TEST_DATABASE_URL 时跳过测试。
func newTestAuthService(t *testing.T) *authTestEnv {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	// 限制连接池：并发用例（如 50 轮改密）最多开 testPoolMaxOpen 条连接，
	// 避免和其他包的测试同时跑时耗尽 Postgres 的 max_connections。
	conn, err := db.New(dsn, db.WithPool(db.PoolConfig{
		MaxOpenConns: testPoolMaxOpen,
		MaxIdleConns: testPoolMaxIdle,
	}))
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if err := migrations.Up(dsn); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	// 文件/文章/评论表都有外键指向 users，用 CASCADE 一起清
	if err := conn.Exec("TRUNCATE TABLE outbox, files, comments, posts, users RESTART IDENTITY CASCADE").Error; err != nil {
		t.Fatalf("清理测试数据失败: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec("TRUNCATE TABLE outbox, files, comments, posts, users RESTART IDENTITY CASCADE")
		// 每个用例都会新建连接池；不关的话，整包几十个用例会和
		// 并行运行的 handlers/repository 一起耗尽 Postgres 的 max_connections。
		if sqlDB, err := conn.DB(); err == nil {
			sqlDB.Close()
		}
	})

	userRepo := repository.NewUserRepository(conn)

	return &authTestEnv{
		AuthService: NewAuthService(userRepo, "test-secret", repository.NewVerificationRepository(conn), cache.Noop{}),
		userSvc:     NewUserService(userRepo, repository.NewFileRepository(conn), storage.Disabled{}, testAvatarBucket, testAvatarBaseURL),
		db:          conn,
	}
}

// markEmailVerified 模拟用户点完验证邮件里的链接，把账号置为已验证。
// 迭代 4.5b 组 4 加了登录门禁后，凡是要登录的用例都得先调它。
func markEmailVerified(t *testing.T, env *authTestEnv, userID uint) {
	t.Helper()

	err := env.db.Model(&models.User{}).
		Where("id = ?", userID).
		Update("email_verified_at", gorm.Expr("now()")).Error
	if err != nil {
		t.Fatalf("标记邮箱已验证失败: %v", err)
	}
}

func TestRegisterSuccess(t *testing.T) {
	svc := newTestAuthService(t)

	// 输入故意带空格和大写，验证归一化
	user, err := svc.Register(context.Background(), " Porter ", " Porter@Example.com ", "123456")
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

	if _, err := svc.Register(context.Background(), "porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register(context.Background(), "porter", "b@example.com", "123456")
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("err = %v, 期望 ErrUsernameTaken", err)
	}
}

// 邮箱重复：用户名不同，但邮箱已被占用
func TestRegisterDuplicateEmail(t *testing.T) {
	svc := newTestAuthService(t)

	if _, err := svc.Register(context.Background(), "porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register(context.Background(), "porter2", "a@example.com", "123456")
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("err = %v, 期望 ErrEmailTaken", err)
	}
}

// 大小写变体：归一化后应视为同一个用户名
func TestRegisterCaseInsensitive(t *testing.T) {
	svc := newTestAuthService(t)

	if _, err := svc.Register(context.Background(), "Porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register(context.Background(), "porter", "b@example.com", "123456")
	if !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("err = %v, 期望 ErrUsernameTaken", err)
	}
}

// 首尾空格：trim 后与已注册的 porter 冲突
func TestRegisterTrimmedVariant(t *testing.T) {
	svc := newTestAuthService(t)

	if _, err := svc.Register(context.Background(), "porter", "a@example.com", "123456"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}

	_, err := svc.Register(context.Background(), " porter ", "b@example.com", "123456")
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
			_, err := svc.Register(context.Background(), tt.username, tt.email, tt.password)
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
			_, err := svc.Register(context.Background(), "porter", fmt.Sprintf("porter%d@example.com", i), "123456")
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

	user, err := svc.Register(context.Background(), "tester", "tester@example.com", "123456")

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

func TestLoginSuccess(t *testing.T) {
	//连接数据库
	svc := newTestAuthService(t)

	//注册一个用户
	user, err := svc.Register(context.Background(), "porter", "porter@example.com", "qweer124")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	// 登录门禁要求邮箱已验证，这里模拟点完验证链接。
	markEmailVerified(t, svc, user.ID)

	//登陆
	result, err := svc.Login(context.Background(), "porter", "qweer124")
	if err != nil {
		t.Fatalf("登陆失败: %v", err)
	}

	if result.Token == "" {
		t.Fatalf("token为空")
	}

	if result.User.ID == 0 {
		t.Fatal("用户ID未返回")
	}

	if result.User.Username != "porter" {
		t.Fatalf("username: %q, 期望 porter", result.User.Username)
	}

	if result.User.TokenVersion != 1 {
		t.Fatalf("token_version = %d, 期望 1", result.User.TokenVersion)
	}

	if result.ExpiresAt.IsZero() {
		t.Fatalf("expiresAt 为零值")
	}

}

func TestLoginFail(t *testing.T) {
	// 连接数据库
	svc := newTestAuthService(t)
	//注册账户
	if _, err := svc.Register(context.Background(), "porter", "porter@example.com", "1234qwe"); err != nil {
		t.Fatalf("注册失败： %v", err)
	}

	//测试用户名，邮箱，用户密码
	cases := []struct {
		name     string
		account  string
		password string
	}{
		{"用户名存在密码错误", "porter", "wrong"},
		{"邮箱存在密码错误", "porter@example.com", "wrong"},
		{"用户名不存在密码正确", "porterwrong", "wro1234qweng"},
		{"邮箱不存在密码正确", "nobody@example.com", "wro1234qweng"},
	}

	//循环遍历断言
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := svc.Login(context.Background(), tc.account, tc.password)
			//如果没有报错就说明代码有问题
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("err = %v, 期望 ErrInvalidCredentials", err)
			}
			if result != nil {
				t.Fatalf("失败时不应该返回结果: %+v", result)
			}
		})
	}

}

// 密码正确但邮箱未验证：拒绝登录，且不递增 token_version、不登记登录提醒。
func TestLoginRejectsUnverifiedEmail(t *testing.T) {
	svc := newTestAuthService(t)

	user, err := svc.Register(context.Background(), "porter", "porter@example.com", "123456")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	_, err = svc.Login(context.Background(), "porter", "123456")
	if !errors.Is(err, ErrEmailNotVerified) {
		t.Fatalf("err = %v，期望 ErrEmailNotVerified", err)
	}

	var stored models.User
	if err := svc.db.First(&stored, user.ID).Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if stored.TokenVersion != 0 {
		t.Fatalf("未验证登录不应递增 token_version，实际 %d", stored.TokenVersion)
	}

	var alerts int64
	if err := svc.db.Model(&models.NotificationDelivery{}).
		Where("user_id = ? AND event_type = ?", user.ID, models.NotificationEventLoginAlert).
		Count(&alerts).Error; err != nil {
		t.Fatalf("统计登录提醒失败: %v", err)
	}
	if alerts != 0 {
		t.Fatalf("未验证登录不应登记 login_alert，实际 %d 条", alerts)
	}
}

func TestLoginVersionIncrement(t *testing.T) {
	//连接数据库
	svc := newTestAuthService(t)
	//1. 注册成功         → 准备用户，版本 0
	created, err := svc.Register(context.Background(), "porter", "porter@sssss.com", "1234qwe")
	//注册成功，如果有err就说明失败了
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	// 未验证账号会被登录门禁拦下，先模拟完成验证。
	markEmailVerified(t, svc, created.ID)

	//查库 -> 断言版本为0
	var user models.User
	if err := svc.db.First(&user, "username = ?", "porter").Error; err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	//注册成功后，版本号应该为0，如果不为0，就说明有问题
	if user.TokenVersion != 0 {
		t.Fatalf("注册后 version = %d, 期望 0", user.TokenVersion)
	}

	//登陆失败后，版本号应该为0，如果不为0，可能是更新版本号有问题
	_, err = svc.Login(context.Background(), "porter", "wrong")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("err = %v 期望ErrInvalidCredentials", err)
	}

	//失败后查找版本号,仍然为0
	err = svc.db.First(&user, "username = ?", "porter").Error
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if user.TokenVersion != 0 {
		t.Fatalf("失败后 version = %d, 期望 0", user.TokenVersion)
	}

	//第一次登录成功后，version 应该为 1
	_, err = svc.Login(context.Background(), "porter", "1234qwe")
	if err != nil {
		t.Fatalf("第一次登录失败: %v, 期望登录成功", err)
	}

	// 查库版本号应该为1
	err = svc.db.First(&user, "username = ?", "porter").Error
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if user.TokenVersion != 1 {
		t.Fatalf("第一次成功后 version = %d, 期望 1", user.TokenVersion)
	}

	// 再登录一次，版本应继续加到 2
	_, err = svc.Login(context.Background(), "porter", "1234qwe")
	if err != nil {
		t.Fatalf("第二次登录失败: %v, 期望登录成功", err)
	}

	err = svc.db.First(&user, "username = ?", "porter").Error
	if err != nil {
		t.Fatalf("查询用户失败: %v", err)
	}
	if user.TokenVersion != 2 {
		t.Fatalf("第二次成功后 version = %d, 期望 2", user.TokenVersion)
	}

}

// 测试用户，邮箱大小写，密码正确的
func TestLoginSuccessVariants(t *testing.T) {
	//连接数据库
	svc := newTestAuthService(t)
	//注册新账户
	user, err := svc.Register(context.Background(), "porter", "porter@example.com", "123qwe")
	if err != nil {
		t.Fatalf("注册失败： %v", err)
	}
	// 未验证账号会被登录门禁拦下，先模拟完成验证。
	markEmailVerified(t, svc, user.ID)

	cases := []struct {
		name    string
		account string
	}{
		{"username", "porter"},
		{"email", "porter@example.com"},
		{"带空格和大写", " Porter"},
		{"邮箱带空格和大写", " PORTER@EXAMPLE.COM "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			//测试登陆成功，如果有失败就是有问题
			result, err := svc.Login(context.Background(), tc.account, "123qwe")
			if err != nil {
				t.Fatalf("登陆失败： %v", err)
			}
			//登陆成功,token应该有才对，没有就是错
			if result.Token == "" {
				t.Fatalf("token为空")
			}
		})
	}

}

// 用户名，邮箱，密码为空的场景
func TestLoginInvalidInput(t *testing.T) {
	//连接数据库
	svc := newTestAuthService(t)

	cases := []struct {
		name     string
		account  string
		password string
	}{
		{"账户为空", "", "123qwe"},
		{"密码为空", "porter", ""},
		{"密码超过72字节", "porter", strings.Repeat("a", 73)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := svc.Login(context.Background(), tc.account, tc.password)
			//测试条件不全必须爆错，没错就是不对
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v 期望 ErrInvalidInput", err)
			}
			//条件为空，登陆应该报错，如果有返回值，说明登陆成功，那不对
			if result != nil {
				t.Fatalf("失败时不应该返回结果: %v", result)
			}
		})
	}

}

// 测试72位密码能不能正常登陆
func TestLoginPassword72(t *testing.T) {
	//连接数据库
	svc := newTestAuthService(t)
	//注册
	user, err := svc.Register(context.Background(), "porter", "porter@xxx.com", strings.Repeat("a", 72))
	if err != nil {
		t.Fatalf("注册失败： %v", err)
	}
	// 未验证账号会被登录门禁拦下，先模拟完成验证。
	markEmailVerified(t, svc, user.ID)

	//使用72位登陆成功，不成功表明错误
	_, err = svc.Login(context.Background(), "porter", strings.Repeat("a", 72))
	if err != nil {
		t.Fatalf("登陆失败: %v 期望登陆成功", err)
	}
}

// 数据库不可用时，登录必须返回数据库错误，不能误判成凭据错误（401）。
func TestLoginDatabaseError(t *testing.T) {
	svc := newTestAuthService(t)

	sqlDB, err := svc.db.DB()
	if err != nil {
		t.Fatalf("获取底层连接失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭测试连接失败: %v", err)
	}

	result, err := svc.Login(context.Background(), "porter", "123456")

	if err == nil {
		t.Fatal("数据库不可用却返回成功")
	}
	if errors.Is(err, ErrInvalidCredentials) || errors.Is(err, ErrInvalidInput) {
		t.Fatalf("数据库错误被误判成业务错误: %v", err)
	}
	if result != nil {
		t.Fatalf("出错时不应返回结果: %+v", result)
	}
}
