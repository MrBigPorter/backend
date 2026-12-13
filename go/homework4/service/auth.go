package service

import (
	"blog/models"
	"blog/pkg/cache"
	"blog/pkg/logger"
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

// verifyResendCooldown 是重发验证邮件的冷却窗口。
// 规格：同一用户 60 秒内重复重发返回 429/42900 并带 Retry-After。
const verifyResendCooldown = 60 * time.Second

// AuthService 负责注册、登录等账号相关业务。
type AuthService struct {
	users     repository.UserRepository
	verifier  repository.VerificationRepository
	jwtSecret string
	// store 是可选缓存：未配置 Redis 时注入 cache.Noop，行为退化为只查库。
	// 重发冷却的第二层（并发占位）用它，故障时放行，正确性由数据库兜底。
	store cache.Store
}

// NewAuthService 注入用户仓库、JWT 密钥与缓存。
// service 不再直接持有 *gorm.DB，SQL 由 repository 负责。
func NewAuthService(users repository.UserRepository, jwtSecret string, verifier repository.VerificationRepository, store cache.Store) *AuthService {
	if store == nil {
		store = cache.Noop{}
	}
	return &AuthService{users: users, jwtSecret: jwtSecret, verifier: verifier, store: store}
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

	user := models.User{}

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
		user = models.User{Username: username, Nickname: username, Email: email, Password: string(hash), Role: models.RoleUser}
		// 用户与验证投递同事务：投递登记失败会连用户一起回滚，不会出现「注册成功但没信」。
		// 事件里不含 token；mail-worker 发送时才生成明文并只存哈希。
		if err := s.users.CreateWithEvent(ctx, &user, func(userID uint) repository.NotificationEvent {
			return repository.NewRegisterVerifyEvent(userID, email)
		}); err != nil {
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

// ProfileResult 是 /users/me 返回的八个字段。
// 不包含 password、token_version、avatar_file_id、deleted_at 等内部列。
type ProfileResult struct {
	ID        uint
	Username  string
	Nickname  string
	AvatarURL *string
	Role      string
	Email     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// newProfileResult 把仓库返回的用户行投影成资料响应。
// 查询资料和修改昵称都走这里，避免两处各拼一遍八个字段。
func newProfileResult(user *models.User) *ProfileResult {
	return &ProfileResult{
		ID:        user.ID,
		Username:  user.Username,
		Nickname:  user.Nickname,
		AvatarURL: user.AvatarURL,
		Role:      user.Role,
		Email:     user.Email,
		CreatedAt: user.CreatedAt,
		UpdatedAt: user.UpdatedAt,
	}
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

	if existing.EmailVerifiedAt == nil {
		return nil, ErrEmailNotVerified
	}

	// 原子自增并取回新版本号；每成功登录一次，旧 token 就失效。
	// 登录提醒与自增同事务：登记失败则自增回滚，接口返回 500。
	// JWT 在事务提交后才签发，邮件晚到不影响本次登录结果。
	newVersion, err := s.users.IncrementTokenVersionWithEvent(ctx, existing.ID, func(version uint) repository.NotificationEvent {
		return repository.NewLoginAlertEvent(existing.ID, existing.Email)
	})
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

// FindProfileByID 查询当前用户的资料。
// 仓库已经用 Select 排除 password、token_version 等内部列，
// 这里只做投影，不再碰数据库。
func (s *AuthService) FindProfileByID(ctx context.Context, userID uint) (*ProfileResult, error) {
	profile, err := s.users.FindProfileByID(ctx, userID)
	if err != nil {
		// ErrNotFound 原样向上返回，由 handler 决定映射成 401 还是 404。
		return nil, err
	}
	return newProfileResult(profile), nil
}

// UpdateNickname 修改昵称，并返回更新后的完整资料。
// 只写 nickname 一列，不碰头像、邮箱、角色等字段。
func (s *AuthService) UpdateNickname(ctx context.Context, userID uint, nickname string) (*ProfileResult, error) {
	// 输入：先去首尾空格，再校验 1-50 个 rune；控制字符由正则拒绝。
	nickname, ok := normalizeNickname(nickname)
	if !ok {
		return nil, ErrInvalidInput
	}

	// 更新只影响一行；RowsAffected=0 表示用户在鉴权后被删除了。
	rows, err := s.users.UpdateNickname(ctx, userID, nickname)
	if err != nil {
		return nil, err
	}
	if rows != 1 {
		return nil, repository.ErrNotFound
	}

	// 输出：重新查一次，保证返回和 GET /users/me 完全一致。
	profile, err := s.users.FindProfileByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	return newProfileResult(profile), nil
}

// ChangePassword 修改密码。
// 成功后 token_version 在同一条条件 UPDATE 里 +1，
// 该用户之前签发的所有 token（包括本次请求用的）立即失效，且不返回新 token。
func (s *AuthService) ChangePassword(ctx context.Context, userID uint, oldPassword, newPassword string) error {
	// 输入：旧密码非空；新密码 6-72 字节，且不能与旧密码相同。
	if err := validateChangePassword(oldPassword, newPassword); err != nil {
		return err
	}

	// 只读 id、password 两列，避免把整行用户信息读进内存。
	current, err := s.users.FindPasswordByID(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			// 用户不存在时也执行一次 bcrypt，抹平与“旧密码错误”的时间差。
			bcrypt.CompareHashAndPassword(dummyHash, []byte(oldPassword))
			return ErrWrongPassword
		}
		return err
	}

	// bcrypt 会从旧哈希里取出 salt 再计算，不能重新生成哈希后比字符串。
	if err := bcrypt.CompareHashAndPassword([]byte(current.Password), []byte(oldPassword)); err != nil {
		return ErrWrongPassword
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	// 条件更新：WHERE 里带旧哈希，两个并发改密请求最多只有一个能命中。
	// password、token_version、password_updated_at 在同一条 UPDATE 里更新，避免半成功。
	// 改密通知也在这个事务里登记；登记失败则密码保持原样。
	rows, err := s.users.ChangePasswordWithEvent(ctx, userID, current.Password, string(hash), func(newVersion uint) repository.NotificationEvent {
		return repository.NewPasswordChangedEvent(userID, current.Email, newVersion)
	})
	if err != nil {
		return err
	}
	if rows != 1 {
		// 旧哈希在比对之后、更新之前被另一个请求改掉了。
		return ErrWrongPassword
	}
	return nil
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

func (s *AuthService) VerifyEmail(ctx context.Context, plainToken string) error {
	userID, ok, err := s.verifier.ConsumeToken(token.Hash(plainToken))
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidVerificationToken
	}
	logger.FromContext(ctx).Info("email verified", "user_id", userID)
	return nil
}

// RegisterVerifyResend 重发验证邮件。
//
// 对应规格 email-verification「验证邮件重发」：
//   - 仅账号存在、密码正确、邮箱未验证时登记新的 register_verify 投递；
//   - 账号不存在或密码错误统一返回 ErrInvalidCredentials（handler 映射 401/40100），
//     对不存在的账号也跑一次 dummy bcrypt，抹平响应时间差；
//   - 已验证账号返回 nil（handler 200/code=0），不登记投递、不发信；
//   - 60 秒内重复重发返回 ErrResendTooSoon（handler 映射 429/42900 + Retry-After）。
//
// 冷却分两层：数据库是正确性兜底（重启不丢），Redis 只是补「两个并发请求
// 同时通过数据库检查」的缝；Redis 未启用或故障时放行，不能挡住正常重发。
func (s *AuthService) RegisterVerifyResend(ctx context.Context, email, password string) error {
	// 1. 归一化与字段校验，与登录共用规则：空值、超长密码 -> ErrInvalidInput（400/40000）。
	email = normalizeAccount(email)
	if err := validateLoginInput(email, password); err != nil {
		return err
	}

	// 2. 查账号。不存在时也做一次 bcrypt 比较，避免用响应时间探测邮箱是否注册。
	user, err := s.users.FindByAccount(ctx, email)
	if errors.Is(err, repository.ErrNotFound) {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return ErrInvalidCredentials
	}
	if err != nil {
		return err
	}

	// 3. 密码必须正确。重发会真的发信，不能只凭邮箱让任何人替别人刷信。
	if bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)) != nil {
		return ErrInvalidCredentials
	}

	// 4. 已验证账号与重发成功返回同样的结果，但不产生任何副作用，
	//    避免攻击者用响应差异判断邮箱当前状态。
	if user.EmailVerifiedAt != nil {
		return nil
	}

	// 5. 冷却第一层（数据库）：最近一次 token 签发不足 60 秒 -> 拒绝。
	//    只看 created_at，不区分 used/expired；从没签发过（ok=false）不触发冷却。
	//    数据库错误必须原样返回（handler 500），不能当成「没有记录」放行。
	latest, ok, err := s.verifier.FindLatestTokenByUser(user.ID)
	if err != nil {
		return err
	}
	if ok && time.Since(latest) < verifyResendCooldown {
		return ErrResendTooSoon
	}

	// 6. 冷却第二层（Redis）：SET NX EX 原子占位。acquired=false 说明 60 秒内
	//    已有另一个请求抢到；Noop 实现返回 true；故障只记日志、放行。
	acquired, err := s.store.SetNX(ctx, cache.VerifyCooldownKey(user.ID), []byte("1"), verifyResendCooldown)
	if err != nil {
		logger.FromContext(ctx).Warn("verify resend cooldown cache failed", "user_id", user.ID, "err", err)
	} else if !acquired {
		return ErrResendTooSoon
	}

	// 7. 只登记投递，不在这里签发 token：worker 发送时会作废旧 token、生成新哈希。
	//    event_id 带随机 UUID，保证每次重发都是独立事件，不会被 ON CONFLICT 去重。
	//    登记失败时清掉刚占的 Redis key，让用户可以立即重试，而不是白等 60 秒。
	if err := s.users.CreateEvent(ctx, repository.NewRegisterVerifyResendEvent(user.ID, user.Email)); err != nil {
		if delErr := s.store.Del(ctx, cache.VerifyCooldownKey(user.ID)); delErr != nil {
			logger.FromContext(ctx).Warn("verify resend cooldown cleanup failed", "user_id", user.ID, "err", delErr)
		}
		return err
	}
	return nil
}
