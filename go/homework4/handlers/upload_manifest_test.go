package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"blog/models"
	"blog/repository"

	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// 10.7 HLS manifest 接口
//
// GET /api/v1/files/:id/hls/index.m3u8
//   - 本人 + ready：200，Content-Type application/vnd.apple.mpegurl，no-store
//   - 他人/无工单：404
//   - queued/processing/failed：409
//   - manifest 含非法行：500，不返回半成品
// ---------------------------------------------------------------------------

func manifestPtr(s string) *string { return &s }

func readyTranscode(status string) *models.VideoTranscode {
	return &models.VideoTranscode{
		Status:      status,
		HLSPrefix:   manifestPtr("hls/7/42"),
		PlaylistKey: manifestPtr("hls/7/42/index.m3u8"),
	}
}

func getManifest(t *testing.T, engine *gin.Engine, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/files/"+id+"/hls/index.m3u8", nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// TestUploadHandlerHLSManifest 本人 ready：返回改写后的 manifest 与正确响应头。
func TestUploadHandlerHLSManifest(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.transcode = readyTranscode(models.TranscodeStatusReady)
	store := &uploadFakeStore{
		text: "#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:6.0,\nseg_00000.ts\n#EXT-X-ENDLIST\n",
	}
	engine := newUploadEngine(t, repo, store, 7)

	w := getManifest(t, engine, "42")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "application/vnd.apple.mpegurl" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q，期望 no-store", got)
	}

	want := "#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:6.0,\n" +
		"https://signed.example/get/private/hls/7/42/seg_00000.ts\n#EXT-X-ENDLIST\n"
	if body := w.Body.String(); body != want {
		t.Fatalf("body = %q，期望 %q", body, want)
	}

	if len(store.textCalls) != 1 || store.textCalls[0].bucket != "private" ||
		store.textCalls[0].key != "hls/7/42/index.m3u8" {
		t.Fatalf("GetObjectText = %+v，期望读取私有 manifest", store.textCalls)
	}
	if len(store.getCalls) != 1 {
		t.Fatalf("PresignGet 调用 %d 次，期望 1", len(store.getCalls))
	}
	call := store.getCalls[0]
	if call.bucket != "private" || call.key != "hls/7/42/seg_00000.ts" || call.ttl != 6*time.Hour {
		t.Fatalf("PresignGet 参数 = %+v，期望 private/hls/7/42/seg_00000.ts/6h", call)
	}
}

// TestUploadHandlerHLSManifestErrors 非本人按 404，非 ready 按 409。
func TestUploadHandlerHLSManifestErrors(t *testing.T) {
	tests := []struct {
		name       string
		transcode  *models.VideoTranscode
		repoErr    error
		wantStatus int
	}{
		{name: "不是本人或没有工单", repoErr: repository.ErrNotFound, wantStatus: http.StatusNotFound},
		{name: "queued", transcode: readyTranscode(models.TranscodeStatusQueued), wantStatus: http.StatusConflict},
		{name: "processing", transcode: readyTranscode(models.TranscodeStatusProcessing), wantStatus: http.StatusConflict},
		{name: "failed", transcode: readyTranscode(models.TranscodeStatusFailed), wantStatus: http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newUploadFakeRepo()
			repo.transcode = tt.transcode
			repo.transcodeErr = tt.repoErr
			store := &uploadFakeStore{}
			engine := newUploadEngine(t, repo, store, 7)

			w := getManifest(t, engine, "42")
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d，期望 %d，body=%s", w.Code, tt.wantStatus, w.Body.String())
			}
			if len(store.textCalls) != 0 || len(store.getCalls) != 0 {
				t.Fatalf("错误路径不应访问存储：text=%+v get=%+v", store.textCalls, store.getCalls)
			}
		})
	}
}

// TestUploadHandlerHLSManifestIllegalLine 恶意 manifest 返回 500，且不签名。
func TestUploadHandlerHLSManifestIllegalLine(t *testing.T) {
	repo := newUploadFakeRepo()
	repo.transcode = readyTranscode(models.TranscodeStatusReady)
	store := &uploadFakeStore{text: "#EXTM3U\n../../secret/seg_00000.ts\n"}
	engine := newUploadEngine(t, repo, store, 7)

	w := getManifest(t, engine, "42")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d，期望 500，body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("响应不应泄漏 manifest 内容: %s", w.Body.String())
	}
	if len(store.getCalls) != 0 {
		t.Fatalf("非法 manifest 不应签名，实际 %+v", store.getCalls)
	}
}
