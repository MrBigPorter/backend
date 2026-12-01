// Package repository 收口所有数据库 SQL。
// service 只说“要什么数据”，repository 负责怎么查、查哪些列。
package repository

import (
	"context"
	"errors"

	"blog/models"

	"gorm.io/gorm"
)

// UserRepository 约定 users 表能做什么：查账号、查重、创建、版本自增。
// 接口只写方法签名，不写 SQL；具体实现在下面的 userRepository。
type UserRepository interface {
	// FindByAccount 是登录专用查询，返回完整用户（含 password）。
	// 全项目只有这里允许读取密码哈希。
	FindByAccount(ctx context.Context, account string) (*models.User, error)

	// FindByUsernameOrEmail 用于注册查重，只读取 id、username、email。
	// 不读 password：查重只需要知道账号是否存在。
	FindByUsernameOrEmail(ctx context.Context, username, email string) (*models.User, error)

	// Create 插入新用户；成功后 GORM 会把自增 ID 回填到 user.ID。
	Create(ctx context.Context, user *models.User) error

	// IncrementTokenVersion 原子自增并返回新版本；用户不存在返回 ErrNotFound。
	IncrementTokenVersion(ctx context.Context, userID uint) (uint, error)
}

// userRepository 是 UserRepository 的 GORM 实现。
// 类型名小写，包外拿不到具体类型，只能通过接口使用。
type userRepository struct {
	db *gorm.DB
}

// NewUserRepository 把数据库连接包装成 UserRepository。
// service 拿到接口后，不需要知道底层是 GORM。
func NewUserRepository(db *gorm.DB) UserRepository {
	return &userRepository{db: db}
}

// FindByAccount 按用户名或邮箱查一个用户，登录时使用。
// account 可能是用户名，也可能是邮箱，所以两个 ? 都绑定同一个值。
func (r *userRepository) FindByAccount(ctx context.Context, account string) (*models.User, error) {
	var user models.User

	// WithContext：把请求的 ctx 带到数据库。请求取消或超时时，查询会被中止。
	// First：只取一行；没有匹配记录时返回 gorm.ErrRecordNotFound。
	err := r.db.WithContext(ctx).
		Where("username = ? OR email = ?", account, account).
		First(&user).Error

	// 把 GORM 的“查不到”翻译成 repository 自己的错误，
	// 这样 service 不需要 import gorm，也不依赖具体数据库库。
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	// 其他错误（连接失败、SQL 语法错误等）原样返回，交给上层记录并返回 500。
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// FindByUsernameOrEmail 注册查重用：一次查询同时看用户名和邮箱是否被占用。
func (r *userRepository) FindByUsernameOrEmail(ctx context.Context, username, email string) (*models.User, error) {
	var user models.User

	// Select 只取三列。注册查重只需要 id、username、email，
	// 不把 password 哈希读进内存；查到的 user.Password 会是空字符串。
	err := r.db.WithContext(ctx).
		Select("id", "username", "email").
		Where("username = ? OR email = ?", username, email).
		First(&user).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// Create 插入一条 users 记录。
func (r *userRepository) Create(ctx context.Context, user *models.User) error {
	// 唯一索引冲突（23505）不在 repository 里翻译，
	// 原样返回给 service，由 mapUniqueViolation 判断是 username 还是 email。
	return r.db.WithContext(ctx).Create(user).Error
}

// IncrementTokenVersion 登录成功时把 token_version 加 1，让旧 token 失效。
func (r *userRepository) IncrementTokenVersion(ctx context.Context, userID uint) (uint, error) {
	var version uint

	// 用一条 SQL 完成“加 1 + 取回新值”，避免先查再写带来的并发覆盖。
	// RETURNING token_version 会把更新后的值返回给 Go。
	res := r.db.WithContext(ctx).
		Raw("UPDATE users SET token_version = token_version + 1 WHERE id = ? RETURNING token_version", userID).
		Scan(&version)

	if res.Error != nil {
		return 0, res.Error
	}
	// RowsAffected 为 0：WHERE 没命中，说明用户已经被删除了。
	if res.RowsAffected == 0 {
		return 0, ErrNotFound
	}
	return version, nil
}
