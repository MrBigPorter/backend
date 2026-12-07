package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"blog/repository"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// 第 6 组（6.2）HTTP 契约（测试先写）
//
// handlers/upload.go 需要：
//   DownLoad 改为调用 service.Download(...)，成功后 302 到带 attachment 的签名 URL
//   新增 Stream，调用 service.Stream(...)，302 到带 inline 的签名 URL
//   UploadRoutes 注册 GET /files/:id/stream
//
// service.FileService 需要：
//   func (s *FileService) Download(ctx, userID, fileID uint) (*AccessResult, error)
//   func (s *FileService) Stream(ctx, userID, fileID uint) (*AccessResult, error)
//   - Download 用 storage.GetOptions{ContentDisposition: "attachment"}
//   - Stream 用 storage.GetOptions{ContentDisposition: "inline"}
//   - 未 ready 返回 ErrInvalidStatus（handler → 409）
// ---------------------------------------------------------------------------

func getFilePath(t *testing.T, engine *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// TestUploadHandlerDownloadDocument 断言 302、签名参数和 attachment。
func TestUploadHandlerDownloadDocument(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = readyAttachment(7)
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := getFilePath(t, engine, "/api/v1/files/44/download")
	if w.Code != http.StatusFound {
		t.Fatalf("status = %d，期望 302，body=%s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != "https://signed.example/get/private/files/7/44" {
		t.Fatalf("Location = %q", loc)
	}
	if len(store.getCalls) != 1 {
		t.Fatalf("PresignGet 调用 %d 次，期望 1", len(store.getCalls))
	}
	call := store.getCalls[0]
	if call.bucket != "private" || call.key != "files/7/44" {
		t.Fatalf("PresignGet 参数 = %s/%s", call.bucket, call.key)
	}
	if call.opts.ContentDisposition != "attachment" {
		t.Fatalf("ContentDisposition = %q，期望 attachment", call.opts.ContentDisposition)
	}
}

// TestUploadHandlerStreamVideo 断言 302、签名参数和 inline。
func TestUploadHandlerStreamVideo(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = readyFile(pendingVideo(7))
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := getFilePath(t, engine, "/api/v1/files/43/stream")
	if w.Code != http.StatusFound {
		t.Fatalf("status = %d，期望 302，body=%s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != "https://signed.example/get/private/files/7/43" {
		t.Fatalf("Location = %q", loc)
	}
	if len(store.getCalls) != 1 {
		t.Fatalf("PresignGet 调用 %d 次，期望 1", len(store.getCalls))
	}
	if got := store.getCalls[0].opts.ContentDisposition; got != "inline" {
		t.Fatalf("ContentDisposition = %q，期望 inline", got)
	}
}

// TestUploadHandlerDownloadStreamErrors 覆盖 400/404/409。
func TestUploadHandlerDownloadStreamErrors(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		repo     func(*uploadFakeRepo)
		wantHTTP int
		wantCode int
	}{
		{
			name: "非数字 id", path: "/api/v1/files/abc/download",
			wantHTTP: http.StatusBadRequest, wantCode: 40000,
		},
		{
			name: "他人的文件", path: "/api/v1/files/44/download",
			repo:     func(r *uploadFakeRepo) { r.findErr = repository.ErrNotFound },
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
		{
			name: "不存在", path: "/api/v1/files/44/download",
			repo:     func(r *uploadFakeRepo) { r.findFile = nil },
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
		{
			name: "pending 不可下载", path: "/api/v1/files/44/download",
			repo:     func(r *uploadFakeRepo) { r.findFile = pendingImage(7) },
			wantHTTP: http.StatusConflict, wantCode: 40900,
		},
		{
			name: "pending 不可播放", path: "/api/v1/files/43/stream",
			repo:     func(r *uploadFakeRepo) { r.findFile = pendingVideo(7) },
			wantHTTP: http.StatusConflict, wantCode: 40900,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newUploadFakeRepo()
			if tc.repo != nil {
				tc.repo(repo)
			}
			engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

			w := getFilePath(t, engine, tc.path)
			if w.Code != tc.wantHTTP {
				t.Fatalf("status = %d，期望 %d，body=%s", w.Code, tc.wantHTTP, w.Body.String())
			}
			if code := decodeAPIResponse(t, w).Code; code != tc.wantCode {
				t.Fatalf("code = %d，期望 %d", code, tc.wantCode)
			}
		})
	}
}

// TestUploadHandlerDownloadStreamMissingUser 覆盖两个接口的 401。
func TestUploadHandlerDownloadStreamMissingUser(t *testing.T) {
	paths := []string{
		"/api/v1/files/44/download",
		"/api/v1/files/43/stream",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			engine := newUploadEngine(t, newUploadFakeRepo(), &uploadFakeStore{}, 0)

			w := getFilePath(t, engine, path)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d，期望 401，body=%s", w.Code, w.Body.String())
			}
			if code := decodeAPIResponse(t, w).Code; code != 40100 {
				t.Fatalf("code = %d，期望 40100", code)
			}
		})
	}
}
