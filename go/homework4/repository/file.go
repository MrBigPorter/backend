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
	// CreatePendingWithinQuota 在事务内先锁住用户行（SELECT ... FOR UPDATE），
	// 再统计 pending 数量与 pending+ready 的已用字节；都低于上限时插入
	// 一条 pending 记录（回填 ID），否则返回 ErrQuotaExceeded 且不写任何行。
	CreatePendingWithinQuota(ctx context.Context, file *models.File, maxPending, maxQuotaBytes int64) error

	// FindByIDAndUser 按文件 ID + 登录用户 ID 查询，未删除才算命中。
	// 他人文件、不存在、已软删都返回 ErrNotFound，避免暴露文件是否存在。
	FindByIDAndUser(ctx context.Context, id, userID uint) (*models.File, error)

	// FindTranscodeByFileID 按文件 ID 查转码工单，同时用 files.user_id 校验归属。
	// 非本人、文件不存在、没有工单，三种情况都返回 ErrNotFound。
	FindTranscodeByFileID(ctx context.Context, id, userID uint) (*models.VideoTranscode, error)

	// CompleteIfPending 只在本人且 status='pending' 时更新，返回影响行数。
	// 1 表示本次完成成功，0 表示已有人完成或状态不符。
	CompleteIfPending(ctx context.Context, id, userID uint, updates map[string]any) (int64, error)

	// CompleteVideoIfPending 在一个事务里完成视频定稿：
	// files 条件更新 + 插入转码工单 + 插入 outbox。
	// 返回 1 表示成功；0 表示已被别人完成或状态不符，此时不写工单和 outbox。
	CompleteVideoIfPending(ctx context.Context, id, userID uint, updates map[string]any, job *models.VideoTranscode, outbox *models.Outbox) (int64, error)

	// DeleteIfUnused 软删未绑定、且没有 queued/processing 转码的文件。
	// 返回 0 表示不存在、非本人、已删除、已绑定或正在转码。
	DeleteIfUnused(ctx context.Context, id, userID uint) (int64, error)

	// DeleteFile 在一个事务里软删文件并清理转码行；重复删除幂等。
	DeleteFile(ctx context.Context, id, userID uint) error

	// AttachAvatar 只允许本人、avatar、ready、未删除的文件打上 attached_at。
	AttachAvatar(ctx context.Context, fileID, userID uint) (int64, error)
	// DetachAvatar 清掉 attached_at；本来就没绑定返回 0 行。
	DetachAvatar(ctx context.Context, fileID, userID uint) (int64, error)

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

	// RejectIfPending 把仍处于 pending 的文件改为 rejected，并清空 expires_at。
	// janitor 用；返回 0 行表示已被 complete 或别的 janitor 处理过。
	RejectIfPending(ctx context.Context, id uint) (int64, error)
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

// CreatePendingWithinQuota 在同一个事务里完成「锁用户行 → 查配额 → 插入 pending」。
//
// 为什么锁 users 行：配额是「先查再写」，并发时两个请求可能都读到旧计数并一起插入
// （check-then-act）。users.id 是每个用户永远存在、且唯一的一行，拿它当该用户的
// 互斥点；后到的请求会卡在 SELECT ... FOR UPDATE，等前一个事务提交后再读计数，
// 于是检查与写入被串行化。锁本身不修改 users。
//
// 所有语句必须走同一个 tx，否则锁留在一条连接上，查询跑到另一条连接就白锁了。
// 超限返回 ErrQuotaExceeded；此时事务回滚，不写任何行。
func (r *fileRepository) CreatePendingWithinQuota(ctx context.Context, file *models.File, maxPending, maxQuotaBytes int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 锁用户行，作为该用户的互斥点。
		var user models.User
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").
			Where("id = ?", file.UserID).
			First(&user).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}

		// 2. 在锁内统计当前用量；计数和求和都必须走这个 tx。
		txRepo := r.WithTx(tx)

		pending, err := txRepo.CountPending(ctx, file.UserID)
		if err != nil {
			return err
		}
		if pending >= maxPending {
			return ErrQuotaExceeded
		}

		used, err := txRepo.SumQuotaBytes(ctx, file.UserID)
		if err != nil {
			return err
		}
		if used+file.SizeBytes > maxQuotaBytes {
			return ErrQuotaExceeded
		}

		// 3. 未超限才插入；显式写 pending，ID 由数据库回填。
		file.Status = models.FileStatusPending
		return tx.WithContext(ctx).Create(file).Error
	})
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

// FindTranscodeByFileID 查「某个文件」的转码工单，并且只允许查自己的文件。
//
// video_transcodes 表里没有 user_id，文件归谁只看 files.user_id，
// 所以要借 files 来验归属。SQL 按顺序做两件事：
//
//	JOIN files ON files.id = video_transcodes.file_id
//	  只把「编号相等」的工单行和文件行配成一对，配不上的直接丢掉；
//	WHERE video_transcodes.file_id = ? AND files.user_id = ?
//	  在配好的结果里再筛：要的是请求的这个文件，并且它属于当前用户。
//
// 最终 First(&video) 只把工单那一行扫进 video；files 只借来验归属，不返回。
// 非本人、文件不存在、没有工单，三种情况都是 0 行，统一返回 ErrNotFound（对外 404，不暴露存在性）。
func (r *fileRepository) FindTranscodeByFileID(ctx context.Context, id, userID uint) (*models.VideoTranscode, error) {
	video := models.VideoTranscode{}

	err := r.db.WithContext(ctx).
		Model(&video).                                                           // 主表是 video_transcodes，结果也扫进 video
		Joins("JOIN files ON files.id = video_transcodes.file_id").              // 按编号配对工单和文件
		Where("video_transcodes.file_id = ? AND files.user_id = ?", id, userID). // 筛：这个文件 + 是我的
		First(&video).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 0 行：不是我的、文件不存在，或者还没建工单
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &video, nil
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

// CompleteVideoIfPending 在一个事务里完成视频定稿：
// files 条件更新 + 插入转码工单 + 插入 outbox。
// 返回 1 表示成功；0 表示已被别人完成或状态不符，此时不写工单和 outbox。
func (r *fileRepository) CompleteVideoIfPending(ctx context.Context, id, userID uint, updates map[string]any, job *models.VideoTranscode, outbox *models.Outbox) (int64, error) {
	var rows int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		txRepo := r.WithTx(tx)
		n, err := txRepo.CompleteIfPending(ctx, id, userID, updates)
		if err != nil {
			return err
		}
		if n == 0 {
			rows = 0
			return nil // 抢输了，不写后两张表
		}
		job.FileID = id
		if err := tx.Create(job).Error; err != nil {
			return err
		}
		if err := txRepo.CreateOutbox(ctx, outbox); err != nil {
			return err
		}
		rows = n
		return nil
	})
	return rows, err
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
		Where("status IN ?", []string{models.FileStatusPending, models.FileStatusReady}).
		Updates(map[string]any{
			"status":     models.FileStatusDeleted,
			"deleted_at": time.Now(),
		})
	return res.RowsAffected, res.Error
}

// DeleteFile 在一个事务里软删 files 并硬删其转码行。
// 重复删除返回 nil；不存在/非本人返回 ErrNotFound；已绑定或转码中返回 ErrFileInUse。
func (r *fileRepository) DeleteFile(ctx context.Context, id, userID uint) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := r.WithTx(tx).DeleteIfUnused(ctx, id, userID)
		if err != nil {
			return err
		}
		if row == 1 {
			return tx.WithContext(ctx).Where("file_id = ?", id).Delete(&models.VideoTranscode{}).Error
		}
		// 0 行：判明原因。已删除 → 幂等成功；其余不可删原因统一 ErrFileInUse。
		var file models.File
		err = tx.WithContext(ctx).Unscoped().Where("id = ? AND user_id = ?", id, userID).First(&file).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if file.DeletedAt.Valid {
			return nil
		}
		return ErrFileInUse

	})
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
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("status = ? AND expires_at IS NOT NULL AND expires_at <= ?", models.FileStatusPending, now).
			Order("expires_at,id").Limit(limit).Find(&files).Error; err != nil {
			return err
		}
		if len(files) == 0 {
			return nil
		}
		ids := make([]uint, len(files))
		for i, f := range files {
			ids[i] = f.ID
		}
		return tx.Model(&models.File{}).Where("id IN ?", ids).Updates(map[string]any{
			"status":     models.FileStatusRejected,
			"expires_at": nil,
		}).Error
	})
	return files, err

}

// CreateOutbox 写入一条事务性发件箱记录。
// 在 WithTx 返回的仓库上调用即可与业务更新共享同一个事务。
func (r *fileRepository) CreateOutbox(ctx context.Context, outbox *models.Outbox) error {
	return r.db.WithContext(ctx).Create(outbox).Error
}

// AttachAvatar 只允许本人、avatar、ready、未删除的文件打上 attached_at。
func (r *fileRepository) AttachAvatar(ctx context.Context, fileID, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.File{}).
		Where("id = ? AND user_id = ? AND purpose = 'avatar' AND status = 'ready' AND deleted_at IS NULL", fileID, userID).
		Updates(map[string]any{
			"attached_at": time.Now(),
		})
	return res.RowsAffected, res.Error
}

// DetachAvatar 清掉 attached_at；本来就没绑定返回 0 行。
func (r *fileRepository) DetachAvatar(ctx context.Context, fileID, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.File{}).
		Where("id = ? AND user_id = ? AND purpose = 'avatar' AND attached_at IS NOT NULL AND deleted_at IS NULL", fileID, userID).
		Updates(map[string]any{
			"attached_at": nil,
		})
	return res.RowsAffected, res.Error
}

func (r *fileRepository) RejectIfPending(ctx context.Context, id uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.File{}).
		Where("id = ? AND status = ?", id, models.FileStatusPending).
		Updates(map[string]any{
			"status":     models.FileStatusRejected,
			"expires_at": nil,
		})
	return res.RowsAffected, res.Error
}
