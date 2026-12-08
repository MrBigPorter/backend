package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/models"
	"blog/pkg/storage"
	"blog/repository"

	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// 第 4 组契约（测试先写，实现按此签名落地）
//
// type FileServiceOptions struct {
//     PrivateBucket string // incoming/ 与附件 files/ 所在桶
//     PublicBucket  string // 头像最终落点
//     PresignTTL      time.Duration // 图片/文档预签名 PUT
//     PresignTTLVideo time.Duration // 视频预签名 PUT
//     PendingTTL      time.Duration // pending 行过期时间
//     MaxPendingPerUser int
//     UserQuotaBytes    int64
//     AvatarMaxBytes, ImageMaxBytes, VideoMaxBytes, DocumentMaxBytes int64
// }
//
// func NewFileService(files repository.FileRepository, store storage.Store, opts FileServiceOptions) *FileService
// func (s *FileService) Presign(ctx context.Context, userID uint, in PresignInput) (*PresignResult, error)
//
// type PresignInput struct {
//     Purpose, Filename, ContentType string
//     SizeBytes                      int64
// }
// type PresignResult struct {
//     FileID    uint
//     UploadURL string
//     Method    string            // 固定 "POST"（POST policy 才能限 body 大小）
//     Fields    map[string]string // 至少 {"key","Content-Type","policy"}
//     ExpiresAt time.Time
// }
//
// 新增哨兵错误（service/errors.go）：
//   ErrUnsupportedType → handler 415/41500
//   ErrFileTooLarge    → handler 413/41300
//   ErrQuotaExceeded   → handler 429/42900（pending 数或总配额超限）
//
// 流程：校验 purpose/content_type/size → 清洗 filename → CountPending
//      → SumQuotaBytes → CreatePending（先拿到数据库 ID）
//      → 条件更新 incoming_key/final_key（ID 只有插入后才知道）
//      → PresignPut（size_bytes 作为 Content-Length 参与签名）。
//
// 允许的类型（小写、精确匹配、不带参数）：
//   avatar     : image/jpeg image/png image/webp
//   attachment : image/jpeg image/png image/webp / video/mp4 video/webm
//                application/pdf application/zip
//
// 最终 key：头像 avatars/{userID}/{fileID} 到公开桶；
// 附件 files/{userID}/{fileID} 到私有桶；暂存都是 incoming/{userID}/{fileID}。
// ---------------------------------------------------------------------------

// fakeStore 记录外部调用；Presign 只关心 PresignPut，complete 还关心其余方法。
type fakeStore struct {
	mu              sync.Mutex
	presignPutCalls []presignPutCall
	presignPutErr   error
	presignPutURL   string

	presignGetCalls []presignGetCall
	presignGetErr   error
	presignGetURL   string

	text      string
	textErr   error
	textCalls []getTextCall

	headInfo   storage.ObjectInfo
	headErr    error
	headErrSeq []error // 按调用顺序返回；为空时用 headErr
	headCalls  int

	rangeBytes []byte
	rangeErr   error
	rangeCalls int

	copyErr   error
	copyCalls []copyCall

	deleteErr   error
	deleteCalls []deleteCall

	// objects 模拟桶里的对象：Copy 写入目标 key，Delete 删除。
	// 竞态测试用它断言「数据库无行时，桶里没有残留正式对象」。
	objects map[string]bool
}

type copyCall struct {
	srcBucket, srcKey, dstBucket, dstKey string
}

type deleteCall struct {
	bucket, key string
}

// presignPutCall 记录签名入参：size 必须是本次声明的 size_bytes（不是类型上限），
// 否则 5.8 的配额绕过又回来了。
type presignPutCall struct {
	bucket      string
	key         string
	contentType string
	size        int64
	ttl         time.Duration
}

type presignGetCall struct {
	bucket string
	key    string
	ttl    time.Duration
	opts   storage.GetOptions
}

type getTextCall struct {
	bucket string
	key    string
}

func (f *fakeStore) PresignPut(_ context.Context, bucket, key, contentType string, size int64, ttl time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presignPutCalls = append(f.presignPutCalls, presignPutCall{
		bucket: bucket, key: key, contentType: contentType, size: size, ttl: ttl,
	})
	if f.presignPutErr != nil {
		return "", f.presignPutErr
	}
	if f.presignPutURL != "" {
		return f.presignPutURL, nil
	}
	return fmt.Sprintf("https://signed.example/%s/%s", bucket, key), nil
}

func (f *fakeStore) PresignGet(_ context.Context, bucket, key string, ttl time.Duration, opts storage.GetOptions) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presignGetCalls = append(f.presignGetCalls, presignGetCall{bucket: bucket, key: key, ttl: ttl, opts: opts})
	if f.presignGetErr != nil {
		return "", f.presignGetErr
	}
	if f.presignGetURL != "" {
		return f.presignGetURL, nil
	}
	return fmt.Sprintf("https://signed.example/%s/%s", bucket, key), nil
}

func (f *fakeStore) Head(context.Context, string, string) (storage.ObjectInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := f.headCalls
	f.headCalls++
	if idx < len(f.headErrSeq) && f.headErrSeq[idx] != nil {
		return storage.ObjectInfo{}, f.headErrSeq[idx]
	}
	if f.headErr != nil {
		return storage.ObjectInfo{}, f.headErr
	}
	return f.headInfo, nil
}

func (f *fakeStore) Copy(_ context.Context, srcBucket, srcKey, dstBucket, dstKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copyCalls = append(f.copyCalls, copyCall{srcBucket: srcBucket, srcKey: srcKey, dstBucket: dstBucket, dstKey: dstKey})
	if f.copyErr != nil {
		return f.copyErr
	}
	f.putObjectLocked(dstBucket, dstKey)
	return nil
}

func (f *fakeStore) Delete(_ context.Context, bucket, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteCalls = append(f.deleteCalls, deleteCall{bucket: bucket, key: key})
	if f.deleteErr != nil {
		return f.deleteErr
	}
	delete(f.objects, bucket+"/"+key)
	return nil
}

func (f *fakeStore) putObjectLocked(bucket, key string) {
	if f.objects == nil {
		f.objects = map[string]bool{}
	}
	f.objects[bucket+"/"+key] = true
}

// hasObject 供竞态测试断言桶里是否还存在某个对象。
func (f *fakeStore) hasObject(bucket, key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objects[bucket+"/"+key]
}

func (f *fakeStore) DeletePrefix(context.Context, string, string) error { return nil }

func (f *fakeStore) GetRange(_ context.Context, _ string, _ string, _, _ int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rangeCalls++
	return f.rangeBytes, f.rangeErr
}

func (f *fakeStore) GetObject(context.Context, string, string) (io.ReadCloser, error) {
	return nil, nil
}

func (f *fakeStore) PutObject(context.Context, string, string, io.Reader, int64, string) error {
	return nil
}

func (f *fakeStore) GetObjectText(_ context.Context, bucket, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.textCalls = append(f.textCalls, getTextCall{bucket: bucket, key: key})
	return f.text, f.textErr
}

// fakeFileRepo 是内存版 FileRepository：分配自增 ID、保存行、模拟条件更新。
type fakeFileRepo struct {
	mu         sync.Mutex
	nextID     uint
	stored     map[uint]models.File
	creates    []uint
	updates    []map[string]any
	videoCalls []videoCompleteCall

	pendingCounts map[uint]int64
	quotaBytes    map[uint]int64

	createErr error
	countErr  error
	sumErr    error
	updateErr error
	zeroRows  bool
	// 条件更新命中 0 行后，行实际变成了什么：
	// zeroRowsGone 表示已被 delete 软删（重查 ErrNotFound）；
	// zeroRowsState 表示仍在但状态变了（如另一个 complete 改成 ready、janitor 改成 rejected）。
	zeroRowsGone  bool
	zeroRowsState string

	// janitor 用：记录领取参数，默认没有过期行。
	claimCalls int
	claimLimit int
	claimErr   error

	// 元数据接口用：默认没有工单（返回 ErrNotFound）。
	transcode    *models.VideoTranscode
	transcodeErr error

	// 删除接口用：默认成功。
	deleteErr error

	// 头像绑定用：默认 1 行成功。
	attachRows  int64
	attachErr   error
	attachCalls int
	detachRows  int64
	detachErr   error
	detachCalls int
}

func newFakeFileRepo() *fakeFileRepo {
	return &fakeFileRepo{
		stored:        map[uint]models.File{},
		pendingCounts: map[uint]int64{},
		quotaBytes:    map[uint]int64{},
	}
}

func (r *fakeFileRepo) CreatePending(_ context.Context, file *models.File) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return r.createErr
	}
	r.nextID++
	file.ID = r.nextID
	file.Status = models.FileStatusPending
	r.stored[file.ID] = *file
	r.creates = append(r.creates, file.ID)
	return nil
}

// CreatePendingWithinQuota 按内存里的计数/配额模拟事务版插入：
// 复用 countErr/sumErr/createErr 注入，超限返回 repository.ErrQuotaExceeded。
func (r *fakeFileRepo) CreatePendingWithinQuota(_ context.Context, file *models.File, maxPending, maxQuotaBytes int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.countErr != nil {
		return r.countErr
	}
	if r.sumErr != nil {
		return r.sumErr
	}
	if r.pendingCounts[file.UserID] >= maxPending {
		return repository.ErrQuotaExceeded
	}
	if r.quotaBytes[file.UserID]+file.SizeBytes > maxQuotaBytes {
		return repository.ErrQuotaExceeded
	}
	if r.createErr != nil {
		return r.createErr
	}
	r.nextID++
	file.ID = r.nextID
	file.Status = models.FileStatusPending
	r.stored[file.ID] = *file
	r.creates = append(r.creates, file.ID)
	return nil
}

// applyZeroRowsLocked 模拟条件更新 0 行之后行的真实变化；调用方必须已持有 r.mu。
func (r *fakeFileRepo) applyZeroRowsLocked(id uint) {
	if r.zeroRowsGone {
		delete(r.stored, id)
		return
	}
	if r.zeroRowsState != "" {
		if f, ok := r.stored[id]; ok {
			f.Status = r.zeroRowsState
			r.stored[id] = f
		}
	}
}

func (r *fakeFileRepo) FindByIDAndUser(_ context.Context, id, userID uint) (*models.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	file, ok := r.stored[id]
	if !ok || file.UserID != userID || file.Status == models.FileStatusDeleted {
		return nil, repository.ErrNotFound
	}
	return &file, nil
}

// FindTranscodeByFileID 供 Meta 使用；默认没有工单。
func (r *fakeFileRepo) FindTranscodeByFileID(_ context.Context, id, _ uint) (*models.VideoTranscode, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.transcodeErr != nil {
		return nil, r.transcodeErr
	}
	if r.transcode == nil {
		return nil, repository.ErrNotFound
	}
	job := *r.transcode
	job.FileID = id
	return &job, nil
}

func (r *fakeFileRepo) CompleteIfPending(_ context.Context, id, userID uint, updates map[string]any) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateErr != nil {
		return 0, r.updateErr
	}
	r.updates = append(r.updates, updates)
	if r.zeroRows {
		r.applyZeroRowsLocked(id)
		return 0, nil
	}
	file, ok := r.stored[id]
	if !ok || file.UserID != userID || file.Status != models.FileStatusPending {
		return 0, nil
	}
	applyFileUpdates(&file, updates)
	r.stored[id] = file
	return 1, nil
}

func (r *fakeFileRepo) RejectIfPending(_ context.Context, id uint) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateErr != nil {
		return 0, r.updateErr
	}
	file, ok := r.stored[id]
	if !ok || file.Status != models.FileStatusPending {
		return 0, nil
	}
	file.Status = models.FileStatusRejected
	file.ExpiresAt = nil
	r.stored[id] = file
	return 1, nil
}

func (r *fakeFileRepo) DeleteIfUnused(context.Context, uint, uint) (int64, error) { return 0, nil }

// DeleteFile 模拟软删：打上 deleted 状态，之后 FindByIDAndUser 返回 ErrNotFound。
func (r *fakeFileRepo) DeleteFile(_ context.Context, id, userID uint) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deleteErr != nil {
		return r.deleteErr
	}
	file, ok := r.stored[id]
	if !ok || file.UserID != userID {
		return repository.ErrNotFound
	}
	file.Status = models.FileStatusDeleted
	r.stored[id] = file
	return nil
}

func (r *fakeFileRepo) AttachAvatar(context.Context, uint, uint) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attachCalls++
	return r.attachRows, r.attachErr
}

func (r *fakeFileRepo) DetachAvatar(context.Context, uint, uint) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.detachCalls++
	return r.detachRows, r.detachErr
}

type videoCompleteCall struct {
	id      uint
	userID  uint
	updates map[string]any
	job     *models.VideoTranscode
	outbox  *models.Outbox
}

// CompleteVideoIfPending 模拟事务：状态允许时一起记录三样，否则 0 行。
func (r *fakeFileRepo) CompleteVideoIfPending(_ context.Context, id, userID uint, updates map[string]any, job *models.VideoTranscode, outbox *models.Outbox) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateErr != nil {
		return 0, r.updateErr
	}
	r.videoCalls = append(r.videoCalls, videoCompleteCall{id: id, userID: userID, updates: updates, job: job, outbox: outbox})
	if r.zeroRows {
		r.applyZeroRowsLocked(id)
		return 0, nil
	}
	file, ok := r.stored[id]
	if !ok || file.UserID != userID || file.Status != models.FileStatusPending {
		return 0, nil
	}
	applyFileUpdates(&file, updates)
	r.stored[id] = file
	if job != nil {
		job.FileID = id
		job.ID = 1
	}
	return 1, nil
}

func (r *fakeFileRepo) SumQuotaBytes(_ context.Context, userID uint) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sumErr != nil {
		return 0, r.sumErr
	}
	return r.quotaBytes[userID], nil
}

func (r *fakeFileRepo) CountPending(_ context.Context, userID uint) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.countErr != nil {
		return 0, r.countErr
	}
	return r.pendingCounts[userID], nil
}

// ClaimExpiredPending 模拟 3.8 的原子领取：挑出过期 pending 的同时标 rejected、
// 清 expires_at，返回的行不会再被下一轮领到。并发互斥由仓储测试覆盖。
func (r *fakeFileRepo) ClaimExpiredPending(_ context.Context, now time.Time, limit int) ([]models.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimCalls++
	r.claimLimit = limit
	if r.claimErr != nil {
		return nil, r.claimErr
	}
	// 模拟事务内的批量 UPDATE 失败：整批不返回，也不标状态。
	if r.updateErr != nil {
		return nil, r.updateErr
	}

	files := make([]models.File, 0, len(r.stored))
	for _, f := range r.stored {
		if f.Status != models.FileStatusPending || f.ExpiresAt == nil || f.ExpiresAt.After(now) {
			continue
		}
		files = append(files, f)
	}
	// 先排序、再截断，最后才标记：标记会清空 expires_at，不能提前做。
	sort.Slice(files, func(i, j int) bool {
		if !files[i].ExpiresAt.Equal(*files[j].ExpiresAt) {
			return files[i].ExpiresAt.Before(*files[j].ExpiresAt)
		}
		return files[i].ID < files[j].ID
	})
	if limit > 0 && len(files) > limit {
		files = files[:limit]
	}
	for _, f := range files {
		f.Status = models.FileStatusRejected
		f.ExpiresAt = nil
		r.stored[f.ID] = f
	}
	return files, nil
}

func (r *fakeFileRepo) WithTx(*gorm.DB) repository.FileRepository { return r }

func (r *fakeFileRepo) CreateOutbox(context.Context, *models.Outbox) error { return nil }

func applyFileUpdates(file *models.File, updates map[string]any) {
	if v, ok := updates["status"].(string); ok {
		file.Status = v
	}
	if v, ok := updates["incoming_key"].(string); ok {
		file.IncomingKey = v
	}
	if v, ok := updates["final_key"].(string); ok {
		file.FinalKey = v
	}
	if v, ok := updates["final_bucket"].(string); ok {
		file.FinalBucket = v
	}
	if v, ok := updates["size_bytes"].(int64); ok {
		file.SizeBytes = v
	}
	if v, ok := updates["width"].(*int); ok {
		file.Width = v
	}
	if v, ok := updates["height"].(*int); ok {
		file.Height = v
	}
	if v, ok := updates["etag"].(string); ok {
		file.ETag = &v
	}
	if v, ok := updates["completed_at"].(time.Time); ok {
		file.CompletedAt = &v
	}
	if v, ok := updates["error_code"].(string); ok {
		file.ErrorCode = &v
	}
	if v, ok := updates["expires_at"]; ok {
		if v == nil {
			file.ExpiresAt = nil
		} else if tv, ok := v.(time.Time); ok {
			file.ExpiresAt = &tv
		}
	}
}

// seed 直接放入一行，用于 complete 场景（不需要经过 Presign）。
func (r *fakeFileRepo) seed(file models.File) uint {
	r.mu.Lock()
	defer r.mu.Unlock()
	if file.ID == 0 {
		r.nextID++
		file.ID = r.nextID
	} else if file.ID > r.nextID {
		r.nextID = file.ID
	}
	r.stored[file.ID] = file
	return file.ID
}

func testFileOptions() FileServiceOptions {
	return FileServiceOptions{
		PrivateBucket:      "private",
		PublicBucket:       "public",
		PresignTTL:         15 * time.Minute,
		PresignTTLVideo:    time.Hour,
		PendingTTL:         24 * time.Hour,
		SegmentURLTTL:      6 * time.Hour,
		MaxPendingPerUser:  20,
		UserQuotaBytes:     1 << 30,
		AvatarMaxBytes:     2 << 20,
		ImageMaxBytes:      10 << 20,
		VideoMaxBytes:      100 << 20,
		DocumentMaxBytes:   25 << 20,
		AvatarMaxDimension: 1024,
		ImageMaxDimension:  8192,
	}
}

func newFileService(repo *fakeFileRepo, store *fakeStore, opts FileServiceOptions) *FileService {
	return NewFileService(repo, store, opts)
}

// TestFileServicePresignAvatar 覆盖头像的完整落点：暂存 key、最终桶/key、TTL、响应头。
func TestFileServicePresignAvatar(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())

	before := time.Now()
	res, err := svc.Presign(context.Background(), 7, PresignInput{
		Purpose:     models.FilePurposeAvatar,
		Filename:    "me.png",
		ContentType: "image/png",
		SizeBytes:   1024,
	})
	after := time.Now()
	if err != nil {
		t.Fatalf("Presign() 失败: %v", err)
	}

	if res.FileID != 1 {
		t.Fatalf("file_id = %d，期望 1", res.FileID)
	}
	if res.Method != "PUT" {
		t.Fatalf("method = %q，期望 PUT", res.Method)
	}
	if got := res.Headers["Content-Type"]; got != "image/png" {
		t.Fatalf("headers.Content-Type = %q，期望 image/png", got)
	}
	wantURL := "https://signed.example/private/incoming/7/1"
	if res.UploadURL != wantURL {
		t.Fatalf("upload_url = %q，期望 %q", res.UploadURL, wantURL)
	}
	if res.ExpiresAt.Before(before.Add(15*time.Minute)) || res.ExpiresAt.After(after.Add(15*time.Minute+2*time.Second)) {
		t.Fatalf("expires_at = %v，期望约等于 now+15m", res.ExpiresAt)
	}

	file := repo.stored[1]
	if file.Status != models.FileStatusPending {
		t.Fatalf("status = %q，期望 pending", file.Status)
	}
	if file.UserID != 7 || file.Purpose != models.FilePurposeAvatar {
		t.Fatalf("user/purpose = %d/%q", file.UserID, file.Purpose)
	}
	if file.OriginalName != "me.png" {
		t.Fatalf("original_name = %q，期望 me.png", file.OriginalName)
	}
	if file.IncomingKey != "incoming/7/1" {
		t.Fatalf("incoming_key = %q，期望 incoming/7/1", file.IncomingKey)
	}
	if file.FinalBucket != "public" {
		t.Fatalf("final_bucket = %q，期望 public", file.FinalBucket)
	}
	if file.FinalKey != "avatars/7/1" {
		t.Fatalf("final_key = %q，期望 avatars/7/1", file.FinalKey)
	}
	if file.ExpiresAt == nil || file.ExpiresAt.Before(before.Add(24*time.Hour)) || file.ExpiresAt.After(after.Add(24*time.Hour+2*time.Second)) {
		t.Fatalf("expires_at 行字段 = %v，期望约等于 now+24h", file.ExpiresAt)
	}

	if len(store.presignPutCalls) != 1 {
		t.Fatalf("PresignPut 调用 %d 次，期望 1 次", len(store.presignPutCalls))
	}
	call := store.presignPutCalls[0]
	// size 是本次声明的 1024，不是头像类型上限 2 MiB。
	if call.bucket != "private" || call.key != "incoming/7/1" || call.contentType != "image/png" ||
		call.size != 1024 || call.ttl != 15*time.Minute {
		t.Fatalf("PresignPut 参数 = %+v", call)
	}
}

// TestFileServicePresignSignsDeclaredSize 5.8：参与签名的 Content-Length 必须等于
// 本次声明的 size_bytes。同一种类型声明多少就限多少，不能退化成类型全局上限，
// 否则「声明 1 KB、实传 2 MB」的配额绕过依然存在。
func TestFileServicePresignSignsDeclaredSize(t *testing.T) {
	const avatarMax = 2 << 20
	for _, size := range []int64{4000, 1 << 20, avatarMax} {
		t.Run(fmt.Sprintf("声明 %d 字节", size), func(t *testing.T) {
			repo := newFakeFileRepo()
			store := &fakeStore{}
			svc := newFileService(repo, store, testFileOptions())

			if _, err := svc.Presign(context.Background(), 7, PresignInput{
				Purpose: models.FilePurposeAvatar, Filename: "me.png",
				ContentType: "image/png", SizeBytes: size,
			}); err != nil {
				t.Fatalf("Presign() 失败: %v", err)
			}

			if len(store.presignPutCalls) != 1 {
				t.Fatalf("PresignPut 调用 = %d 次，期望 1", len(store.presignPutCalls))
			}
			got := store.presignPutCalls[0].size
			if got != size {
				t.Fatalf("签名的 Content-Length = %d，期望等于声明值 %d（类型上限 %d）", got, size, avatarMax)
			}
		})
	}
}

// TestFileServicePresignContentTypes 覆盖七种允许组合：上限、TTL、最终 key 前缀。
func TestFileServicePresignContentTypes(t *testing.T) {
	cases := []struct {
		name        string
		purpose     string
		contentType string
		maxBytes    int64
		ttl         time.Duration
		finalBucket string
		finalPrefix string
	}{
		{"avatar jpeg", models.FilePurposeAvatar, "image/jpeg", 2 << 20, 15 * time.Minute, "public", "avatars"},
		{"avatar png", models.FilePurposeAvatar, "image/png", 2 << 20, 15 * time.Minute, "public", "avatars"},
		{"avatar webp", models.FilePurposeAvatar, "image/webp", 2 << 20, 15 * time.Minute, "public", "avatars"},
		{"attachment image", models.FilePurposeAttachment, "image/webp", 10 << 20, 15 * time.Minute, "private", "files"},
		{"video mp4", models.FilePurposeAttachment, "video/mp4", 100 << 20, time.Hour, "private", "files"},
		{"video webm", models.FilePurposeAttachment, "video/webm", 100 << 20, time.Hour, "private", "files"},
		{"pdf", models.FilePurposeAttachment, "application/pdf", 25 << 20, 15 * time.Minute, "private", "files"},
		{"zip", models.FilePurposeAttachment, "application/zip", 25 << 20, 15 * time.Minute, "private", "files"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeFileRepo()
			store := &fakeStore{}
			svc := newFileService(repo, store, testFileOptions())

			res, err := svc.Presign(context.Background(), 3, PresignInput{
				Purpose:     tc.purpose,
				Filename:    "demo.bin",
				ContentType: tc.contentType,
				SizeBytes:   tc.maxBytes, // 边界值：恰好等于上限必须通过
			})
			if err != nil {
				t.Fatalf("Presign() 失败: %v", err)
			}
			if res.FileID != 1 {
				t.Fatalf("file_id = %d，期望 1", res.FileID)
			}

			file := repo.stored[1]
			if file.SizeBytes != tc.maxBytes {
				t.Fatalf("size_bytes = %d，期望 %d", file.SizeBytes, tc.maxBytes)
			}
			if file.FinalBucket != tc.finalBucket {
				t.Fatalf("final_bucket = %q，期望 %q", file.FinalBucket, tc.finalBucket)
			}
			wantKey := fmt.Sprintf("%s/3/1", tc.finalPrefix)
			if file.FinalKey != wantKey {
				t.Fatalf("final_key = %q，期望 %q", file.FinalKey, wantKey)
			}
			if len(store.presignPutCalls) != 1 {
				t.Fatalf("PresignPut 调用 = %+v，期望 1 次", store.presignPutCalls)
			}
			call := store.presignPutCalls[0]
			if call.ttl != tc.ttl || call.size != tc.maxBytes {
				t.Fatalf("PresignPut ttl/size = %v/%d，期望 %v/%d", call.ttl, call.size, tc.ttl, tc.maxBytes)
			}
		})
	}
}

// TestFileServicePresignRejectsInvalidInput 覆盖 purpose/类型/大小/文件名的拒绝路径。
func TestFileServicePresignRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name    string
		in      PresignInput
		wantErr error
	}{
		{
			name:    "未知 purpose",
			in:      PresignInput{Purpose: "audio", Filename: "a.mp3", ContentType: "image/png", SizeBytes: 10},
			wantErr: ErrInvalidInput,
		},
		{
			name:    "头像不允许视频",
			in:      PresignInput{Purpose: models.FilePurposeAvatar, Filename: "a.mp4", ContentType: "video/mp4", SizeBytes: 10},
			wantErr: ErrUnsupportedType,
		},
		{
			name:    "附件不允许 text/plain",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "a.txt", ContentType: "text/plain", SizeBytes: 10},
			wantErr: ErrUnsupportedType,
		},
		{
			name:    "类型必须小写精确匹配",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "IMAGE/PNG", SizeBytes: 10},
			wantErr: ErrUnsupportedType,
		},
		{
			name:    "类型不能带参数",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png; charset=utf-8", SizeBytes: 10},
			wantErr: ErrUnsupportedType,
		},
		{
			name:    "size 为 0",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: 0},
			wantErr: ErrInvalidInput,
		},
		{
			name:    "size 为负",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: -1},
			wantErr: ErrInvalidInput,
		},
		{
			name:    "空文件名",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "", ContentType: "image/png", SizeBytes: 10},
			wantErr: ErrInvalidInput,
		},
		{
			name:    "文件名只有 ..",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "..", ContentType: "image/png", SizeBytes: 10},
			wantErr: ErrInvalidInput,
		},
		{
			name:    "头像超 2 MiB",
			in:      PresignInput{Purpose: models.FilePurposeAvatar, Filename: "a.png", ContentType: "image/png", SizeBytes: 2<<20 + 1},
			wantErr: ErrFileTooLarge,
		},
		{
			name:    "视频超 100 MiB",
			in:      PresignInput{Purpose: models.FilePurposeAttachment, Filename: "a.mp4", ContentType: "video/mp4", SizeBytes: 100<<20 + 1},
			wantErr: ErrFileTooLarge,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeFileRepo()
			store := &fakeStore{}
			svc := newFileService(repo, store, testFileOptions())

			res, err := svc.Presign(context.Background(), 1, tc.in)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v，期望 %v", err, tc.wantErr)
			}
			if res != nil {
				t.Fatalf("失败时 result = %+v，期望 nil", res)
			}
			if len(repo.creates) != 0 {
				t.Fatalf("参数非法时不应写库，实际插入 %d 行", len(repo.creates))
			}
			if len(store.presignPutCalls) != 0 {
				t.Fatalf("参数非法时不应调用 PresignPut")
			}
		})
	}
}

// TestFileServicePresignSanitizesFilename 覆盖去路径、去控制字符、255 字节截断。
func TestFileServicePresignSanitizesFilename(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"去路径", "../etc/passwd", "passwd", false},
		{"去反斜杠路径", `..\..\evil.png`, "evil.png", false},
		{"去控制字符", "a\x00b\x1f.png", "ab.png", false},
		{"只有 ..", "..", "", true},
		{"空串", "", "", true},
		{"只有空白", "   ", "", true},
		{"超长 ASCII 截断", strings.Repeat("a", 300), strings.Repeat("a", 255), false},
		{"超长中文按 rune 截断", strings.Repeat("中", 100), strings.Repeat("中", 85), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeFileRepo()
			svc := newFileService(repo, &fakeStore{}, testFileOptions())

			_, err := svc.Presign(context.Background(), 1, PresignInput{
				Purpose:     models.FilePurposeAttachment,
				Filename:    tc.in,
				ContentType: "image/png",
				SizeBytes:   10,
			})
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("err = %v，期望 ErrInvalidInput", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Presign() 失败: %v", err)
			}
			file := repo.stored[1]
			if file.OriginalName != tc.want {
				t.Fatalf("original_name = %q，期望 %q", file.OriginalName, tc.want)
			}
			if len(file.OriginalName) > 255 {
				t.Fatalf("original_name 长度 %d 字节，超过 255", len(file.OriginalName))
			}
		})
	}
}

// TestFileServicePresignQuota 覆盖 pending 数上限与总配额边界。
func TestFileServicePresignQuota(t *testing.T) {
	base := func() (FileServiceOptions, *fakeFileRepo, *fakeStore) {
		opts := testFileOptions()
		opts.MaxPendingPerUser = 20
		opts.UserQuotaBytes = 1000
		return opts, newFakeFileRepo(), &fakeStore{}
	}

	t.Run("pending 数达到上限", func(t *testing.T) {
		opts, repo, store := base()
		repo.pendingCounts[1] = 20
		svc := newFileService(repo, store, opts)

		_, err := svc.Presign(context.Background(), 1, PresignInput{
			Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: 10,
		})
		if !errors.Is(err, ErrQuotaExceeded) {
			t.Fatalf("err = %v，期望 ErrQuotaExceeded", err)
		}
		if len(repo.creates) != 0 {
			t.Fatal("超过 pending 上限时不应写库")
		}
	})

	t.Run("pending 数上限前一个", func(t *testing.T) {
		opts, repo, store := base()
		repo.pendingCounts[1] = 19
		svc := newFileService(repo, store, opts)

		if _, err := svc.Presign(context.Background(), 1, PresignInput{
			Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: 10,
		}); err != nil {
			t.Fatalf("Presign() 失败: %v", err)
		}
	})

	t.Run("总配额恰好用完", func(t *testing.T) {
		opts, repo, store := base()
		repo.quotaBytes[1] = 900
		svc := newFileService(repo, store, opts)

		if _, err := svc.Presign(context.Background(), 1, PresignInput{
			Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: 100,
		}); err != nil {
			t.Fatalf("边界值应通过，实际: %v", err)
		}
	})

	t.Run("总配额超出 1 字节", func(t *testing.T) {
		opts, repo, store := base()
		repo.quotaBytes[1] = 900
		svc := newFileService(repo, store, opts)

		_, err := svc.Presign(context.Background(), 1, PresignInput{
			Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: 101,
		})
		if !errors.Is(err, ErrQuotaExceeded) {
			t.Fatalf("err = %v，期望 ErrQuotaExceeded", err)
		}
		if len(repo.creates) != 0 {
			t.Fatal("超过配额时不应写库")
		}
	})
}

// TestFileServicePresignFailures 覆盖依赖失败时错误向外传播、且不继续下一步。
func TestFileServicePresignFailures(t *testing.T) {
	input := PresignInput{
		Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: 10,
	}

	t.Run("CountPending 失败", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.countErr = errors.New("db down")
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		if _, err := svc.Presign(context.Background(), 1, input); !errors.Is(err, repo.countErr) {
			t.Fatalf("err = %v，期望透传数据库错误", err)
		}
	})

	t.Run("SumQuotaBytes 失败", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.sumErr = errors.New("db down")
		svc := newFileService(repo, &fakeStore{}, testFileOptions())

		if _, err := svc.Presign(context.Background(), 1, input); !errors.Is(err, repo.sumErr) {
			t.Fatalf("err = %v，期望透传数据库错误", err)
		}
	})

	t.Run("CreatePending 失败", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.createErr = errors.New("insert failed")
		store := &fakeStore{}
		svc := newFileService(repo, store, testFileOptions())

		if _, err := svc.Presign(context.Background(), 1, input); !errors.Is(err, repo.createErr) {
			t.Fatalf("err = %v，期望透传数据库错误", err)
		}
		if len(store.presignPutCalls) != 0 {
			t.Fatal("插入失败后不应调用 PresignPut")
		}
	})

	t.Run("key 条件更新命中 0 行", func(t *testing.T) {
		repo := newFakeFileRepo()
		repo.zeroRows = true
		store := &fakeStore{}
		svc := newFileService(repo, store, testFileOptions())

		if _, err := svc.Presign(context.Background(), 1, input); err == nil {
			t.Fatal("条件更新 0 行应返回错误")
		}
		if len(store.presignPutCalls) != 0 {
			t.Fatal("key 未落库时不应调用 PresignPut")
		}
	})

	t.Run("PresignPut 失败", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{presignPutErr: storage.ErrDisabled}
		svc := newFileService(repo, store, testFileOptions())

		res, err := svc.Presign(context.Background(), 1, input)
		if !errors.Is(err, storage.ErrDisabled) {
			t.Fatalf("err = %v，期望透传 storage.ErrDisabled", err)
		}
		if res != nil {
			t.Fatalf("失败时 result = %+v，期望 nil", res)
		}
	})
}

// TestFileServicePresignScopesKeysPerUser 保证不同用户的 incoming/final key 不共享。
func TestFileServicePresignScopesKeysPerUser(t *testing.T) {
	repo := newFakeFileRepo()
	svc := newFileService(repo, &fakeStore{}, testFileOptions())

	input := PresignInput{
		Purpose: models.FilePurposeAttachment, Filename: "a.png", ContentType: "image/png", SizeBytes: 10,
	}
	if _, err := svc.Presign(context.Background(), 7, input); err != nil {
		t.Fatalf("用户 7 Presign() 失败: %v", err)
	}
	if _, err := svc.Presign(context.Background(), 9, input); err != nil {
		t.Fatalf("用户 9 Presign() 失败: %v", err)
	}

	if got := repo.stored[1].IncomingKey; got != "incoming/7/1" {
		t.Fatalf("用户 7 incoming_key = %q", got)
	}
	if got := repo.stored[2].IncomingKey; got != "incoming/9/2" {
		t.Fatalf("用户 9 incoming_key = %q", got)
	}
	if repo.stored[1].FinalKey == repo.stored[2].FinalKey {
		t.Fatal("不同用户的 final_key 不应相同")
	}
}

// ---------------------------------------------------------------------------
// 第 5 组：complete 校验链与定稿
// ---------------------------------------------------------------------------

func encodedPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

func pendingAvatar(userID uint) models.File {
	expires := time.Now().Add(time.Hour)
	return models.File{
		ID:           42,
		UserID:       userID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusPending,
		IncomingKey:  fmt.Sprintf("incoming/%d/42", userID),
		FinalBucket:  "public",
		FinalKey:     fmt.Sprintf("avatars/%d/42", userID),
		OriginalName: "me.png",
		ContentType:  "image/png",
		SizeBytes:    524288,
		ExpiresAt:    &expires,
	}
}

// TestFileServiceCompleteImage 覆盖头像 happy path：HEAD→Range→DecodeConfig→Copy→ready。
func TestFileServiceCompleteImage(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())

	data := encodedPNG(t, 1, 1)
	file := pendingAvatar(7)
	repo.seed(file)
	store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png", ETag: "etag-1"}
	store.rangeBytes = data

	res, err := svc.Complete(context.Background(), 7, 42)
	if err != nil {
		t.Fatalf("Complete() 失败: %v", err)
	}

	if res.FileID != 42 || res.Status != models.FileStatusReady || res.Purpose != models.FilePurposeAvatar {
		t.Fatalf("result = %+v", res)
	}
	if res.SizeBytes != int64(len(data)) {
		t.Fatalf("size_bytes = %d，期望 %d", res.SizeBytes, len(data))
	}
	if res.Width == nil || *res.Width != 1 || res.Height == nil || *res.Height != 1 {
		t.Fatalf("width/height = %v/%v，期望 1/1", res.Width, res.Height)
	}
	if res.HLSStatus != nil {
		t.Fatalf("非视频 hls_status 应为 nil，实际 %v", *res.HLSStatus)
	}
	if res.Filename != "me.png" || res.ContentType != "image/png" {
		t.Fatalf("filename/content_type = %q/%q", res.Filename, res.ContentType)
	}

	stored := repo.stored[42]
	if stored.Status != models.FileStatusReady {
		t.Fatalf("status = %q，期望 ready", stored.Status)
	}
	if stored.ETag == nil || *stored.ETag != "etag-1" {
		t.Fatalf("etag = %v，期望 etag-1", stored.ETag)
	}
	if stored.Width == nil || *stored.Width != 1 || stored.Height == nil || *stored.Height != 1 {
		t.Fatalf("入库 width/height = %v/%v", stored.Width, stored.Height)
	}
	if stored.CompletedAt == nil {
		t.Fatal("completed_at 未写入")
	}
	if stored.ExpiresAt != nil {
		t.Fatalf("expires_at = %v，ready 后应为 nil", stored.ExpiresAt)
	}

	if len(store.copyCalls) != 1 {
		t.Fatalf("Copy 调用 %d 次，期望 1 次", len(store.copyCalls))
	}
	cp := store.copyCalls[0]
	if cp.srcBucket != "private" || cp.srcKey != "incoming/7/42" ||
		cp.dstBucket != "public" || cp.dstKey != "avatars/7/42" {
		t.Fatalf("Copy 参数 = %+v", cp)
	}
	if len(store.deleteCalls) != 1 || store.deleteCalls[0].bucket != "private" ||
		store.deleteCalls[0].key != "incoming/7/42" {
		t.Fatalf("Delete 调用 = %+v，期望只删暂存", store.deleteCalls)
	}
	if store.headCalls != 1 || store.rangeCalls != 1 {
		t.Fatalf("HEAD/Range 调用 = %d/%d，期望 1/1", store.headCalls, store.rangeCalls)
	}
	if len(repo.videoCalls) != 0 {
		t.Fatalf("非视频不应写转码工单/outbox，实际 %d 次", len(repo.videoCalls))
	}
}

// TestFileServiceCompleteIdempotent 已 ready 时直接返回元数据，不碰存储。
func TestFileServiceCompleteIdempotent(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())

	file := pendingAvatar(7)
	file.Status = models.FileStatusReady
	file.ExpiresAt = nil
	repo.seed(file)

	res, err := svc.Complete(context.Background(), 7, 42)
	if err != nil {
		t.Fatalf("Complete() 失败: %v", err)
	}
	if res.Status != models.FileStatusReady || res.FileID != 42 {
		t.Fatalf("result = %+v", res)
	}
	if store.headCalls != 0 || len(store.copyCalls) != 0 || len(store.deleteCalls) != 0 {
		t.Fatalf("幂等路径不应调用存储: head=%d copy=%d delete=%d",
			store.headCalls, len(store.copyCalls), len(store.deleteCalls))
	}
}

// TestFileServiceCompleteInvalidStatus rejected 返回 409 语义错误；
// deleted 走软删，查询直接 ErrNotFound（对外 404），与真实仓储一致。
func TestFileServiceCompleteInvalidStatus(t *testing.T) {
	cases := []struct {
		status  string
		wantErr error
	}{
		{models.FileStatusRejected, ErrInvalidStatus},
		{models.FileStatusDeleted, repository.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			repo := newFakeFileRepo()
			store := &fakeStore{}
			svc := newFileService(repo, store, testFileOptions())

			file := pendingAvatar(7)
			file.Status = tc.status
			repo.seed(file)

			_, err := svc.Complete(context.Background(), 7, 42)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v，期望 %v", err, tc.wantErr)
			}
			if store.headCalls != 0 {
				t.Fatal("状态不符时不应访问存储")
			}
		})
	}
}

// TestFileServiceCompleteExpired 过期先标 rejected、删暂存，再返回冲突。
func TestFileServiceCompleteExpired(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())

	file := pendingAvatar(7)
	past := time.Now().Add(-time.Minute)
	file.ExpiresAt = &past
	repo.seed(file)

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("err = %v，期望 ErrInvalidStatus", err)
	}
	stored := repo.stored[42]
	if stored.Status != models.FileStatusRejected {
		t.Fatalf("status = %q，期望 rejected", stored.Status)
	}
	if stored.ErrorCode == nil || *stored.ErrorCode != "expired" {
		t.Fatalf("error_code = %v，期望 expired", stored.ErrorCode)
	}
	if store.headCalls != 0 {
		t.Fatal("过期后不应再 HEAD")
	}
	if len(store.deleteCalls) != 1 || store.deleteCalls[0].key != "incoming/7/42" {
		t.Fatalf("Delete = %+v，期望删暂存", store.deleteCalls)
	}
}

// TestFileServiceCompleteObjectMissing HEAD 连续 404 三次后返回 ErrObjectMissing，行保持 pending。
func TestFileServiceCompleteObjectMissing(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{headErrSeq: []error{storage.ErrNotFound, storage.ErrNotFound, storage.ErrNotFound}}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, ErrObjectMissing) {
		t.Fatalf("err = %v，期望 ErrObjectMissing", err)
	}
	if store.headCalls != 3 {
		t.Fatalf("HEAD 调用 %d 次，期望 3 次", store.headCalls)
	}
	if got := repo.stored[42].Status; got != models.FileStatusPending {
		t.Fatalf("status = %q，期望保持 pending", got)
	}
	if len(store.deleteCalls) != 0 {
		t.Fatal("对象不存在时不应删除任何对象")
	}
}

// TestFileServiceCompleteSize 覆盖实际大小为 0、超类型上限、超声明值。
func TestFileServiceCompleteSize(t *testing.T) {
	cases := []struct {
		name        string
		size        int64
		declared    int64
		contentType string
	}{
		{"实际大小为 0", 0, 524288, "image/png"},
		{"超过类型上限", 2<<20 + 1, 3 << 20, "image/png"},
		{"超过声明值", 200, 100, "image/png"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeFileRepo()
			store := &fakeStore{}
			svc := newFileService(repo, store, testFileOptions())

			file := pendingAvatar(7)
			file.SizeBytes = tc.declared
			file.ContentType = tc.contentType
			repo.seed(file)
			store.headInfo = storage.ObjectInfo{Size: tc.size, ContentType: tc.contentType}

			_, err := svc.Complete(context.Background(), 7, 42)
			if !errors.Is(err, ErrFileTooLarge) {
				t.Fatalf("err = %v，期望 ErrFileTooLarge", err)
			}
			stored := repo.stored[42]
			if stored.Status != models.FileStatusRejected {
				t.Fatalf("status = %q，期望 rejected", stored.Status)
			}
			if stored.ErrorCode == nil || *stored.ErrorCode != "size" {
				t.Fatalf("error_code = %v，期望 size", stored.ErrorCode)
			}
			if len(store.copyCalls) != 0 {
				t.Fatal("大小不符时不应复制")
			}
		})
	}
}

// TestFileServiceCompleteContentTypeMismatch HEAD 的类型与声明不一致。
func TestFileServiceCompleteContentTypeMismatch(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))

	store.headInfo = storage.ObjectInfo{Size: 100, ContentType: "image/jpeg"}

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("err = %v，期望 ErrUnsupportedType", err)
	}
	if store.rangeCalls != 0 {
		t.Fatal("类型已在 HEAD 阶段不符时不应再读前缀")
	}
	if got := repo.stored[42].Status; got != models.FileStatusRejected {
		t.Fatalf("status = %q，期望 rejected", got)
	}
}

// TestFileServiceCompleteMagicMismatch 声明 image/png，实际是 HTML。
func TestFileServiceCompleteMagicMismatch(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))

	html := []byte("<!DOCTYPE html><html><body>hi</body></html>")
	store.headInfo = storage.ObjectInfo{Size: int64(len(html)), ContentType: "image/png"}
	store.rangeBytes = html

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("err = %v，期望 ErrUnsupportedType", err)
	}
	if len(store.copyCalls) != 0 {
		t.Fatal("伪装类型不应复制到最终 key")
	}
	stored := repo.stored[42]
	if stored.Status != models.FileStatusRejected || stored.ErrorCode == nil || *stored.ErrorCode != "magic" {
		t.Fatalf("status/error_code = %q/%v", stored.Status, stored.ErrorCode)
	}
}

// TestFileServiceCompleteRejectsAudioOnlyContainer 5.9：m4a / HEIC 等有 ftyp
// 但没有视频流的容器，必须在 complete 阶段 415，不能入队后才 no_video_stream。
func TestFileServiceCompleteRejectsAudioOnlyContainer(t *testing.T) {
	t.Run("m4a 冒充 mp4", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{}
		svc := newFileService(repo, store, testFileOptions())
		repo.seed(pendingVideo(7))

		prefix := ftypPrefix("M4A ")
		store.headInfo = storage.ObjectInfo{Size: int64(len(prefix)), ContentType: "video/mp4", ETag: "etag-a"}
		store.rangeBytes = prefix

		_, err := svc.Complete(context.Background(), 7, 42)
		if !errors.Is(err, ErrUnsupportedType) {
			t.Fatalf("err = %v，期望 ErrUnsupportedType", err)
		}
		if len(repo.videoCalls) != 0 {
			t.Fatalf("不应入队：videoCalls=%d", len(repo.videoCalls))
		}
		if len(store.copyCalls) != 0 {
			t.Fatalf("不应复制正式对象：%+v", store.copyCalls)
		}
		stored := repo.stored[42]
		if stored.Status != models.FileStatusRejected ||
			stored.ErrorCode == nil || *stored.ErrorCode != "magic" {
			t.Fatalf("status/error_code = %q/%v，期望 rejected/magic", stored.Status, stored.ErrorCode)
		}
	})

	t.Run("heic 冒充 png", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{}
		svc := newFileService(repo, store, testFileOptions())
		repo.seed(pendingAvatar(7))

		prefix := ftypPrefix("heic")
		store.headInfo = storage.ObjectInfo{Size: int64(len(prefix)), ContentType: "image/png", ETag: "etag-h"}
		store.rangeBytes = prefix

		_, err := svc.Complete(context.Background(), 7, 42)
		if !errors.Is(err, ErrUnsupportedType) {
			t.Fatalf("err = %v，期望 ErrUnsupportedType", err)
		}
		if len(store.copyCalls) != 0 {
			t.Fatalf("不应复制正式对象：%+v", store.copyCalls)
		}
		stored := repo.stored[42]
		if stored.Status != models.FileStatusRejected ||
			stored.ErrorCode == nil || *stored.ErrorCode != "magic" {
			t.Fatalf("status/error_code = %q/%v，期望 rejected/magic", stored.Status, stored.ErrorCode)
		}
	})
}

// TestFileServiceCompleteImageDimension 头像每边 1024、通用图片 8192，只读头部判断。
func TestFileServiceCompleteImageDimension(t *testing.T) {
	t.Run("头像 2048x2048 超限", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{}
		svc := newFileService(repo, store, testFileOptions())
		repo.seed(pendingAvatar(7))

		data := encodedPNG(t, 2048, 2048)
		store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png"}
		store.rangeBytes = data

		_, err := svc.Complete(context.Background(), 7, 42)
		if !errors.Is(err, ErrFileTooLarge) {
			t.Fatalf("err = %v，期望 ErrFileTooLarge", err)
		}
		if got := repo.stored[42].Status; got != models.FileStatusRejected {
			t.Fatalf("status = %q，期望 rejected", got)
		}
	})

	t.Run("通用图片 9000x1 超限", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{}
		svc := newFileService(repo, store, testFileOptions())

		file := pendingAvatar(7)
		file.Purpose = models.FilePurposeAttachment
		file.FinalBucket = "private"
		file.FinalKey = "files/7/42"
		file.SizeBytes = 10 << 20
		repo.seed(file)

		data := encodedPNG(t, 9000, 1)
		store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png"}
		store.rangeBytes = data

		_, err := svc.Complete(context.Background(), 7, 42)
		if !errors.Is(err, ErrFileTooLarge) {
			t.Fatalf("err = %v，期望 ErrFileTooLarge", err)
		}
	})
}

// TestFileServiceCompleteCopyFailure 复制失败时行保持 pending，不改库、不删暂存。
func TestFileServiceCompleteCopyFailure(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))

	data := encodedPNG(t, 1, 1)
	store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png"}
	store.rangeBytes = data
	store.copyErr = errors.New("copy failed")

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, store.copyErr) {
		t.Fatalf("err = %v，期望透传复制错误", err)
	}
	if got := repo.stored[42].Status; got != models.FileStatusPending {
		t.Fatalf("status = %q，期望保持 pending", got)
	}
	if len(repo.updates) != 0 {
		t.Fatal("复制失败时不应更新数据库")
	}
	if len(store.deleteCalls) != 0 {
		t.Fatal("复制失败时不应删除对象")
	}
}

// TestFileServiceCompleteDBFailureRollback 复制成功但 DB 失败：删最终对象，行保持 pending。
func TestFileServiceCompleteDBFailureRollback(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))
	repo.updateErr = errors.New("db down")

	data := encodedPNG(t, 1, 1)
	store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png"}
	store.rangeBytes = data

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, repo.updateErr) {
		t.Fatalf("err = %v，期望透传数据库错误", err)
	}
	if got := repo.stored[42].Status; got != models.FileStatusPending {
		t.Fatalf("status = %q，期望保持 pending", got)
	}
	if len(store.deleteCalls) != 1 || store.deleteCalls[0].bucket != "public" ||
		store.deleteCalls[0].key != "avatars/7/42" {
		t.Fatalf("Delete = %+v，期望只删最终对象", store.deleteCalls)
	}
}

// TestFileServiceCompleteRaceLostToComplete 条件更新 0 行、行已是 ready：
// 对手是另一个 complete，final key 属于赢家，不能删。
func TestFileServiceCompleteRaceLostToComplete(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))
	repo.zeroRows = true
	repo.zeroRowsState = models.FileStatusReady

	data := encodedPNG(t, 1, 1)
	store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png"}
	store.rangeBytes = data

	res, err := svc.Complete(context.Background(), 7, 42)
	if err != nil {
		t.Fatalf("对手已完成时应幂等返回，实际: %v", err)
	}
	if res.Status != models.FileStatusReady {
		t.Fatalf("status = %q，期望 ready", res.Status)
	}
	if len(store.deleteCalls) != 0 {
		t.Fatalf("对手是 complete 时不应删任何对象，实际 %+v", store.deleteCalls)
	}
	if !store.hasObject("public", "avatars/7/42") {
		t.Fatal("赢家的正式对象不应被删")
	}
}

// TestFileServiceCompleteRaceLostToDelete 条件更新 0 行、行已被 delete 软删：
// complete 必须删掉自己刚复制的正式对象，保证「DB 无行 ⇒ 桶里无残留」。
func TestFileServiceCompleteRaceLostToDelete(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))
	repo.zeroRows = true
	repo.zeroRowsGone = true

	data := encodedPNG(t, 1, 1)
	store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png"}
	store.rangeBytes = data

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("err = %v，期望 ErrInvalidStatus", err)
	}
	if store.hasObject("public", "avatars/7/42") {
		t.Fatal("记录已被删除，正式对象却残留在桶里")
	}
	if len(store.deleteCalls) != 1 ||
		store.deleteCalls[0].bucket != "public" || store.deleteCalls[0].key != "avatars/7/42" {
		t.Fatalf("Delete 调用 = %+v，期望只删正式对象", store.deleteCalls)
	}
}

// TestFileServiceCompleteRaceLostToJanitor 行被 janitor 标成 rejected：
// 同样没有任何记录会指向 final key，complete 要删掉自己复制的对象。
func TestFileServiceCompleteRaceLostToJanitor(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))
	repo.zeroRows = true
	repo.zeroRowsState = models.FileStatusRejected

	data := encodedPNG(t, 1, 1)
	store.headInfo = storage.ObjectInfo{Size: int64(len(data)), ContentType: "image/png"}
	store.rangeBytes = data

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("err = %v，期望 ErrInvalidStatus", err)
	}
	if store.hasObject("public", "avatars/7/42") {
		t.Fatal("记录已是 rejected，正式对象却残留在桶里")
	}
}

// TestFileServiceCompleteNotOwner 非本人按不存在处理，不访问存储。
func TestFileServiceCompleteNotOwner(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingAvatar(7))

	_, err := svc.Complete(context.Background(), 9, 42)
	if !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("err = %v，期望 repository.ErrNotFound", err)
	}
	if store.headCalls != 0 {
		t.Fatal("非本人不应访问存储")
	}
}

// TestDetectMIME 覆盖允许类型的文件头，以及常见伪装。
func TestDetectMIME(t *testing.T) {
	cases := []struct {
		name   string
		prefix []byte
		want   string
	}{
		{"jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0}, "image/jpeg"},
		{"png", []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "image/png"},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), "image/webp"},
		{"mp4 isom", ftypPrefix("isom"), "video/mp4"},
		{"mp4 mp42", ftypPrefix("mp42"), "video/mp4"},
		{"mp4 avc1", ftypPrefix("avc1"), "video/mp4"},
		// 5.9：ftyp 是所有 ISO-BMFF 容器的公共头，不能一律当视频。
		{"m4a", ftypPrefix("M4A "), "audio/mp4"},
		{"m4b", ftypPrefix("M4B "), "audio/mp4"},
		{"heic", ftypPrefix("heic"), "image/heic"},
		{"heix", ftypPrefix("heix"), "image/heic"},
		{"avif", ftypPrefix("avif"), "image/avif"},
		// 未知 brand 保持旧行为当视频，避免误伤 3gp 等合法容器。
		{"unknown brand 3gp4", ftypPrefix("3gp4"), "video/mp4"},
		{"webm", []byte{0x1A, 0x45, 0xDF, 0xA3, 0x01, 0x00, 0x00, 0x00}, "video/webm"},
		{"pdf", []byte("%PDF-1.7\n"), "application/pdf"},
		{"zip", []byte("PK\x03\x04"), "application/zip"},
		{"empty zip", []byte("PK\x05\x06"), "application/zip"},
		{"spanned zip", []byte("PK\x07\x08"), "application/zip"},
		{"html", []byte("<!DOCTYPE html><html>"), "text/html"},
		{"svg", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`), "text/xml"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectMIME(tc.prefix); got != tc.want {
				t.Fatalf("detectMIME() = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 第 5.6 组：视频 complete 三表入队
// ---------------------------------------------------------------------------

func pendingVideo(userID uint) models.File {
	expires := time.Now().Add(time.Hour)
	return models.File{
		ID:           42,
		UserID:       userID,
		Purpose:      models.FilePurposeAttachment,
		Status:       models.FileStatusPending,
		IncomingKey:  fmt.Sprintf("incoming/%d/42", userID),
		FinalBucket:  "private",
		FinalKey:     fmt.Sprintf("files/%d/42", userID),
		OriginalName: "demo.mp4",
		ContentType:  "video/mp4",
		SizeBytes:    10 << 20,
		ExpiresAt:    &expires,
	}
}

// ftypPrefix 构造 ISO-BMFF 头部：4 字节 box 长度 + "ftyp" + 4 字节 major brand。
func ftypPrefix(brand string) []byte {
	return []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', brand[0], brand[1], brand[2], brand[3]}
}

func mp4Prefix() []byte {
	return ftypPrefix("isom")
}

// TestFileServiceCompleteVideoEnqueues 视频走三表事务，并返回 hls_status=queued。
func TestFileServiceCompleteVideoEnqueues(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingVideo(7))

	prefix := mp4Prefix()
	store.headInfo = storage.ObjectInfo{Size: int64(len(prefix)), ContentType: "video/mp4", ETag: "etag-v"}
	store.rangeBytes = prefix

	res, err := svc.Complete(context.Background(), 7, 42)
	if err != nil {
		t.Fatalf("Complete() 失败: %v", err)
	}
	if res.Status != models.FileStatusReady || res.HLSStatus == nil ||
		*res.HLSStatus != models.TranscodeStatusQueued {
		t.Fatalf("result = %+v / hls_status=%v", res, res.HLSStatus)
	}
	if got := repo.stored[42].Status; got != models.FileStatusReady {
		t.Fatalf("status = %q，期望 ready", got)
	}

	if len(repo.videoCalls) != 1 {
		t.Fatalf("事务调用 %d 次，期望 1 次", len(repo.videoCalls))
	}
	if len(repo.updates) != 0 {
		t.Fatal("视频不应再走单表 CompleteIfPending")
	}

	call := repo.videoCalls[0]
	if call.id != 42 || call.userID != 7 {
		t.Fatalf("事务参数 id/user = %d/%d", call.id, call.userID)
	}
	if call.job == nil {
		t.Fatal("没有构造转码工单")
	}
	if call.job.FileID != 42 {
		t.Fatalf("job.file_id = %d，期望 42", call.job.FileID)
	}
	if call.job.Status != models.TranscodeStatusQueued || call.job.MaxAttempts != 3 {
		t.Fatalf("job = %+v", call.job)
	}
	if call.job.NextRunAt.IsZero() {
		t.Fatal("job.next_run_at 未设置")
	}

	if call.outbox == nil {
		t.Fatal("没有构造 outbox")
	}
	if call.outbox.Topic != transcodeTopic {
		t.Fatalf("topic = %q，期望 %q", call.outbox.Topic, transcodeTopic)
	}
	if call.outbox.PartitionKey != "42" {
		t.Fatalf("partition_key = %q，期望 42", call.outbox.PartitionKey)
	}
	if call.outbox.AvailableAt.IsZero() {
		t.Fatal("outbox.available_at 未设置")
	}
	var payload map[string]any
	if err := json.Unmarshal(call.outbox.Payload, &payload); err != nil {
		t.Fatalf("payload 不是合法 JSON: %v", err)
	}
	if payload["file_id"] != float64(42) {
		t.Fatalf("payload.file_id = %v，期望 42", payload["file_id"])
	}

	if len(store.copyCalls) != 1 || store.copyCalls[0].dstKey != "files/7/42" {
		t.Fatalf("Copy = %+v", store.copyCalls)
	}
	if len(store.deleteCalls) != 1 || store.deleteCalls[0].key != "incoming/7/42" {
		t.Fatalf("Delete = %+v，期望只删暂存", store.deleteCalls)
	}
}

// TestFileServiceCompleteVideoDBFailure 事务失败回滚：行保持 pending、删最终对象、不入队。
func TestFileServiceCompleteVideoDBFailure(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingVideo(7))
	repo.updateErr = errors.New("db down")

	prefix := mp4Prefix()
	store.headInfo = storage.ObjectInfo{Size: int64(len(prefix)), ContentType: "video/mp4"}
	store.rangeBytes = prefix

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, repo.updateErr) {
		t.Fatalf("err = %v，期望透传数据库错误", err)
	}
	if got := repo.stored[42].Status; got != models.FileStatusPending {
		t.Fatalf("status = %q，期望保持 pending", got)
	}
	if len(store.deleteCalls) != 1 || store.deleteCalls[0].bucket != "private" ||
		store.deleteCalls[0].key != "files/7/42" {
		t.Fatalf("Delete = %+v，期望只删最终对象", store.deleteCalls)
	}
}

// TestFileServiceCompleteVideoRaceLostToDelete 视频事务命中 0 行且行已被删：
// 和普通文件一样，要删掉自己复制出的最终对象，不留无主文件。
func TestFileServiceCompleteVideoRaceLostToDelete(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{}
	svc := newFileService(repo, store, testFileOptions())
	repo.seed(pendingVideo(7))
	repo.zeroRows = true
	repo.zeroRowsGone = true

	prefix := mp4Prefix()
	store.headInfo = storage.ObjectInfo{Size: int64(len(prefix)), ContentType: "video/mp4"}
	store.rangeBytes = prefix

	_, err := svc.Complete(context.Background(), 7, 42)
	if !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("err = %v，期望 ErrInvalidStatus", err)
	}
	if store.hasObject("private", "files/7/42") {
		t.Fatal("记录已被删除，最终对象却残留在桶里")
	}
	if len(store.deleteCalls) != 1 || store.deleteCalls[0].bucket != "private" ||
		store.deleteCalls[0].key != "files/7/42" {
		t.Fatalf("Delete = %+v，期望只删最终对象", store.deleteCalls)
	}
}

// TestFileServiceHLSManifest 覆盖 manifest 改写：切片签名、注释保留、TTL 与桶。
func TestFileServiceHLSManifest(t *testing.T) {
	repo := newFakeFileRepo()
	store := &fakeStore{
		text: "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n" +
			"#EXTINF:6.0,\nseg_00000.ts\n#EXTINF:4.0,\nseg_00001.ts\n#EXT-X-ENDLIST\n",
	}
	svc := newFileService(repo, store, testFileOptions())
	repo.transcode = &models.VideoTranscode{
		Status:      models.TranscodeStatusReady,
		HLSPrefix:   strPtr("hls/7/42"),
		PlaylistKey: strPtr("hls/7/42/index.m3u8"),
	}

	got, err := svc.HLSManifest(context.Background(), 7, 42)
	if err != nil {
		t.Fatalf("HLSManifest() 失败: %v", err)
	}

	want := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:6\n" +
		"#EXTINF:6.0,\nhttps://signed.example/private/hls/7/42/seg_00000.ts\n" +
		"#EXTINF:4.0,\nhttps://signed.example/private/hls/7/42/seg_00001.ts\n" +
		"#EXT-X-ENDLIST\n"
	if got != want {
		t.Fatalf("manifest = %q，期望 %q", got, want)
	}

	if len(store.textCalls) != 1 || store.textCalls[0].bucket != "private" ||
		store.textCalls[0].key != "hls/7/42/index.m3u8" {
		t.Fatalf("GetObjectText = %+v，期望读取私有 manifest", store.textCalls)
	}
	if len(store.presignGetCalls) != 2 {
		t.Fatalf("PresignGet 调用 %d 次，期望 2 次", len(store.presignGetCalls))
	}
	for _, call := range store.presignGetCalls {
		if call.bucket != "private" || call.ttl != 6*time.Hour {
			t.Fatalf("PresignGet = %+v，期望 private/6h", call)
		}
	}
}

// TestFileServiceHLSManifestStatus 非 ready 状态与不存在的文件分别返回哨兵错误。
func TestFileServiceHLSManifestStatus(t *testing.T) {
	tests := []struct {
		name    string
		status  string
		repoErr error
		wantErr error
	}{
		{name: "queue 中", status: models.TranscodeStatusQueued, wantErr: ErrTranscodeNotReady},
		{name: "processing", status: models.TranscodeStatusProcessing, wantErr: ErrTranscodeNotReady},
		{name: "failed", status: models.TranscodeStatusFailed, wantErr: ErrTranscodeFailed},
		{name: "没有工单", repoErr: repository.ErrNotFound, wantErr: repository.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeFileRepo()
			store := &fakeStore{}
			svc := newFileService(repo, store, testFileOptions())
			repo.transcodeErr = tt.repoErr
			if tt.status != "" {
				repo.transcode = &models.VideoTranscode{
					Status:      tt.status,
					HLSPrefix:   strPtr("hls/7/42"),
					PlaylistKey: strPtr("hls/7/42/index.m3u8"),
				}
			}

			_, err := svc.HLSManifest(context.Background(), 7, 42)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v，期望 %v", err, tt.wantErr)
			}
			if len(store.textCalls) != 0 || len(store.presignGetCalls) != 0 {
				t.Fatalf("非 ready 不应访问存储：text=%+v presign=%+v",
					store.textCalls, store.presignGetCalls)
			}
		})
	}
}

// TestFileServiceHLSManifestRejectsIllegalLines 恶意 manifest 整体拒绝，不签名任何切片。
func TestFileServiceHLSManifestRejectsIllegalLines(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{name: "绝对 URL", text: "#EXTM3U\nhttps://evil.example/seg_00000.ts\n"},
		{name: "路径穿越", text: "#EXTM3U\n../other/seg_00000.ts\n"},
		{name: "文件名不合规", text: "#EXTM3U\nseg_1.ts\n"},
		{name: "标签带 URI", text: "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"https://evil\"\nseg_00000.ts\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newFakeFileRepo()
			store := &fakeStore{text: tt.text}
			svc := newFileService(repo, store, testFileOptions())
			repo.transcode = &models.VideoTranscode{
				Status:      models.TranscodeStatusReady,
				HLSPrefix:   strPtr("hls/7/42"),
				PlaylistKey: strPtr("hls/7/42/index.m3u8"),
			}

			_, err := svc.HLSManifest(context.Background(), 7, 42)
			if !errors.Is(err, ErrManifestInvalid) {
				t.Fatalf("err = %v，期望 ErrManifestInvalid", err)
			}
			if len(store.presignGetCalls) != 0 {
				t.Fatalf("非法 manifest 不应签名，实际 %+v", store.presignGetCalls)
			}
		})
	}
}

// hlsManifestWithSegments 生成含 n 个合法切片行的 manifest。
func hlsManifestWithSegments(n int) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "#EXTINF:6.0,\nseg_%05d.ts\n", i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// TestFileServiceHLSManifestSegmentCap 切片行数上限（10.11）：
// 上限内正常返回；超限返回 ErrManifestInvalid，且签名次数有界，
// 不会随着 manifest 行数无界增长。
func TestFileServiceHLSManifestSegmentCap(t *testing.T) {
	const maxSegments = 10000

	newSvc := func(text string) (*FileService, *fakeStore) {
		repo := newFakeFileRepo()
		store := &fakeStore{text: text}
		svc := newFileService(repo, store, testFileOptions())
		repo.transcode = &models.VideoTranscode{
			Status:      models.TranscodeStatusReady,
			HLSPrefix:   strPtr("hls/7/42"),
			PlaylistKey: strPtr("hls/7/42/index.m3u8"),
		}
		return svc, store
	}

	t.Run("恰好等于上限", func(t *testing.T) {
		svc, store := newSvc(hlsManifestWithSegments(maxSegments))
		if _, err := svc.HLSManifest(context.Background(), 7, 42); err != nil {
			t.Fatalf("上限内应成功，实际 err = %v", err)
		}
		if n := len(store.presignGetCalls); n != maxSegments {
			t.Fatalf("PresignGet 调用 %d 次，期望 %d 次", n, maxSegments)
		}
	})

	t.Run("超过上限", func(t *testing.T) {
		svc, store := newSvc(hlsManifestWithSegments(maxSegments + 1))
		_, err := svc.HLSManifest(context.Background(), 7, 42)
		if !errors.Is(err, ErrManifestInvalid) {
			t.Fatalf("err = %v，期望 ErrManifestInvalid", err)
		}
		if n := len(store.presignGetCalls); n > maxSegments {
			t.Fatalf("PresignGet 调用 %d 次，签发了超过上限的切片", n)
		}
	})

	t.Run("远超上限", func(t *testing.T) {
		svc, store := newSvc(hlsManifestWithSegments(maxSegments * 5))
		_, err := svc.HLSManifest(context.Background(), 7, 42)
		if !errors.Is(err, ErrManifestInvalid) {
			t.Fatalf("err = %v，期望 ErrManifestInvalid", err)
		}
		if n := len(store.presignGetCalls); n > maxSegments {
			t.Fatalf("PresignGet 调用 %d 次，签发了超过上限的切片", n)
		}
	})
}

// TestFileServiceHLSManifestFailures 存储/签名失败向外传播、不返回半成品。
func TestFileServiceHLSManifestFailures(t *testing.T) {
	t.Run("读取 manifest 失败", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{textErr: errors.New("r2 down")}
		svc := newFileService(repo, store, testFileOptions())
		repo.transcode = &models.VideoTranscode{
			Status:      models.TranscodeStatusReady,
			HLSPrefix:   strPtr("hls/7/42"),
			PlaylistKey: strPtr("hls/7/42/index.m3u8"),
		}

		if _, err := svc.HLSManifest(context.Background(), 7, 42); err == nil ||
			!strings.Contains(err.Error(), "r2 down") {
			t.Fatalf("err = %v，期望透传存储错误", err)
		}
	})

	t.Run("签名失败", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{
			text:          "#EXTM3U\nseg_00000.ts\n",
			presignGetErr: errors.New("sign failed"),
		}
		svc := newFileService(repo, store, testFileOptions())
		repo.transcode = &models.VideoTranscode{
			Status:      models.TranscodeStatusReady,
			HLSPrefix:   strPtr("hls/7/42"),
			PlaylistKey: strPtr("hls/7/42/index.m3u8"),
		}

		if _, err := svc.HLSManifest(context.Background(), 7, 42); err == nil ||
			!strings.Contains(err.Error(), "sign failed") {
			t.Fatalf("err = %v，期望透传签名错误", err)
		}
	})

	t.Run("ready 但缺 HLS 字段", func(t *testing.T) {
		repo := newFakeFileRepo()
		store := &fakeStore{text: "#EXTM3U\nseg_00000.ts\n"}
		svc := newFileService(repo, store, testFileOptions())
		repo.transcode = &models.VideoTranscode{Status: models.TranscodeStatusReady}

		if _, err := svc.HLSManifest(context.Background(), 7, 42); !errors.Is(err, ErrTranscodeFailed) {
			t.Fatalf("err = %v，期望 ErrTranscodeFailed", err)
		}
	})
}

// TestHeadWithRetry 固定 headWithRetry 的两条分支：404 按 3 次/200ms 重试，
// 其他错误立即返回，不把瞬时 5xx 拖成 600ms。
func TestHeadWithRetry(t *testing.T) {
	t.Run("404 重试后成功", func(t *testing.T) {
		store := &fakeStore{
			headErrSeq: []error{storage.ErrNotFound, storage.ErrNotFound, nil},
			headInfo:   storage.ObjectInfo{Size: 123},
		}
		svc := newFileService(newFakeFileRepo(), store, testFileOptions())

		start := time.Now()
		info, err := svc.headWithRetry(context.Background(), "b", "k")
		elapsed := time.Since(start)

		if err != nil {
			t.Fatalf("err = %v，期望成功", err)
		}
		if info.Size != 123 {
			t.Fatalf("size = %d，期望 123", info.Size)
		}
		if store.headCalls != 3 {
			t.Fatalf("HEAD 调用 %d 次，期望 3 次", store.headCalls)
		}
		if elapsed < 350*time.Millisecond || elapsed > 2*time.Second {
			t.Fatalf("耗时 %v，期望约 400ms（两次 200ms 退避）", elapsed)
		}
	})

	t.Run("5xx 立即返回", func(t *testing.T) {
		boom := errors.New("r2 503")
		store := &fakeStore{headErrSeq: []error{boom}}
		svc := newFileService(newFakeFileRepo(), store, testFileOptions())

		start := time.Now()
		_, err := svc.headWithRetry(context.Background(), "b", "k")
		elapsed := time.Since(start)

		if !errors.Is(err, boom) {
			t.Fatalf("err = %v，期望原始 5xx 错误", err)
		}
		if store.headCalls != 1 {
			t.Fatalf("HEAD 调用 %d 次，期望 1 次", store.headCalls)
		}
		if elapsed > 150*time.Millisecond {
			t.Fatalf("耗时 %v，5xx 不应退避", elapsed)
		}
	})

	t.Run("退避中被取消", func(t *testing.T) {
		store := &fakeStore{headErr: storage.ErrNotFound}
		svc := newFileService(newFakeFileRepo(), store, testFileOptions())

		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)

		start := time.Now()
		_, err := svc.headWithRetry(ctx, "b", "k")
		elapsed := time.Since(start)

		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v，期望 context.Canceled", err)
		}
		if elapsed > 300*time.Millisecond {
			t.Fatalf("耗时 %v，取消后应立即返回", elapsed)
		}
	})
}
