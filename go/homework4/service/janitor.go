package service

import (
	"blog/pkg/storage"
	"blog/repository"
	"context"
	"log/slog"
	"time"
)

// FileJanitor 清理过期未完成的上传：
// 删除 incoming/ 暂存对象，并把行标为 rejected。每轮最多处理 batch 条。
type FileJanitor struct {
	files  repository.FileRepository
	store  storage.Store
	bucket string
	log    *slog.Logger
	batch  int
}

func NewFileJanitor(files repository.FileRepository, store storage.Store, bucket string, log *slog.Logger, batch int) *FileJanitor {
	if batch <= 0 {
		batch = 100
	}
	return &FileJanitor{files: files, store: store, bucket: bucket, log: log, batch: batch}

}

// RunOnce 处理一轮，返回本轮标记为 rejected 的行数。
// 删除对象失败只告警、不阻止标记：桶生命周期规则会兜底清掉残留对象；
// 否则同一批行每轮都删失败，清理进度会永远卡住。
func (j *FileJanitor) RunOnce(ctx context.Context, now time.Time) (int, error) {
	files, err := j.files.ClaimExpiredPending(ctx, now, j.batch)
	if err != nil {
		return 0, err
	}

	cleaned := 0
	for _, f := range files {
		// DeleteObject 本身幂等：对象不存在也算成功。
		if err := j.store.Delete(ctx, j.bucket, f.IncomingKey); err != nil {
			j.log.Warn("删除暂存对象失败", "file_id", f.ID, "err", err)
		}
		// 条件更新：期间被 complete 抢走的行返回 0，不动它。
		n, err := j.files.RejectIfPending(ctx, f.ID)
		if err != nil {
			j.log.Warn("标记过期上传失败", "file_id", f.ID, "err", err)
			continue
		}
		cleaned += int(n)
	}
	return cleaned, nil
}
