package service

import (
	"blog/models"
	"blog/pkg/token"
	"blog/repository"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

// dummyHash 是预生成的 bcrypt 哈希，cost 与注册时一致。
// 用户不存在时也拿它做一次比较（结果丢弃），让“账号不存在”和
// “密码错误”的耗时接近，避免攻击者通过响应时间枚举账号。
var dummyHash = []byte("$2a$10$AxxNvADpy/HDexVfDzB7Cu5U8QFd0VVMgOS43/vXO1VkLlGo2M8ka")

// AuthService 负责注册、登录等账号相关业务。
type AuthService struct {
	users     repository.UserRepository
	jwtSecret string
}

// NewAuthService 注入用户仓库和 JWT 密钥。
// service 不再直接持有 *gorm.DB，SQL 由 repository 负责。
func NewAuthService(users repository.UserRepository, jwtSecret string) *AuthService {
	return &AuthService{users: users, jwtSecret: jwtSecret}
}

// Register 注册新用户。
// 用户名和邮箱会先归一化（去空格、转小写），再校验格式与唯一性；
// 密码只存 bcrypt 哈希，不存明文。
func (s *AuthService) Register(ctx context.Context, username, email, password string) (*models.User, error) {
	// 用户名、邮箱统一成小写并去掉首尾空格；密码不做处理。
	username, email = normalize(username, email)
	if err := validateRegisterInput(username, email, password); err != nil {
		return nil, err
	}

	// 一次查询同时检查用户名和邮箱是否已被占用。
	// 仓库只读 id、username、email，不把 password 读进内存。
	existing, err := s.users.FindByUsernameOrEmail(ctx, username, email)

	var user models.User

	switch {
	case err == nil:
		// 已存在：根据命中的字段返回具体冲突类型。
		if existing.Username == username {
			return nil, ErrUsernameTaken
		}
		return nil, ErrEmailTaken
	case errors.Is(err, repository.ErrNotFound):
		// 可以注册：生成 bcrypt 哈希后插入。
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}

		// 昵称默认等于用户名；用户之后可以通过资料接口改。
		user = models.User{Username: username, Nickname: username, Email: email, Password: string(hash)}
		if err := s.users.Create(ctx, &user); err != nil {
			// 并发注册时唯一索引会兜底，这里把约束错误翻译成业务错误。
			return nil, mapUniqueViolation(err)
		}
	default:
		// 其他数据库错误原样返回，由 handler 记录并返回 500。
		return nil, err
	}
	return &user, nil
}

// LoginResult 是登录成功后的返回值。
type LoginResult struct {
	Token     string
	ExpiresAt time.Time
	User      *models.User
}

// Login 校验账号密码并签发 token。
// account 可以是用户名或邮箱；登录成功会自增 token_version，
// 使该用户之前签发的 token 立即失效（单端登录）。
func (s *AuthService) Login(ctx context.Context, account, password string) (*LoginResult, error) {
	// account 可能是用户名或邮箱，统一去空格并转小写。
	account = normalizeAccount(account)
	if err := validateLoginInput(account, password); err != nil {
		return nil, err
	}

	// 唯一允许读取密码的查询：登录需要 bcrypt 比对。
	existing, err := s.users.FindByAccount(ctx, account)

	// 用户不存在时也执行一次 bcrypt，抹平与“密码错误”的时间差。
	if errors.Is(err, repository.ErrNotFound) {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return nil, ErrInvalidCredentials
	}

	// 其余错误是数据库问题，不能伪装成凭据错误。
	if err != nil {
		return nil, err
	}

	// bcrypt 会从库里的哈希中取出 salt 再计算，不能重新生成后比字符串。
	if err := bcrypt.CompareHashAndPassword([]byte(existing.Password), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}

	// 原子自增并取回新版本号；每成功登录一次，旧 token 就失效。
	newVersion, err := s.users.IncrementTokenVersion(ctx, existing.ID)
	if errors.Is(err, repository.ErrNotFound) {
		// 更新时用户已被删除，按凭据错误处理。
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	existing.TokenVersion = newVersion

	// 用新版本号签发 token，中间件会拿它和库里的值比对。
	rawToken, expiresAt, err := token.Sign(s.jwtSecret, existing.ID, newVersion, existing.Username)
	if err != nil {
		return nil, err
	}

	return &LoginResult{
		Token:     rawToken,
		ExpiresAt: expiresAt,
		User:      existing,
	}, nil
}

// mapUniqueViolation 把 PostgreSQL 的唯一约束冲突（23505）翻译成业务错误。
// 约束名里带 username/email 就映射成对应哨兵错误；
// 其他约束或不是 23505 的错误原样返回，交给上层记日志返回 500。
func mapUniqueViolation(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		if strings.Contains(pgErr.ConstraintName, "username") {
			return ErrUsernameTaken
		}
		if strings.Contains(pgErr.ConstraintName, "email") {
			return ErrEmailTaken
		}
	}
	return err
}
