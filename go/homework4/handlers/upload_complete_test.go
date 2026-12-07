package handlers_test

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"blog/handlers"
	"blog/models"
	"blog/pkg/storage"
	"blog/service"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// 第 5 组 HTTP 契约（测试先写）
//
// handlers/upload.go 需要新增：
//   func (h *UploadHandler) Complete(ctx *gin.Context)
//   UploadRoutes 里注册 POST /uploads/:id/complete
//
// 错误映射：
//   pathID / ShouldBindJSON        → 400 / 40000
//   currentUserID 缺失             → 401 / 40100
//   repository.ErrNotFound         → 404 / 40400
//   service.ErrObjectMissing       → 404 / 40400
//   service.ErrInvalidStatus       → 409 / 40900
//   service.ErrFileTooLarge        → 413 / 41300
//   service.ErrUnsupportedType     → 415 / 41500
//   storage.ErrDisabled            → 503 / 50301
//   其余                            → respondInternal（500 或 504）
//
// 成功：200 + Cache-Control: no-store，data 带 hls_status（非视频为 null）。
// ---------------------------------------------------------------------------

func pendingImage(userID uint) *models.File {
	expires := time.Now().Add(time.Hour)
	return &models.File{
		ID:           42,
		UserID:       userID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusPending,
		IncomingKey:  "incoming/7/42",
		FinalBucket:  "public",
		FinalKey:     "avatars/7/42",
		OriginalName: "me.png",
		ContentType:  "image/png",
		SizeBytes:    1024,
		ExpiresAt:    &expires,
		CreatedAt:    time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC),
	}
}

func pendingVideo(userID uint) *models.File {
	expires := time.Now().Add(time.Hour)
	return &models.File{
		ID:           43,
		UserID:       userID,
		Purpose:      models.FilePurposeAttachment,
		Status:       models.FileStatusPending,
		IncomingKey:  "incoming/7/43",
		FinalBucket:  "private",
		FinalKey:     "files/7/43",
		OriginalName: "demo.mp4",
		ContentType:  "video/mp4",
		SizeBytes:    10 << 20,
		ExpiresAt:    &expires,
		CreatedAt:    time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC),
	}
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatalf("生成 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

func mp4Prefix() []byte {
	return []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}
}

func imageStore(t *testing.T) *uploadFakeStore {
	return &uploadFakeStore{
		headInfo:  storage.ObjectInfo{Size: 1024, ContentType: "image/png", ETag: "etag-1"},
		rangeData: pngBytes(t),
	}
}

func postComplete(t *testing.T, engine *gin.Engine, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/"+id+"/complete",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestUploadHandlerCompleteImage(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = pendingImage(7)
	store := imageStore(t)
	engine := newUploadEngine(t, repo, store, 7)

	w := postComplete(t, engine, "42", `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q，期望 no-store", got)
	}
	body := decodeAPIResponse(t, w)
	data := body.Data
	if data["file_id"] != float64(42) || data["status"] != models.FileStatusReady {
		t.Fatalf("data = %#v", data)
	}
	if data["width"] != float64(2) || data["height"] != float64(3) {
		t.Fatalf("width/height = %v/%v，期望 2/3", data["width"], data["height"])
	}
	if data["size_bytes"] != float64(1024) {
		t.Fatalf("size_bytes = %v，期望 1024", data["size_bytes"])
	}
	if v, ok := data["hls_status"]; !ok || v != nil {
		t.Fatalf("非视频 hls_status = %v，期望 null", v)
	}
	if store.copyCalls != 1 {
		t.Fatalf("Copy 调用 %d 次，期望 1", store.copyCalls)
	}
}

func TestUploadHandlerCompleteVideo(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = pendingVideo(7)
	store := &uploadFakeStore{
		headInfo:  storage.ObjectInfo{Size: 10 << 20, ContentType: "video/mp4", ETag: "etag-2"},
		rangeData: mp4Prefix(),
	}
	engine := newUploadEngine(t, repo, store, 7)

	w := postComplete(t, engine, "43", `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	data := decodeAPIResponse(t, w).Data
	if data["hls_status"] != models.TranscodeStatusQueued {
		t.Fatalf("hls_status = %v，期望 queued", data["hls_status"])
	}
	if repo.videoCalls != 1 {
		t.Fatalf("视频事务调用 %d 次，期望 1", repo.videoCalls)
	}
}

// 已 ready 幂等：不 HEAD、不 Copy、不重复入队。
func TestUploadHandlerCompleteIdempotent(t *testing.T) {
	repo := newUploadFakeRepo()
	file := pendingImage(7)
	file.Status = models.FileStatusReady
	file.SizeBytes = 1024
	width, height := 2, 3
	file.Width, file.Height = &width, &height
	repo.findFile = file

	store := &uploadFakeStore{headErr: storeErr("Head 不应被调用")}
	engine := newUploadEngine(t, repo, store, 7)

	w := postComplete(t, engine, "42", `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if store.copyCalls != 0 || repo.videoCalls != 0 {
		t.Fatalf("幂等路径不应 Copy/入队，copy=%d video=%d", store.copyCalls, repo.videoCalls)
	}
}

func TestUploadHandlerCompleteErrors(t *testing.T) {
	expiredFile := pendingImage(7)
	past := time.Now().Add(-time.Minute)
	expiredFile.ExpiresAt = &past

	cases := []struct {
		name     string
		id       string
		repo     func(r *uploadFakeRepo)
		store    func(s *uploadFakeStore)
		wantHTTP int
		wantCode int
	}{
		{
			name:     "非数字 id",
			id:       "abc",
			wantHTTP: http.StatusBadRequest, wantCode: 40000,
		},
		{
			name:     "非本人或不存在",
			id:       "42",
			repo:     func(r *uploadFakeRepo) { r.findFile = nil }, // FindByIDAndUser → ErrNotFound
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
		{
			name:     "已过期",
			id:       "42",
			repo:     func(r *uploadFakeRepo) { r.findFile = expiredFile },
			wantHTTP: http.StatusConflict, wantCode: 40900,
		},
		{
			name:     "对象不存在",
			id:       "42",
			repo:     func(r *uploadFakeRepo) { r.findFile = pendingImage(7) },
			store:    func(s *uploadFakeStore) { s.headErr = storage.ErrNotFound },
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
		{
			name: "实际超过上限",
			id:   "42",
			repo: func(r *uploadFakeRepo) { r.findFile = pendingImage(7) },
			store: func(s *uploadFakeStore) {
				s.headInfo = storage.ObjectInfo{Size: 3 << 20, ContentType: "image/png"}
				s.rangeData = pngBytes(t)
			},
			wantHTTP: http.StatusRequestEntityTooLarge, wantCode: 41300,
		},
		{
			name: "HEAD 类型不符",
			id:   "42",
			repo: func(r *uploadFakeRepo) { r.findFile = pendingImage(7) },
			store: func(s *uploadFakeStore) {
				s.headInfo = storage.ObjectInfo{Size: 1024, ContentType: "text/html"}
				s.rangeData = pngBytes(t)
			},
			wantHTTP: http.StatusUnsupportedMediaType, wantCode: 41500,
		},
		{
			name: "魔法字节不符",
			id:   "42",
			repo: func(r *uploadFakeRepo) { r.findFile = pendingImage(7) },
			store: func(s *uploadFakeStore) {
				// HEAD 正常，只有内容探测失败，确保走到魔法字节这一层。
				s.headInfo = storage.ObjectInfo{Size: 1024, ContentType: "image/png"}
				s.rangeData = []byte("<!DOCTYPE html><script>alert(1)</script>")
			},
			wantHTTP: http.StatusUnsupportedMediaType, wantCode: 41500,
		},
		{
			name:     "存储不可用",
			id:       "42",
			repo:     func(r *uploadFakeRepo) { r.findFile = pendingImage(7) },
			store:    func(s *uploadFakeStore) { s.headErr = storage.ErrDisabled },
			wantHTTP: http.StatusServiceUnavailable, wantCode: 50301,
		},
		{
			name: "数据库错误",
			id:   "42",
			repo: func(r *uploadFakeRepo) {
				r.findFile = pendingImage(7)
				r.completeErr = storeErr("db down")
			},
			store:    func(s *uploadFakeStore) { *s = *imageStore(t) },
			wantHTTP: http.StatusInternalServerError, wantCode: 50000,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newUploadFakeRepo()
			store := &uploadFakeStore{}
			if tc.repo != nil {
				tc.repo(repo)
			}
			if tc.store != nil {
				tc.store(store)
			}
			engine := newUploadEngine(t, repo, store, 7)

			w := postComplete(t, engine, tc.id, `{}`)
			if w.Code != tc.wantHTTP {
				t.Fatalf("status = %d，期望 %d，body=%s", w.Code, tc.wantHTTP, w.Body.String())
			}
			if body := decodeAPIResponse(t, w); body.Code != tc.wantCode {
				t.Fatalf("code = %d，期望 %d", body.Code, tc.wantCode)
			}
		})
	}
}

// 未挂鉴权中间件时，handler 必须自己挡住 user 0。
func TestUploadHandlerCompleteMissingUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewFileService(newUploadFakeRepo(), &uploadFakeStore{}, uploadFileOptions())
	h := handlers.NewUploadHandler(svc)

	r := gin.New()
	h.UploadRoutes(r.Group("/api/v1"))

	w := postComplete(t, r, "42", `{}`)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d，期望 401，body=%s", w.Code, w.Body.String())
	}
	if code := decodeAPIResponse(t, w).Code; code != 40100 {
		t.Fatalf("code = %d，期望 40100", code)
	}
}

// storeErr 让错误信息可读；不需要哨兵错误。
type storeErr string

func (e storeErr) Error() string { return string(e) }
