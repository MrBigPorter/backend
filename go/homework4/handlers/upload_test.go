package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"blog/handlers"
	"blog/models"
	"blog/pkg/storage"
	"blog/repository"
	"blog/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// 第 4 组 HTTP 契约（测试先写）
//
// handlers/upload_dto.go：
//   type presignRequest struct {
//       Purpose     string `json:"purpose" binding:"required"`
//       Filename    string `json:"filename" binding:"required"`
//       ContentType string `json:"content_type" binding:"required"`
//       SizeBytes   int64  `json:"size_bytes" binding:"required"`
//   }
//   type presignResponse struct {
//       FileID    uint              `json:"file_id"`
//       UploadURL string            `json:"upload_url"`
//       Method    string            `json:"method"`
//       Headers   map[string]string `json:"headers"`
//       ExpiresAt time.Time         `json:"expires_at"`
//   }
//
// handlers/upload.go：
//   type UploadHandler struct{ files *service.FileService }
//   func NewUploadHandler(files *service.FileService) *UploadHandler
//   func (h *UploadHandler) UploadRoutes(rg *gin.RouterGroup) // 注册 POST /uploads/presign
//   Presign 成功：c.Header("Cache-Control", "no-store") + response.Created(...)
//
// pkg/response 新增：
//   PayloadTooLarge(c, msg)       // 413 / 41300
//   UnsupportedMediaType(c, msg)  // 415 / 41500
//
// 错误映射：
//   service.ErrInvalidInput     → 400 / 40000
//   service.ErrUnsupportedType  → 415 / 41500
//   service.ErrFileTooLarge     → 413 / 41300
//   service.ErrQuotaExceeded    → 429 / 42900（带 Retry-After）
//   storage.ErrDisabled         → 503 / 50301
//   其余                         → respondInternal（500 或 504）
// ---------------------------------------------------------------------------

// uploadFakeRepo 满足 repository.FileRepository，只让 presign 用到的计数可配置。
type uploadFakeRepo struct {
	mu           sync.Mutex
	nextID       uint
	pendingCount int64
	quotaBytes   int64
	createErr    error
	countErr     error
	updateRowsOK bool
	createdFiles []*models.File

	// complete / video 分支：handler 测试按需配置。
	findFile     *models.File
	findErr      error
	completeErr  error
	completeZero bool
	videoErr     error
	videoRows    int64
	videoCalls   int

	// 元数据接口：按 file_id 查工单。
	transcode    *models.VideoTranscode
	transcodeErr error

	// 删除接口：记录调用次数与返回错误。
	deleteCalls  int
	deleteFileID uint
	deleteUserID uint
	deleteErr    error
}

func newUploadFakeRepo() *uploadFakeRepo {
	return &uploadFakeRepo{updateRowsOK: true}
}

func (r *uploadFakeRepo) CreatePending(_ context.Context, file *models.File) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return r.createErr
	}
	r.nextID++
	file.ID = r.nextID
	file.Status = models.FileStatusPending
	r.createdFiles = append(r.createdFiles, file)
	return nil
}

// CreatePendingWithinQuota 复刻仓储语义：先看计数/配额，再插入。
// handler 测试只关心状态码映射，所以用内存值直接判断。
func (r *uploadFakeRepo) CreatePendingWithinQuota(_ context.Context, file *models.File, maxPending, maxQuotaBytes int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.countErr != nil {
		return r.countErr
	}
	if r.pendingCount >= maxPending || r.quotaBytes+file.SizeBytes > maxQuotaBytes {
		return repository.ErrQuotaExceeded
	}
	if r.createErr != nil {
		return r.createErr
	}
	r.nextID++
	file.ID = r.nextID
	file.Status = models.FileStatusPending
	r.createdFiles = append(r.createdFiles, file)
	return nil
}

func (r *uploadFakeRepo) FindByIDAndUser(context.Context, uint, uint) (*models.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.findErr != nil {
		return nil, r.findErr
	}
	if r.findFile == nil {
		return nil, repository.ErrNotFound
	}
	return r.findFile, nil
}

func (r *uploadFakeRepo) CompleteIfPending(_ context.Context, _ uint, _ uint, updates map[string]any) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.completeErr != nil {
		return 0, r.completeErr
	}
	if !r.updateRowsOK || r.completeZero {
		return 0, nil
	}
	if r.findFile != nil {
		applyUploadUpdates(r.findFile, updates)
	}
	return 1, nil
}

// CompleteVideoIfPending 记录调用次数；默认 1 行成功，便于断言 hls_status。
func (r *uploadFakeRepo) CompleteVideoIfPending(_ context.Context, _ uint, _ uint, updates map[string]any, _ *models.VideoTranscode, _ *models.Outbox) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.videoCalls++
	if r.videoErr != nil {
		return 0, r.videoErr
	}
	if r.videoRows == 0 {
		r.videoRows = 1
	}
	if r.findFile != nil {
		applyUploadUpdates(r.findFile, updates)
	}
	return r.videoRows, nil
}

// applyUploadUpdates 模拟条件更新后的行，供 service 在失败重查时读到 ready。
func applyUploadUpdates(file *models.File, updates map[string]any) {
	if v, ok := updates["status"].(string); ok {
		file.Status = v
	}
	if v, ok := updates["size_bytes"].(int64); ok {
		file.SizeBytes = v
	}
}

// FindTranscodeByFileID 供元数据接口使用；无工单时返回 ErrNotFound。
func (r *uploadFakeRepo) FindTranscodeByFileID(_ context.Context, fileID, _ uint) (*models.VideoTranscode, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.transcodeErr != nil {
		return nil, r.transcodeErr
	}
	if r.transcode == nil {
		return nil, repository.ErrNotFound
	}
	job := *r.transcode
	job.FileID = fileID
	return &job, nil
}

func (r *uploadFakeRepo) DeleteIfUnused(context.Context, uint, uint) (int64, error) { return 0, nil }

// 头像绑定不由上传 handler 暴露，满足接口即可。
func (r *uploadFakeRepo) AttachAvatar(context.Context, uint, uint) (int64, error) { return 0, nil }

func (r *uploadFakeRepo) DetachAvatar(context.Context, uint, uint) (int64, error) { return 0, nil }

// DeleteFile 供删除接口使用：成功返回 nil，失败按配置返回哨兵错误。
func (r *uploadFakeRepo) DeleteFile(_ context.Context, id, userID uint) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleteCalls++
	r.deleteFileID = id
	r.deleteUserID = userID
	return r.deleteErr
}

func (r *uploadFakeRepo) SumQuotaBytes(context.Context, uint) (int64, error) {
	return r.quotaBytes, nil
}

func (r *uploadFakeRepo) CountPending(context.Context, uint) (int64, error) {
	if r.countErr != nil {
		return 0, r.countErr
	}
	return r.pendingCount, nil
}

func (r *uploadFakeRepo) ClaimExpiredPending(context.Context, time.Time, int) ([]models.File, error) {
	return nil, nil
}

// RejectIfPending 只由 janitor 调用，handler 测试不需要行为。
func (r *uploadFakeRepo) RejectIfPending(context.Context, uint) (int64, error) { return 0, nil }

func (r *uploadFakeRepo) WithTx(*gorm.DB) repository.FileRepository { return r }

func (r *uploadFakeRepo) CreateOutbox(context.Context, *models.Outbox) error { return nil }

// uploadFakeStore 只让 PresignPut/PresignGet 可配置，其余方法满足接口即可。
type uploadFakeStore struct {
	err error

	headInfo       storage.ObjectInfo
	headErr        error
	rangeData      []byte
	rangeErr       error
	copyErr        error
	copyCalls      int
	deleted        []string
	deletedPrefixs []string

	// PresignGet 调用记录，供元数据接口断言 bucket/key/TTL。
	getCalls []getCall

	// manifest 接口：读取的小文本与错误。
	text      string
	textErr   error
	textCalls []getTextCall
}

type getTextCall struct {
	bucket string
	key    string
}

type getCall struct {
	bucket string
	key    string
	ttl    time.Duration
	opts   storage.GetOptions
}

func (s *uploadFakeStore) PresignPut(_ context.Context, bucket, key, contentType string, _ int64, _ time.Duration) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return fmt.Sprintf("https://signed.example/%s/%s?ct=%s", bucket, key, contentType), nil
}

func (s *uploadFakeStore) PresignGet(_ context.Context, bucket, key string, ttl time.Duration, opts storage.GetOptions) (string, error) {
	s.getCalls = append(s.getCalls, getCall{bucket: bucket, key: key, ttl: ttl, opts: opts})
	return fmt.Sprintf("https://signed.example/get/%s/%s", bucket, key), nil
}

func (s *uploadFakeStore) Head(context.Context, string, string) (storage.ObjectInfo, error) {
	if s.headErr != nil {
		return storage.ObjectInfo{}, s.headErr
	}
	return s.headInfo, nil
}

func (s *uploadFakeStore) Copy(context.Context, string, string, string, string) error {
	s.copyCalls++
	return s.copyErr
}

func (s *uploadFakeStore) Delete(_ context.Context, _, key string) error {
	s.deleted = append(s.deleted, key)
	return nil
}

func (s *uploadFakeStore) DeletePrefix(_ context.Context, _, prefix string) error {
	s.deletedPrefixs = append(s.deletedPrefixs, prefix)
	return nil
}

func (s *uploadFakeStore) GetRange(context.Context, string, string, int64, int64) ([]byte, error) {
	return s.rangeData, s.rangeErr
}

func (s *uploadFakeStore) GetObject(context.Context, string, string) (io.ReadCloser, error) {
	return nil, nil
}

// PutObject 只用于转码 worker 上传 HLS，上传接口测试不会调用。
func (s *uploadFakeStore) PutObject(context.Context, string, string, io.Reader, int64, string) error {
	return nil
}

func (s *uploadFakeStore) GetObjectText(_ context.Context, bucket, key string) (string, error) {
	s.textCalls = append(s.textCalls, getTextCall{bucket: bucket, key: key})
	return s.text, s.textErr
}

func uploadFileOptions() service.FileServiceOptions {
	return service.FileServiceOptions{
		PrivateBucket:     "private",
		PublicBucket:      "public",
		PublicBaseURL:     "https://cdn.example.com",
		PresignTTL:        15 * time.Minute,
		PresignTTLVideo:   time.Hour,
		PendingTTL:        24 * time.Hour,
		FileURLTTL:        15 * time.Minute,
		SegmentURLTTL:     6 * time.Hour,
		MaxPendingPerUser: 20,
		UserQuotaBytes:    1 << 30,
		AvatarMaxBytes:    2 << 20,
		ImageMaxBytes:     10 << 20,
		VideoMaxBytes:     100 << 20,
		DocumentMaxBytes:  25 << 20,

		AvatarMaxDimension: 1024,
		ImageMaxDimension:  8192,
	}
}

// newUploadEngine 不经过 router，直接把 handler 挂到一条最小链路上，
// 用中间件注入 user_id，避免第 7 组的路由装配阻塞本组测试。
func newUploadEngine(t *testing.T, repo repository.FileRepository, store storage.Store, userID uint) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	svc := service.NewFileService(repo, store, uploadFileOptions())
	h := handlers.NewUploadHandler(svc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("user_id", userID)
		c.Next()
	})
	h.UploadRoutes(r.Group("/api/v1"))
	return r
}

func postPresign(t *testing.T, engine *gin.Engine, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("序列化请求失败: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/presign", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func decodeAPIResponse(t *testing.T, w *httptest.ResponseRecorder) apiResponse {
	t.Helper()
	var body apiResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v，body=%s", err, w.Body.String())
	}
	return body
}

// TestUploadHandlerPresignValid 覆盖四类合法请求，并断言 no-store 与响应字段。
func TestUploadHandlerPresignValid(t *testing.T) {
	cases := []struct {
		name        string
		body        map[string]any
		contentType string
	}{
		{
			name:        "头像",
			body:        map[string]any{"purpose": "avatar", "filename": "me.png", "content_type": "image/png", "size_bytes": 1024},
			contentType: "image/png",
		},
		{
			name:        "图片附件",
			body:        map[string]any{"purpose": "attachment", "filename": "pic.jpg", "content_type": "image/jpeg", "size_bytes": 2048},
			contentType: "image/jpeg",
		},
		{
			name:        "视频附件",
			body:        map[string]any{"purpose": "attachment", "filename": "demo.mp4", "content_type": "video/mp4", "size_bytes": 4096},
			contentType: "video/mp4",
		},
		{
			name:        "文档附件",
			body:        map[string]any{"purpose": "attachment", "filename": "doc.pdf", "content_type": "application/pdf", "size_bytes": 512},
			contentType: "application/pdf",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := newUploadEngine(t, newUploadFakeRepo(), &uploadFakeStore{}, 7)

			w := postPresign(t, engine, tc.body)
			if w.Code != http.StatusCreated {
				t.Fatalf("状态码 = %d，期望 201，body=%s", w.Code, w.Body.String())
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q，期望 no-store", got)
			}

			body := decodeAPIResponse(t, w)
			if body.Code != 0 {
				t.Fatalf("业务码 = %d，期望 0", body.Code)
			}
			if id, _ := body.Data["file_id"].(float64); id != 1 {
				t.Fatalf("file_id = %v，期望 1", body.Data["file_id"])
			}
			if body.Data["upload_url"] == "" {
				t.Fatal("upload_url 为空")
			}
			if body.Data["method"] != "PUT" {
				t.Fatalf("method = %v，期望 PUT", body.Data["method"])
			}
			headers, _ := body.Data["headers"].(map[string]any)
			if headers["Content-Type"] != tc.contentType {
				t.Fatalf("headers.Content-Type = %v，期望 %s", headers["Content-Type"], tc.contentType)
			}
			if body.Data["expires_at"] == "" {
				t.Fatal("expires_at 为空")
			}
		})
	}
}

// TestUploadHandlerPresignBadRequest 覆盖绑定失败与业务参数非法（400/40000）。
func TestUploadHandlerPresignBadRequest(t *testing.T) {
	cases := []struct {
		name string
		body any
	}{
		{"空 JSON", map[string]any{}},
		{"缺 filename", map[string]any{"purpose": "avatar", "content_type": "image/png", "size_bytes": 10}},
		{"缺 content_type", map[string]any{"purpose": "avatar", "filename": "a.png", "size_bytes": 10}},
		{"size 为 0", map[string]any{"purpose": "avatar", "filename": "a.png", "content_type": "image/png", "size_bytes": 0}},
		{"未知 purpose", map[string]any{"purpose": "audio", "filename": "a.png", "content_type": "image/png", "size_bytes": 10}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := newUploadEngine(t, newUploadFakeRepo(), &uploadFakeStore{}, 7)
			w := postPresign(t, engine, tc.body)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("状态码 = %d，期望 400，body=%s", w.Code, w.Body.String())
			}
			if body := decodeAPIResponse(t, w); body.Code != 40000 {
				t.Fatalf("业务码 = %d，期望 40000", body.Code)
			}
		})
	}
}

// TestUploadHandlerPresignUnsupportedType 覆盖 415/41500。
func TestUploadHandlerPresignUnsupportedType(t *testing.T) {
	engine := newUploadEngine(t, newUploadFakeRepo(), &uploadFakeStore{}, 7)
	w := postPresign(t, engine, map[string]any{
		"purpose": "avatar", "filename": "a.mp4", "content_type": "video/mp4", "size_bytes": 10,
	})

	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("状态码 = %d，期望 415，body=%s", w.Code, w.Body.String())
	}
	if body := decodeAPIResponse(t, w); body.Code != 41500 {
		t.Fatalf("业务码 = %d，期望 41500", body.Code)
	}
}

// TestUploadHandlerPresignTooLarge 覆盖 413/41300。
func TestUploadHandlerPresignTooLarge(t *testing.T) {
	engine := newUploadEngine(t, newUploadFakeRepo(), &uploadFakeStore{}, 7)
	w := postPresign(t, engine, map[string]any{
		"purpose": "avatar", "filename": "a.png", "content_type": "image/png", "size_bytes": 2<<20 + 1,
	})

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码 = %d，期望 413，body=%s", w.Code, w.Body.String())
	}
	if body := decodeAPIResponse(t, w); body.Code != 41300 {
		t.Fatalf("业务码 = %d，期望 41300", body.Code)
	}
}

// TestUploadHandlerPresignQuota 覆盖 429/42900 与 Retry-After。
func TestUploadHandlerPresignQuota(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.pendingCount = 20
	engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

	w := postPresign(t, engine, map[string]any{
		"purpose": "attachment", "filename": "a.png", "content_type": "image/png", "size_bytes": 10,
	})

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("状态码 = %d，期望 429，body=%s", w.Code, w.Body.String())
	}
	if body := decodeAPIResponse(t, w); body.Code != 42900 {
		t.Fatalf("业务码 = %d，期望 42900", body.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("429 响应缺少 Retry-After")
	}
}

// TestUploadHandlerPresignStorageDisabled 覆盖 503/50301。
func TestUploadHandlerPresignStorageDisabled(t *testing.T) {
	engine := newUploadEngine(t, newUploadFakeRepo(), &uploadFakeStore{err: storage.ErrDisabled}, 7)

	w := postPresign(t, engine, map[string]any{
		"purpose": "attachment", "filename": "a.png", "content_type": "image/png", "size_bytes": 10,
	})

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d，期望 503，body=%s", w.Code, w.Body.String())
	}
	if body := decodeAPIResponse(t, w); body.Code != 50301 {
		t.Fatalf("业务码 = %d，期望 50301", body.Code)
	}
}

// TestUploadHandlerPresignMissingUser 覆盖没有 user_id 时的 401，防止 handler 信任空值。
func TestUploadHandlerPresignMissingUser(t *testing.T) {
	engine := newUploadEngine(t, newUploadFakeRepo(), &uploadFakeStore{}, 0)

	w := postPresign(t, engine, map[string]any{
		"purpose": "attachment", "filename": "a.png", "content_type": "image/png", "size_bytes": 10,
	})

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("状态码 = %d，期望 401，body=%s", w.Code, w.Body.String())
	}
	if body := decodeAPIResponse(t, w); body.Code != 40100 {
		t.Fatalf("业务码 = %d，期望 40100", body.Code)
	}
}

// TestUploadHandlerPresignInternalError 覆盖未知数据库错误的 500/50000。
func TestUploadHandlerPresignInternalError(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.countErr = errors.New("db down")
	engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

	w := postPresign(t, engine, map[string]any{
		"purpose": "attachment", "filename": "a.png", "content_type": "image/png", "size_bytes": 10,
	})

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，期望 500，body=%s", w.Code, w.Body.String())
	}
	if body := decodeAPIResponse(t, w); body.Code != 50000 {
		t.Fatalf("业务码 = %d，期望 50000", body.Code)
	}
}
