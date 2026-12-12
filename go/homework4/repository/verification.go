package repository

import (
	"errors"
	"fmt"
	"time"

	"blog/models"

	"gorm.io/gorm"
)

// VerificationRepository 负责邮箱验证 token 的持久化。
type VerificationRepository interface {
	// CreateToken 对应产品需求：用户注册成功，或在登录页点击「重新发送验证邮件」后，
	// 给该用户签发一封新验证邮件所需的 token。
	//
	// 产品规则：同一用户任意时刻最多只有一条未使用的 token。
	// 所以必须先作废该用户所有未使用的旧 token，再插入新 token，两步在同一事务里完成。
	// 没有旧 token 是正常情况（首次签发），不算失败。
	CreateToken(userID uint, tokenHash string, expiresAt time.Time) error
	ConsumeToken(tokenHash string) (uint, bool, error)
	// FindLatestTokenByUser 对应产品需求：重发验证邮件前的 60 秒冷却判断。
	// 返回该用户最近一次签发 token 的时间；从没签发过返回 ok=false。
	FindLatestTokenByUser(userID uint) (time.Time, bool, error)
	// MarkUserVerified(tx *gorm.DB, userID uint64) (int64, error)
}

type verificationRepository struct {
	db *gorm.DB
}

func NewVerificationRepository(db *gorm.DB) VerificationRepository {
	return &verificationRepository{db: db}
}

// CreateToken 作废旧 token + 插入新 token。
func (r *verificationRepository) CreateToken(userID uint, tokenHash string, expiresAt time.Time) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		// 1. 作废该用户所有未使用的旧 token。
		//    这里不判断 RowsAffected：0 行只说明没有旧 token，是正常的首次签发。
		if err := tx.Model(&models.EmailVerificationToken{}).
			Where("user_id = ? AND used_at IS NULL", userID).
			Update("used_at", gorm.Expr("now()")).Error; err != nil {
			return fmt.Errorf("作废用户 %d 的旧验证 token: %w", userID, err)
		}

		// 2. 插入新 token。
		//    部分唯一索引 (user_id) WHERE used_at IS NULL 保证并发下也只留一条未使用 token：
		//    两个请求同时走到这里，后插入的那个会冲突并整体回滚，由调用方重试。
		if err := tx.Create(&models.EmailVerificationToken{
			UserID:    userID,
			TokenHash: tokenHash,
			ExpiresAt: expiresAt,
		}).Error; err != nil {
			return fmt.Errorf("保存用户 %d 的验证 token: %w", userID, err)
		}

		return nil
	})
}

// ConsumeToken 对应产品需求：用户点击邮件里的验证链接后，消费 token 并标记用户已验证。
//
// 产品规则：
//   - 只有存在、未使用且未过期的 token 才生效；
//   - token 只能使用一次，重复点击或旧链接都返回失败（ok=false）；
//   - 消费 token 与标记用户已验证必须原子完成，不能出现「token 用掉了但用户还是未验证」；
//   - 未命中不报错，由 service 统一返回 400，避免向用户暴露具体原因。
func (r *verificationRepository) ConsumeToken(tokenHash string) (uint, bool, error) {
	var userID uint
	err := r.db.Raw(`
		WITH consumed AS (
			-- 条件 UPDATE 就是并发仲裁：两条请求同时点链接，只有第一条能拿到 user_id。
			-- 过期判断放在 SQL 里（用数据库时间），不依赖应用服务器时钟。
			-- 没命中时 RETURNING 返回 0 行，后面整条语句也就查不到东西。
			UPDATE email_verification_tokens
			SET used_at = now()
			WHERE token_hash = ? AND used_at IS NULL AND expires_at > now()
			RETURNING user_id
		), verified AS (
			-- 只标记「刚刚被消费掉 token」的那个用户：
			--   consumed 有 1 行 → id IN (那个 user_id)，更新这 1 个用户；
			--   consumed 是空集 → IN (空)，什么也不更新。
			-- 所以无效/重复链接不会误改任何人的验证状态。
			UPDATE users
			SET email_verified_at = now()
			WHERE id IN (SELECT user_id FROM consumed)
		)
		-- 最终结果取 consumed：
		--   有行 → 链接有效，user_id 被 Scan 进 userID；
		--   0 行 → 无效/已用/过期，userID 保持 0，外层返回 ok=false。
		SELECT user_id FROM consumed
	`, tokenHash).Scan(&userID).Error
	if err != nil {
		return 0, false, err
	}
	return userID, userID != 0, nil
}

// FindLatestTokenByUser 取最近一次签发时间，供重发冷却判断。
//
// 产品规则：冷却限制的是「距离上次发信多久」，所以只看 created_at，
// 不关心 token 是否已使用、是否已过期——用过或过期都不该让 60 秒冷却失效。
// 从没签发过返回 ok=false，不触发冷却。
func (r *verificationRepository) FindLatestTokenByUser(userID uint) (time.Time, bool, error) {
	var latest models.EmailVerificationToken
	err := r.db.Select("created_at").
		Where("user_id = ?", userID).
		Order("created_at DESC").
		Take(&latest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, false, nil // 从没签发过：不触发冷却
	}
	if err != nil {
		// 数据库故障不能当成「没有记录」放行，否则 Redis 也不可用时会绕过限流。
		return time.Time{}, false, err
	}
	return latest.CreatedAt, true, nil
}
