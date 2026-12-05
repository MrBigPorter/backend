package repository

import (
	"context"
	"errors"
	"time"

	"blog/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FileRepository 收口 files / outbox 相关 SQL。
// service 只说“要什么数据”，条件更新和状态判断都在这里落成一条 SQL。
type FileRepository interface {
	// CreatePending 插入一条 pending 文件记录，并回填自增 ID。
	CreatePending(ctx context.Context, file *models.File) error

	// FindByIDAndUser 按文件 ID + 登录用户 ID 查询，未删除才算命中。
	// 他人文件、不存在、已软删都返回 ErrNotFound，避免暴露文件是否存在。
	FindByIDAndUser(ctx context.Context, id, userID uint) (*models.File, error)

	// CompleteIfPending 只在本人且 status='pending' 时更新，返回影响行数。
	// 1 表示本次完成成功，0 表示已有人完成或状态不符。
	CompleteIfPending(ctx context.Context, id, userID uint, updates map[string]any) (int64, error)

	// DeleteIfUnused 软删未绑定、且没有 queued/processing 转码的文件。
	// 返回 0 表示不存在、非本人、已删除、已绑定或正在转码。
	DeleteIfUnused(ctx context.Context, id, userID uint) (int64, error)

	// SumQuotaBytes 返回用户 pending + ready 原始文件的总字节数。
	SumQuotaBytes(ctx context.Context, userID uint) (int64, error)

	// CountPending 返回用户未完成上传的数量。
	CountPending(ctx context.Context, userID uint) (int64, error)

	// ClaimExpiredPending 领取一批已过期的 pending 文件，供 janitor 清理。
	// 只查询不加状态；调用方需要在同一事务里完成后续处理。
	ClaimExpiredPending(ctx context.Context, now time.Time, limit int) ([]models.File, error)

	// WithTx 返回绑定到同一个事务的仓库，供 complete / worker 复用。
	WithTx(tx *gorm.DB) FileRepository

	// CreateOutbox 写入一条事务性发件箱记录。
	CreateOutbox(ctx context.Context, outbox *models.Outbox) error
}

// fileRepository 是 FileRepository 的 GORM 实现；db 可能是普通连接，也可能是事务。
type fileRepository struct {
	db *gorm.DB
}

// 编译期检查：接口新增方法而实现漏写时，这里会直接报错。
var _ FileRepository = (*fileRepository)(nil)

// NewFileRepository 把数据库连接包装成 FileRepository。
func NewFileRepository(db *gorm.DB) FileRepository {
	return &fileRepository{db: db}
}

// WithTx 返回绑定到同一个事务的仓库；事务提交/回滚由调用方负责。
func (r *fileRepository) WithTx(tx *gorm.DB) FileRepository {
	return &fileRepository{db: tx}
}

// CreatePending 显式写 pending，避免调用方误传其他状态；ID/created_at 由数据库回填。
func (r *fileRepository) CreatePending(ctx context.Context, file *models.File) error {
	file.Status = models.FileStatusPending
	return r.db.WithContext(ctx).Create(file).Error
}

// FindByIDAndUser 的 user_id 条件是归属校验：别人的文件查不到，对外就是 404。
// GORM 默认 scope 会自动排除 deleted_at 非空的行。
func (r *fileRepository) FindByIDAndUser(ctx context.Context, id, userID uint) (*models.File, error) {
	file := models.File{}
	err := r.db.WithContext(ctx).
		Where("id = ? AND user_id = ?", id, userID).
		First(&file).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &file, nil
}

// CompleteIfPending 用 status='pending' 做并发抢占：
// 并发的多个 complete 里，只有第一条 UPDATE 能命中，其余返回 0 行。
func (r *fileRepository) CompleteIfPending(ctx context.Context, id, userID uint, updates map[string]any) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.File{}).
		Where("id = ? AND user_id = ? AND status = ?", id, userID, models.FileStatusPending).
		Updates(updates)
	return res.RowsAffected, res.Error
}

// DeleteIfUnused 用一条 UPDATE 同时完成归属、绑定、转码状态检查。
// 软删而不是硬删：保留记录与对象 key，便于排查和幂等返回。
func (r *fileRepository) DeleteIfUnused(ctx context.Context, id, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.File{}).
		Where("id = ? AND user_id = ?", id, userID).
		Where("attached_at IS NULL").
		// 转码排队的和正在跑的都算“进行中”，删了源文件会让 worker 失败。
		Where("NOT EXISTS (SELECT 1 FROM video_transcodes WHERE file_id = files.id  AND status IN ?)", []string{models.TranscodeStatusQueued, models.TranscodeStatusProcessing}).
		Updates(map[string]any{
			"status":     models.FileStatusDeleted,
			"deleted_at": time.Now(),
		})
	return res.RowsAffected, res.Error
}

// SumQuotaBytes 只统计 pending + ready：pending 也占配额，防止并发 presign 绕过上限。
// 没有记录时 SUM 返回 NULL，COALESCE 兜底成 0。
func (r *fileRepository) SumQuotaBytes(ctx context.Context, userID uint) (int64, error) {
	var total int64
	err := r.db.WithContext(ctx).
		Model(&models.File{}).
		Where("user_id = ? AND status IN ?", userID, []string{models.FileStatusPending, models.FileStatusReady}).
		Select("COALESCE(SUM(size_bytes), 0)").
		Scan(&total).Error
	return total, err
}

// CountPending 用于 presign 时限制每用户未完成上传数量。
func (r *fileRepository) CountPending(ctx context.Context, userID uint) (int64, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Model(&models.File{}).
		Where("user_id = ? AND status = ?", userID, models.FileStatusPending).
		Count(&count).Error
	return count, err
}

// ClaimExpiredPending 只领取、不改状态；顺序固定便于批量推进。
// FOR UPDATE 锁住领取的行，SKIP LOCKED 让其他 janitor 跳过已锁行。
// 锁只在事务内有效，调用方需要把后续“删对象 + 标 rejected”放在同一事务里。
func (r *fileRepository) ClaimExpiredPending(ctx context.Context, now time.Time, limit int) ([]models.File, error) {
	files := make([]models.File, 0, limit)

	err := r.db.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("status = ? AND expires_at IS NOT NULL AND expires_at <= ?", models.FileStatusPending, now).
		Order("expires_at,id").
		Limit(limit).Find(&files).Error
	return files, err
}

// CreateOutbox 写入一条事务性发件箱记录。
// 在 WithTx 返回的仓库上调用即可与业务更新共享同一个事务。
func (r *fileRepository) CreateOutbox(ctx context.Context, outbox *models.Outbox) error {
	return r.db.WithContext(ctx).Create(outbox).Error
}
