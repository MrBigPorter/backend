// Package repository 收口所有数据库 SQL。
// service 只说“要什么数据”，repository 负责怎么查、查哪些列。
package repository

import (
	"context"
	"errors"
	"time"

	"blog/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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

	// FindProfileByID 读取本人资料：id、username、email、nickname、avatar_url、role。
	// 不读 password、token_version、avatar_file_id。
	FindProfileByID(ctx context.Context, userID uint) (*models.User, error)

	// FindPasswordByID 只读密码哈希，供改密时比对旧密码。
	// 全项目只有登录和改密两处允许读取 password。
	FindPasswordByID(ctx context.Context, userID uint) (*models.User, error)

	// UpdateNickname 只更新昵称一列，返回影响行数。
	UpdateNickname(ctx context.Context, userID uint, nickname string) (int64, error)

	// UpdateProfile 在一个事务里同时改昵称和头像：
	// nickname 为 nil 表示不改昵称；fileID 为 nil 表示不改头像（两个都 nil 由 service 拦截）。
	// 传了 fileID 时做和 BindAvatar 一样的文件校验，任何一步失败整体回滚。
	// 返回 oldFileID 是「换头像前用的那个文件」，供调用方在提交后做旧对象清理；
	// 只改昵称或没换过头像时为 nil。
	UpdateProfile(ctx context.Context, userID uint, fileID *uint, nickname *string, avatarURL string) (oldFileID *uint, err error)

	// BindAvatar 在一个事务里完成换头像：
	// 校验目标文件属于本人、purpose=avatar、ready、未删除；
	// 写 users.avatar_file_id / avatar_url；给新文件打 attached_at；清旧文件的 attached_at。
	// 返回被替换的旧文件 ID（没换过为 nil）。
	// 目标文件不合法或用户不存在返回 ErrNotFound，事务整体回滚。
	BindAvatar(ctx context.Context, userID, fileID uint, avatarURL string) (oldFileID *uint, err error)

	// ClearAvatar 在一个事务里解绑头像：清 users 的两列 + 清文件的 attached_at。
	// 返回被解绑的文件 ID；本来就没有头像返回 nil，不报错。
	// 文件记录与对象存储的清理不在这里做，由 service 在事务提交后 best-effort 完成。
	ClearAvatar(ctx context.Context, userID uint) (oldFileID *uint, err error)

	// ChangePassword 条件更新密码：只有当前哈希仍等于 oldHash 才写入新哈希，
	// 同时 token_version+1、刷新 password_updated_at。
	// 返回 0 行表示密码已被并发改过或用户不存在。
	ChangePassword(ctx context.Context, userID uint, oldHash, newHash string) (int64, error)

	// CreateWithEvent 注册：插用户、回填 ID、登记欢迎投递，三步同一事务。
	// fn 只在用户插入成功后调用；通知登记失败会连用户一起回滚。
	CreateWithEvent(ctx context.Context, user *models.User, fn func(userID uint) NotificationEvent) error

	// CreateEvent 只登记一封通知投递，不改业务数据（重发验证邮件用）。
	// 投递与 outbox 同事务：要么都写入，要么都回滚。
	CreateEvent(ctx context.Context, ev NotificationEvent) error

	// IncrementTokenVersionWithEvent 登录：token_version 原子自增，
	// 并用新版本号登记登录提醒，同一事务。用户不存在返回 ErrNotFound。
	IncrementTokenVersionWithEvent(ctx context.Context, userID uint, fn func(version uint) NotificationEvent) (uint, error)

	// ChangePasswordWithEvent 改密：条件更新密码与 token_version+1，
	// 并用新版本号登记改密通知，同一事务。
	// 返回 0 行表示旧密码不匹配或用户不存在，此时不调用 fn。
	ChangePasswordWithEvent(ctx context.Context, userID uint, oldHash, newHash string, fn func(newVersion uint) NotificationEvent) (int64, error)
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

// FindProfileByID 返回「我的资料」页需要的列。
// 显式 Select 而不是 First(&user) 全列：password、token_version、avatar_file_id
// 根本不会进入 Go 内存，也不给后续误序列化留口子。
func (r *userRepository) FindProfileByID(ctx context.Context, userID uint) (*models.User, error) {
	var user models.User

	err := r.db.WithContext(ctx).
		Select("id", "username", "email", "nickname", "avatar_url", "role", "created_at", "updated_at").
		Where("id = ?", userID).
		First(&user).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// FindPasswordByID 只读 id 和 password，供改密时用 bcrypt 比对旧密码。
func (r *userRepository) FindPasswordByID(ctx context.Context, userID uint) (*models.User, error) {
	var user models.User

	err := r.db.WithContext(ctx).
		Select("id", "password", "email").
		Where("id = ?", userID).
		First(&user).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// UpdateNickname 只改一列。
// 不用 Save：Save 会写整行，并发下会把别处刚改的字段覆盖回旧值。
func (r *userRepository) UpdateNickname(ctx context.Context, userID uint, nickname string) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.User{}).
		Where("id = ?", userID).
		Update("nickname", nickname)
	return res.RowsAffected, res.Error
}

// UpdateProfile 在一个事务里同时改昵称和头像，用「只写传进来的列」实现部分更新：
//   - nickname == nil：昵称不动；fileID == nil：头像不动
//   - 两个都传：昵称和头像同生共死，任一步失败整体回滚
//
// 返回的 oldFileID 是「换头像前用的那个文件」，只改昵称或没换过头像时为 nil。
// handler 现在不消费它；4.5 的「旧头像对象 best-effort 删除」会用到。
func (r *userRepository) UpdateProfile(ctx context.Context, userID uint, fileID *uint, nickname *string, avatarURL string) (oldFileID *uint, err error) {
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 锁用户行：同一用户的并发资料更新在这里排队，后到的能看到前一次提交后的状态；
		//    顺便拿到旧 avatar_file_id，并判断用户是否存在。
		var user models.User
		err := tx.Select("id", "avatar_file_id").
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", userID).
			First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// 2. 换头像（只在传了 fileID 时）：给新文件打 attached_at。
		//    WHERE 带 purpose/status/deleted_at，RowsAffected≠1 说明文件不合法，
		//    返回 ErrNotFound 让整个事务回滚，昵称也不会被写进去。
		if fileID != nil {
			res := tx.Model(&models.File{}).
				Where("id = ? AND user_id = ? AND purpose = ? AND status = ? AND deleted_at IS NULL",
					*fileID, userID, models.FilePurposeAvatar, models.FileStatusReady,
				).Update("attached_at", time.Now())
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrNotFound
			}
			// 3. 清旧文件的 attached_at；换成同一个文件时不清，避免刚打上又抹掉。
			if user.AvatarFileID != nil && *user.AvatarFileID != 0 && *user.AvatarFileID != *fileID {
				if err := tx.Model(&models.File{}).
					Where("id = ? AND user_id = ?", *user.AvatarFileID, userID).
					Update("attached_at", nil).Error; err != nil {
					return err
				}
			}
		}

		// 4. 一次 UPDATE 写 users：只放传进来的列，没传的列保持原值。
		//    昵称和头像因此是同一条语句提交的，不存在改了一半的情况。
		updates := map[string]any{}
		if nickname != nil {
			updates["nickname"] = *nickname
		}
		if fileID != nil {
			updates["avatar_file_id"] = *fileID
			updates["avatar_url"] = avatarURL
		}
		if err := tx.Model(&models.User{}).Where("id = ?", userID).Updates(updates).Error; err != nil {
			return err
		}

		// 5. 闭包只能返回 error，所以把旧文件 ID 写进命名返回值带出事务。
		oldFileID = user.AvatarFileID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return oldFileID, nil
}

// BindAvatar 换头像。四步必须同生共死，所以放进一个事务：
//  1. 锁用户行，读出旧 avatar_file_id；
//  2. 条件更新目标文件（属于本人、avatar 用途、ready、未删），打 attached_at；
//  3. 有旧文件就清它的 attached_at；
//  4. 更新 users 的两列。
//
// 第 2 步 RowsAffected=0 说明文件不合法（不是本人的、用途不对、没上传完、已删），
// 直接返回 ErrNotFound 让整个事务回滚，第 3、4 步不会执行。
func (r *userRepository) BindAvatar(ctx context.Context, userID, fileID uint, avatarURL string) (oldFileID *uint, err error) {
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// FOR UPDATE：同一用户的两次并发换头像会在这里排队，
		// 后到的那次读到的是前一次提交后的 avatar_file_id，不会漏清旧文件。
		var user models.User
		err := tx.
			Select("id", "avatar_file_id").
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", userID).
			First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		res := tx.Model(&models.File{}).
			Where("id = ? AND user_id = ? AND purpose = ? AND status = ? AND deleted_at IS NULL",
				fileID, userID, models.FilePurposeAvatar, models.FileStatusReady).
			Update("attached_at", time.Now())
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrNotFound
		}

		// 换成同一个文件时不用清，避免把自己的 attached_at 刚打上又清掉。
		if user.AvatarFileID != nil && *user.AvatarFileID != 0 && *user.AvatarFileID != fileID {
			if err := tx.Model(&models.File{}).
				Where("id = ? AND user_id = ?", *user.AvatarFileID, userID).
				Update("attached_at", nil).Error; err != nil {
				return err
			}
		}

		if err := tx.Model(&models.User{}).
			Where("id = ?", userID).
			Updates(map[string]any{
				"avatar_file_id": fileID,
				"avatar_url":     avatarURL,
			}).Error; err != nil {
			return err
		}

		oldFileID = user.AvatarFileID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return oldFileID, nil
}

// ClearAvatar 解绑头像。没有头像时是幂等的空操作：返回 (nil, nil)，不报错。
func (r *userRepository) ClearAvatar(ctx context.Context, userID uint) (oldFileID *uint, err error) {
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user models.User
		err := tx.
			Select("id", "avatar_file_id", "avatar_url").
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", userID).
			First(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// 两列都空才算“没有头像”。只清 file_id 不够：物理删除文件时外键
		// ON DELETE SET NULL 会留下孤儿 avatar_url，这里必须顺手清掉。
		if user.AvatarFileID == nil && user.AvatarURL == nil {
			return nil
		}

		if err := tx.Model(&models.User{}).
			Where("id = ?", userID).
			Updates(map[string]any{
				"avatar_file_id": nil,
				"avatar_url":     nil,
			}).Error; err != nil {
			return err
		}

		// 只清 attached_at，不在这里删文件：
		// 对象存储调用不能进事务，文件与对象的清理由 service 在提交后 best-effort 完成。
		// file_id 为空时（孤儿 avatar_url）没有文件行要清。
		if user.AvatarFileID != nil {
			if err := tx.Model(&models.File{}).
				Where("id = ? AND user_id = ?", *user.AvatarFileID, userID).
				Update("attached_at", nil).Error; err != nil {
				return err
			}
			oldFileID = user.AvatarFileID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return oldFileID, nil
}

// ChangePassword 是条件更新：WHERE 里带着旧哈希。
// 两个并发改密请求只有一个能命中 password = oldHash，另一个 RowsAffected=0；
// service 据此返回 ErrWrongPassword 而不是互相覆盖。
// token_version+1 让所有已签发的 JWT 在中间件校验时失效。
func (r *userRepository) ChangePassword(ctx context.Context, userID uint, oldHash, newHash string) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.User{}).
		Where("id = ? AND password = ?", userID, oldHash).
		Updates(map[string]any{
			"password":            newHash,
			"token_version":       gorm.Expr("token_version + 1"),
			"password_updated_at": time.Now(),
		})
	return res.RowsAffected, res.Error
}

// CreateWithEvent 注册：插用户、拿自增 ID、登记欢迎投递，同一事务。
// fn 只能收到插入后的 user.ID；event_id 由 fn 里的构造函数拼出。
func (r *userRepository) CreateWithEvent(ctx context.Context, user *models.User, fn func(userID uint) NotificationEvent) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		return createDeliveryWithOutbox(tx, fn(user.ID))
	})
}

// CreateEvent 只登记一封通知投递：没有业务写入，事务仅包住投递 + outbox。
func (r *userRepository) CreateEvent(ctx context.Context, ev NotificationEvent) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return createDeliveryWithOutbox(tx, ev)
	})
}

// IncrementTokenVersionWithEvent 登录：版本自增 + 登录提醒同事务。
// RETURNING 直接取回新版本，不用再查一次；0 行说明用户已被删除。
func (r *userRepository) IncrementTokenVersionWithEvent(ctx context.Context, userID uint, fn func(version uint) NotificationEvent) (uint, error) {
	var version uint
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Raw(
			"UPDATE users SET token_version = token_version + 1 WHERE id = ? RETURNING token_version",
			userID,
		).Scan(&version)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return createDeliveryWithOutbox(tx, fn(version))
	})
	if err != nil {
		return 0, err
	}
	return version, nil
}

// ChangePasswordWithEvent 改密：条件更新密码 + 版本+1 + 通知，同一事务。
// WHERE 里带旧哈希，两个并发改密最多一个命中。
// 未命中（旧密码不对或用户不存在）返回 (0, nil)，不执行 fn。
func (r *userRepository) ChangePasswordWithEvent(ctx context.Context, userID uint, oldHash, newHash string, fn func(newVersion uint) NotificationEvent) (int64, error) {
	var rows int64
	var newVersion uint
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Raw(`
			UPDATE users
			SET password = ?, token_version = token_version + 1, password_updated_at = now()
			WHERE id = ? AND password = ?
			RETURNING token_version`,
			newHash, userID, oldHash,
		).Scan(&newVersion)
		if res.Error != nil {
			return res.Error
		}
		rows = res.RowsAffected
		if rows == 0 {
			return nil
		}
		return createDeliveryWithOutbox(tx, fn(newVersion))
	})
	if err != nil {
		return 0, err
	}
	return rows, nil
}
