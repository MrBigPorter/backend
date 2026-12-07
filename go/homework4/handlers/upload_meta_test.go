package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"blog/handlers"
	"blog/models"
	"blog/repository"
	"blog/service"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// 第 6 组 HTTP 契约（测试先写）
//
// handlers/upload.go 需要新增：
//   func (h *UploadHandler) Get(ctx *gin.Context)
//   UploadRoutes 里注册 GET /uploads/:id → 实际路径 /files/:id
//
// service.FileService 需要新增：
//   func (s *FileService) Meta(ctx, userID, fileID uint) (*MetaResult, error)
//   MetaResult 至少包含 FileID/Purpose/Status/Filename/ContentType/SizeBytes/
//   Width/Height/CreatedAt/URL/URLExpiresAt/HLSStatus/HLSURL
//
// repository.FileRepository 需要新增：
//   FindTranscodeByFileID(ctx, id, userID uint) (*models.VideoTranscode, error)
//   无工单或非本人返回 ErrNotFound
//
// FileServiceOptions 需要补：
//   PublicBaseURL string        // 头像永久公开地址前缀
//   FileURLTTL    time.Duration // 附件签名 GET 有效期
//
// 本文件的 uploadFileOptions() 在实现后要补：
//   PublicBaseURL: "https://cdn.example.com",
//   FileURLTTL:    15 * time.Minute,
// ---------------------------------------------------------------------------

func readyFile(file *models.File) *models.File {
	file.Status = models.FileStatusReady
	return file
}

func readyAttachment(userID uint) *models.File {
	file := pendingVideo(userID)
	file.ID = 44
	file.IncomingKey = "incoming/7/44"
	file.FinalKey = "files/7/44"
	file.OriginalName = "notes.pdf"
	file.ContentType = "application/pdf"
	file.SizeBytes = 4096
	return readyFile(file)
}

func getMeta(t *testing.T, engine *gin.Engine, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/files/"+id, nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestUploadHandlerMetaAvatar(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = readyFile(pendingImage(7))
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := getMeta(t, engine, "42")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	data := decodeAPIResponse(t, w).Data
	if data["url"] != "https://cdn.example.com/avatars/7/42" {
		t.Fatalf("avatar url = %v，期望公开桶地址", data["url"])
	}
	if v, ok := data["url_expires_at"]; !ok || v != nil {
		t.Fatalf("头像 url_expires_at = %v，期望 null", v)
	}
	if len(store.getCalls) != 0 {
		t.Fatalf("头像不应签 GET，实际 %d 次", len(store.getCalls))
	}
	if v, ok := data["hls_status"]; !ok || v != nil {
		t.Fatalf("头像 hls_status = %v，期望 null", v)
	}
}

func TestUploadHandlerMetaAttachment(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = readyAttachment(7)
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := getMeta(t, engine, "44")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	data := decodeAPIResponse(t, w).Data
	if data["url"] != "https://signed.example/get/private/files/7/44" {
		t.Fatalf("attachment url = %v", data["url"])
	}
	if v, ok := data["url_expires_at"]; !ok || v == nil {
		t.Fatalf("附件 url_expires_at = %v，期望非空", v)
	}
	if len(store.getCalls) != 1 {
		t.Fatalf("PresignGet 调用 %d 次，期望 1", len(store.getCalls))
	}
	call := store.getCalls[0]
	if call.bucket != "private" || call.key != "files/7/44" {
		t.Fatalf("PresignGet 参数 = %s/%s", call.bucket, call.key)
	}
}

func TestUploadHandlerMetaVideoHLS(t *testing.T) {
	cases := []struct {
		name     string
		status   string
		wantHLS  any
		wantHURL any
	}{
		{name: "排队中", status: models.TranscodeStatusQueued, wantHLS: "queued", wantHURL: nil},
		{name: "转码中", status: models.TranscodeStatusProcessing, wantHLS: "processing", wantHURL: nil},
		{name: "已就绪", status: models.TranscodeStatusReady, wantHLS: "ready", wantHURL: "/api/v1/files/43/hls/index.m3u8"},
		{name: "失败", status: models.TranscodeStatusFailed, wantHLS: "failed", wantHURL: nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newUploadFakeRepo()
			repo.findFile = readyFile(pendingVideo(7))
			repo.transcode = &models.VideoTranscode{Status: tc.status}
			engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

			w := getMeta(t, engine, "43")
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
			}
			data := decodeAPIResponse(t, w).Data
			if data["hls_status"] != tc.wantHLS {
				t.Fatalf("hls_status = %v，期望 %v", data["hls_status"], tc.wantHLS)
			}
			if data["hls_url"] != tc.wantHURL {
				t.Fatalf("hls_url = %v，期望 %v", data["hls_url"], tc.wantHURL)
			}
		})
	}
}

func TestUploadHandlerMetaPendingHasNoURL(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = pendingImage(7)
	engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

	w := getMeta(t, engine, "42")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	data := decodeAPIResponse(t, w).Data
	if data["status"] != models.FileStatusPending {
		t.Fatalf("status = %v", data["status"])
	}
	if v, ok := data["url"]; !ok || v != nil {
		t.Fatalf("pending url = %v，期望 null", v)
	}
}

// 非视频不应查工单表：把这个方法注入错误，接口仍须 200。
func TestUploadHandlerMetaNonVideoSkipsTranscode(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = readyAttachment(7)
	repo.transcodeErr = storeErr("不应查询工单表")
	engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

	w := getMeta(t, engine, "44")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
}

func TestUploadHandlerMetaErrors(t *testing.T) {
	cases := []struct {
		name     string
		id       string
		repo     func(*uploadFakeRepo)
		wantHTTP int
		wantCode int
	}{
		{
			name:     "非数字 id",
			id:       "abc",
			wantHTTP: http.StatusBadRequest, wantCode: 40000,
		},
		{
			name:     "他人的文件",
			id:       "42",
			repo:     func(r *uploadFakeRepo) { r.findErr = repository.ErrNotFound },
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
		{
			name:     "不存在",
			id:       "42",
			repo:     func(r *uploadFakeRepo) { r.findFile = nil },
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newUploadFakeRepo()
			if tc.repo != nil {
				tc.repo(repo)
			}
			engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

			w := getMeta(t, engine, tc.id)
			if w.Code != tc.wantHTTP {
				t.Fatalf("status = %d，期望 %d，body=%s", w.Code, tc.wantHTTP, w.Body.String())
			}
			if code := decodeAPIResponse(t, w).Code; code != tc.wantCode {
				t.Fatalf("code = %d，期望 %d", code, tc.wantCode)
			}
		})
	}
}

func TestUploadHandlerMetaMissingUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := service.NewFileService(newUploadFakeRepo(), &uploadFakeStore{}, uploadFileOptions())
	h := handlers.NewUploadHandler(svc)

	r := gin.New()
	h.UploadRoutes(r.Group("/api/v1"))

	w := getMeta(t, r, "42")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d，期望 401，body=%s", w.Code, w.Body.String())
	}
}
