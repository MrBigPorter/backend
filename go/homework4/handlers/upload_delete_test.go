package handlers_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"blog/repository"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// 第 6 组（6.3）HTTP 契约（测试先写）
//
// handlers/upload.go 需要：
//   Delete 处理 DELETE /files/:id；UploadRoutes 注册该路由
//   成功 200，data 为 null；错误映射 404/409/500
//
// service.FileService 需要：
//   func (s *FileService) Delete(ctx context.Context, userID, fileID uint) error
//   - 成功后尽力删 R2 对象，失败忽略
//   - 重复删除（文件已 deleted）返回 nil
//
// repository 需要：
//   var ErrFileInUse = errors.New(...) // 已绑定或转码中
//   DeleteFile(ctx, id, userID uint) error
//   - nil：删除成功，或文件已删除（幂等）
//   - ErrNotFound：不存在、非本人
//   - ErrFileInUse：attached_at 非空，或有 queued/processing 转码
//   - 内部一个事务：软删 files + 硬删 video_transcodes
// ---------------------------------------------------------------------------

func TestUploadHandlerDeleteReadyAttachment(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = readyAttachment(7)
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := deleteFilePath(t, engine, "/api/v1/files/44")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if code := decodeAPIResponse(t, w).Code; code != 0 {
		t.Fatalf("code = %d，期望 0", code)
	}
	if repo.deleteCalls != 1 || repo.deleteFileID != 44 || repo.deleteUserID != 7 {
		t.Fatalf("DeleteFile 调用 = %d 次，id=%d user=%d", repo.deleteCalls, repo.deleteFileID, repo.deleteUserID)
	}
	if len(store.deleted) != 1 || store.deleted[0] != "files/7/44" {
		t.Fatalf("删除对象 = %v，期望 [files/7/44]", store.deleted)
	}
}

func TestUploadHandlerDeletePendingUsesIncomingKey(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = pendingVideo(7)
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := deleteFilePath(t, engine, "/api/v1/files/43")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if len(store.deleted) != 1 || store.deleted[0] != "incoming/7/43" {
		t.Fatalf("删除对象 = %v，期望 [incoming/7/43]", store.deleted)
	}
}

func TestUploadHandlerDeleteVideoDeletesHLSPrefix(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findFile = readyFile(pendingVideo(7))
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := deleteFilePath(t, engine, "/api/v1/files/43")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if len(store.deleted) != 1 || store.deleted[0] != "files/7/43" {
		t.Fatalf("删除对象 = %v，期望 [files/7/43]", store.deleted)
	}
	if len(store.deletedPrefixs) != 1 || store.deletedPrefixs[0] != "hls/7/43/" {
		t.Fatalf("删除前缀 = %v，期望 [hls/7/43/]", store.deletedPrefixs)
	}
}

// TestUploadHandlerDeleteIdempotent 已删除的文件再删仍返回 200，且不重复删对象。
func TestUploadHandlerDeleteIdempotent(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.findErr = repository.ErrNotFound // 普通查询看不到软删行
	store := &uploadFakeStore{}
	engine := newUploadEngine(t, repo, store, 7)

	w := deleteFilePath(t, engine, "/api/v1/files/44")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if len(store.deleted) != 0 || len(store.deletedPrefixs) != 0 {
		t.Fatalf("重复删除不应再删对象: deleted=%v prefixes=%v", store.deleted, store.deletedPrefixs)
	}
}

func TestUploadHandlerDeleteErrors(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		repo     func(*uploadFakeRepo)
		wantHTTP int
		wantCode int
	}{
		{
			name: "非数字 id", path: "/api/v1/files/abc",
			wantHTTP: http.StatusBadRequest, wantCode: 40000,
		},
		{
			name: "他人的文件", path: "/api/v1/files/44",
			repo: func(r *uploadFakeRepo) {
				r.findErr = repository.ErrNotFound
				r.deleteErr = repository.ErrNotFound
			},
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
		{
			name: "不存在", path: "/api/v1/files/44",
			repo: func(r *uploadFakeRepo) {
				r.findErr = repository.ErrNotFound
				r.deleteErr = repository.ErrNotFound
			},
			wantHTTP: http.StatusNotFound, wantCode: 40400,
		},
		{
			name: "已绑定头像", path: "/api/v1/files/44",
			repo: func(r *uploadFakeRepo) {
				r.findFile = readyAttachment(7)
				r.deleteErr = repository.ErrFileInUse
			},
			wantHTTP: http.StatusConflict, wantCode: 40900,
		},
		{
			name: "转码中", path: "/api/v1/files/43",
			repo: func(r *uploadFakeRepo) {
				r.findFile = readyFile(pendingVideo(7))
				r.deleteErr = repository.ErrFileInUse
			},
			wantHTTP: http.StatusConflict, wantCode: 40900,
		},
		{
			name: "数据库错误", path: "/api/v1/files/44",
			repo: func(r *uploadFakeRepo) {
				r.findFile = readyAttachment(7)
				r.deleteErr = errors.New("db down")
			},
			wantHTTP: http.StatusInternalServerError, wantCode: 50000,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newUploadFakeRepo()
			if tc.repo != nil {
				tc.repo(repo)
			}
			engine := newUploadEngine(t, repo, &uploadFakeStore{}, 7)

			w := deleteFilePath(t, engine, tc.path)
			if w.Code != tc.wantHTTP {
				t.Fatalf("status = %d，期望 %d，body=%s", w.Code, tc.wantHTTP, w.Body.String())
			}
			if code := decodeAPIResponse(t, w).Code; code != tc.wantCode {
				t.Fatalf("code = %d，期望 %d", code, tc.wantCode)
			}
		})
	}
}

func TestUploadHandlerDeleteMissingUser(t *testing.T) {
	repo := newUploadFakeRepo()
	engine := newUploadEngine(t, repo, &uploadFakeStore{}, 0)

	w := deleteFilePath(t, engine, "/api/v1/files/44")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d，期望 401，body=%s", w.Code, w.Body.String())
	}
	if repo.deleteCalls != 0 {
		t.Fatalf("未登录不应调用 DeleteFile，实际 %d 次", repo.deleteCalls)
	}
}

func deleteFilePath(t *testing.T, engine *gin.Engine, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}
