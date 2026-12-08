package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const testListXML = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>private</Name>
  <Prefix>hls/1/</Prefix>
  <KeyCount>2</KeyCount>
  <MaxKeys>1000</MaxKeys>
  <IsTruncated>false</IsTruncated>
  <Contents>
    <Key>hls/1/a.ts</Key>
    <LastModified>2026-01-01T00:00:00.000Z</LastModified>
    <ETag>"a"</ETag>
    <Size>1</Size>
    <StorageClass>STANDARD</StorageClass>
  </Contents>
  <Contents>
    <Key>hls/1/b.ts</Key>
    <LastModified>2026-01-01T00:00:00.000Z</LastModified>
    <ETag>"b"</ETag>
    <Size>1</Size>
    <StorageClass>STANDARD</StorageClass>
  </Contents>
</ListBucketResult>`

func newTestR2(t *testing.T, handler http.HandlerFunc) *R2 {
	t.Helper()

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	store, err := NewR2(R2Config{
		Endpoint:        ts.URL,
		Region:          "auto",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
	})
	if err != nil {
		t.Fatalf("NewR2() 失败: %v", err)
	}
	return store
}

func TestR2Presign(t *testing.T) {
	store := newTestR2(t, http.NotFound)
	ctx := context.Background()

	getURL, err := store.PresignGet(ctx, "private", "files/1/2", 15*time.Minute,
		GetOptions{ContentDisposition: "attachment"})
	if err != nil {
		t.Fatalf("PresignGet() 失败: %v", err)
	}
	u, err := url.Parse(getURL)
	if err != nil {
		t.Fatalf("解析 GET URL 失败: %v", err)
	}
	if got := u.Query().Get("response-content-disposition"); got != "attachment" {
		t.Fatalf("response-content-disposition = %q，期望 attachment", got)
	}
}

// TestR2PresignPutSignsSize 5.8：size 必须作为 Content-Length 参与签名。
// R2 不支持 POST policy（实测 501），但会校验签名头：多传/少传都返回 403。
func TestR2PresignPutSignsSize(t *testing.T) {
	store := newTestR2(t, http.NotFound)
	ctx := context.Background()

	putURL, err := store.PresignPut(ctx, "private", "incoming/1/2", "image/png", 1024, 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignPut() 失败: %v", err)
	}
	u, err := url.Parse(putURL)
	if err != nil {
		t.Fatalf("解析 PUT URL 失败: %v", err)
	}
	if u.Path != "/private/incoming/1/2" {
		t.Fatalf("PUT 路径 = %q，期望 path-style /private/incoming/1/2", u.Path)
	}
	q := u.Query()
	if q.Get("X-Amz-Signature") == "" {
		t.Fatal("PUT URL 缺少 X-Amz-Signature")
	}
	signed := q.Get("X-Amz-SignedHeaders")
	for _, h := range []string{"content-length", "content-type"} {
		if !strings.Contains(signed, h) {
			t.Fatalf("SignedHeaders = %q，期望包含 %s", signed, h)
		}
	}

	// 声明大小不同，签名必须不同；否则说明 size 没进签名。
	other, err := store.PresignPut(ctx, "private", "incoming/1/2", "image/png", 2048, 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignPut() 失败: %v", err)
	}
	if other == putURL {
		t.Fatal("1024 与 2048 生成了同一个签名 URL，size 没有参与签名")
	}
}

func TestR2Operations(t *testing.T) {
	var (
		mu         sync.Mutex
		headPath   string
		rangeValue string
		copySource string
		deleteRuns int
	)

	store := newTestR2(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead:
			mu.Lock()
			headPath = r.URL.Path
			mu.Unlock()
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", "123")
			w.Header().Set("ETag", `"abc"`)

		case r.Method == http.MethodPut && r.Header.Get("x-amz-copy-source") != "":
			mu.Lock()
			copySource = r.Header.Get("x-amz-copy-source")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			io.WriteString(w, `<CopyObjectResult><ETag>"copy"</ETag></CopyObjectResult>`)

		case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
			w.Header().Set("Content-Type", "application/xml")
			io.WriteString(w, testListXML)

		case r.Method == http.MethodPost && r.URL.Query().Has("delete"):
			mu.Lock()
			deleteRuns++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			io.WriteString(w, `<DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></DeleteResult>`)

		case r.Method == http.MethodGet:
			mu.Lock()
			rangeValue = r.Header.Get("Range")
			mu.Unlock()
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, "hello")

		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	ctx := context.Background()

	info, err := store.Head(ctx, "private", "files/1/a.png")
	if err != nil {
		t.Fatalf("Head() 失败: %v", err)
	}
	if info.Size != 123 || info.ContentType != "image/png" || info.ETag != `"abc"` {
		t.Fatalf("Head() = %+v", info)
	}
	mu.Lock()
	if headPath != "/private/files/1/a.png" {
		t.Fatalf("HEAD 路径 = %q，期望 path-style", headPath)
	}
	mu.Unlock()

	data, err := store.GetRange(ctx, "private", "files/1/a.png", 0, 256*1024)
	if err != nil {
		t.Fatalf("GetRange() 失败: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("GetRange() = %q", data)
	}
	mu.Lock()
	if rangeValue != "bytes=0-262143" {
		t.Fatalf("Range = %q，期望 bytes=0-262143", rangeValue)
	}
	mu.Unlock()

	if err := store.Copy(ctx, "private", "incoming/1/2", "public", "avatars/1/2"); err != nil {
		t.Fatalf("Copy() 失败: %v", err)
	}
	mu.Lock()
	decoded, err := url.PathUnescape(copySource)
	if err != nil {
		t.Fatalf("CopySource 解码失败: %v", err)
	}
	if decoded != "private/incoming/1/2" {
		t.Fatalf("CopySource = %q，期望 private/incoming/1/2", decoded)
	}
	mu.Unlock()

	text, err := store.GetObjectText(ctx, "private", "hls/1/index.m3u8")
	if err != nil {
		t.Fatalf("GetObjectText() 失败: %v", err)
	}
	if text != "hello" {
		t.Fatalf("GetObjectText() = %q", text)
	}

	if err := store.Delete(ctx, "private", "files/1/a.png"); err != nil {
		t.Fatalf("Delete() 失败: %v", err)
	}

	if err := store.DeletePrefix(ctx, "private", "hls/1/"); err != nil {
		t.Fatalf("DeletePrefix() 失败: %v", err)
	}
	mu.Lock()
	if deleteRuns != 1 {
		t.Fatalf("DeleteObjects 调用次数 = %d，期望 1", deleteRuns)
	}
	mu.Unlock()
}

// writeS3Error 返回 S3 风格的 XML 错误体，让 SDK 能解析出 HTTP 状态与错误码。
func writeS3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>`+code+`</Code><Message>`+code+`</Message></Error>`)
}

// TestR2ErrorMapping 5.11：404 必须映射成 storage.ErrNotFound，5xx 与连接中断不能误判。
func TestR2ErrorMapping(t *testing.T) {
	store := newTestR2(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "missing"):
			writeS3Error(w, http.StatusNotFound, "NoSuchKey")
		case strings.Contains(r.URL.Path, "boom"):
			writeS3Error(w, http.StatusInternalServerError, "InternalError")
		case strings.Contains(r.URL.Path, "drop"):
			// 模拟连接被对端直接断开（超时/网络故障的表现之一）。
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter 不支持 Hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack 失败: %v", err)
				return
			}
			conn.Close()
		default:
			t.Errorf("未预期的请求: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	ctx := context.Background()

	t.Run("404 映射为 ErrNotFound", func(t *testing.T) {
		if _, err := store.Head(ctx, "private", "missing.png"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Head error = %v，期望 ErrNotFound", err)
		}
		body, err := store.GetObject(ctx, "private", "missing.png")
		if err == nil {
			body.Close()
			t.Fatal("GetObject error = nil，期望 ErrNotFound")
		}
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("GetObject error = %v，期望 ErrNotFound", err)
		}
		if _, err := store.GetObjectText(ctx, "private", "missing.m3u8"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("GetObjectText error = %v，期望 ErrNotFound", err)
		}
		if err := store.Copy(ctx, "private", "incoming/1/2", "public", "missing-dst.png"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Copy error = %v，期望 ErrNotFound", err)
		}
	})

	t.Run("5xx 不当作不存在", func(t *testing.T) {
		if _, err := store.Head(ctx, "private", "boom.png"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("Head error = %v，期望非 nil 且不是 ErrNotFound", err)
		}
		if _, err := store.GetObject(ctx, "private", "boom.png"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("GetObject error = %v，期望非 nil 且不是 ErrNotFound", err)
		}
		if err := store.Copy(ctx, "private", "incoming/1/2", "public", "boom-dst.png"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("Copy error = %v，期望非 nil 且不是 ErrNotFound", err)
		}
	})

	t.Run("连接中断不当作不存在", func(t *testing.T) {
		if _, err := store.Head(ctx, "private", "drop.png"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("Head error = %v，期望非 nil 且不是 ErrNotFound", err)
		}
		if _, err := store.GetObject(ctx, "private", "drop.png"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("GetObject error = %v，期望非 nil 且不是 ErrNotFound", err)
		}
		if err := store.Copy(ctx, "private", "incoming/1/2", "public", "drop-dst.png"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("Copy error = %v，期望非 nil 且不是 ErrNotFound", err)
		}
	})
}

func TestDisabledReturnsErrDisabled(t *testing.T) {
	ctx := context.Background()
	d := Disabled{}

	checks := []struct {
		name string
		err  error
	}{
		{"PresignPut", func() error { _, err := d.PresignPut(ctx, "b", "k", "text/plain", 1024, time.Minute); return err }()},
		{"PresignGet", func() error {
			_, err := d.PresignGet(ctx, "b", "k", time.Minute, GetOptions{})
			return err
		}()},
		{"Head", func() error { _, err := d.Head(ctx, "b", "k"); return err }()},
		{"Copy", func() error { return d.Copy(ctx, "b", "k", "b", "k2") }()},
		{"Delete", func() error { return d.Delete(ctx, "b", "k") }()},
		{"DeletePrefix", func() error { return d.DeletePrefix(ctx, "b", "p/") }()},
		{"GetRange", func() error { _, err := d.GetRange(ctx, "b", "k", 0, 1); return err }()},
		{"GetObject", func() error { _, err := d.GetObject(ctx, "b", "k"); return err }()},
		{"GetObjectText", func() error { _, err := d.GetObjectText(ctx, "b", "k"); return err }()},
	}

	for _, tc := range checks {
		if !errors.Is(tc.err, ErrDisabled) {
			t.Fatalf("%s error = %v，期望 ErrDisabled", tc.name, tc.err)
		}
	}
}

func TestNewFactory(t *testing.T) {
	complete := Options{
		Env:             "dev",
		Enabled:         true,
		AccountID:       "acc",
		Region:          "auto",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		PrivateBucket:   "private",
		PublicBucket:    "public",
		PublicBaseURL:   "https://cdn.example.com",
	}

	cases := []struct {
		name    string
		opts    Options
		wantErr string
		wantR2  bool
	}{
		{name: "开关关闭", opts: Options{Env: "prod", Enabled: false}},
		{name: "dev 全空", opts: Options{Env: "dev", Enabled: true}},
		{name: "test 全空", opts: Options{Env: "test", Enabled: true}},
		{name: "prod 全空", opts: Options{Env: "prod", Enabled: true}, wantErr: "为空"},
		{
			name: "部分缺失",
			opts: func() Options {
				o := complete
				o.SecretAccessKey = ""
				return o
			}(),
			wantErr: "r2_secret_access_key",
		},
		{name: "配置完整", opts: complete, wantR2: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store, err := New(tc.opts)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("New() error = %v，期望包含 %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("New() 失败: %v", err)
			}
			if tc.wantR2 {
				if _, ok := store.(*R2); !ok {
					t.Fatalf("New() = %T，期望 *R2", store)
				}
				return
			}
			if _, ok := store.(Disabled); !ok {
				t.Fatalf("New() = %T，期望 Disabled", store)
			}
		})
	}
}

func TestNewR2Validation(t *testing.T) {
	if _, err := NewR2(R2Config{AccessKeyID: "k", SecretAccessKey: "s"}); err == nil {
		t.Fatal("缺少 account/endpoint 时应报错")
	}
	if _, err := NewR2(R2Config{Endpoint: "https://example.com"}); err == nil {
		t.Fatal("缺少 access key/secret 时应报错")
	}
}
