package service

import (
	"blog/models"
	"blog/pkg/storage"
	"blog/repository"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	_ "golang.org/x/image/webp"
)

const transcodeTopic = "video.transcode.jobs"

type FileServiceOptions struct {
	PrivateBucket string // incoming/ 和附件最终对象所在桶
	PublicBucket  string // 头像最终对象所在桶
	PublicBaseURL string // 公开桶地址前缀（无尾斜杠），用于拼头像永久 URL

	PresignTTL      time.Duration // 图片/文档 PUT 签名有效期
	PresignTTLVideo time.Duration // 视频 PUT 签名有效期
	PendingTTL      time.Duration // pending 行过期时间
	FileURLTTL      time.Duration // 附件签名 GET 的有效期
	SegmentURLTTL   time.Duration // HLS segment 签名 GET 的有效期

	MaxPendingPerUser int   // 每用户未完成上传上限
	UserQuotaBytes    int64 // 每用户原始文件总配额

	AvatarMaxBytes   int64
	ImageMaxBytes    int64
	VideoMaxBytes    int64
	DocumentMaxBytes int64

	AvatarMaxDimension int // 头像每边像素上限
	ImageMaxDimension  int // 通用图片每边像素上限
}

type PresignInput struct {
	Purpose     string
	Filename    string
	ContentType string
	SizeBytes   int64
}

type PresignResult struct {
	FileID    uint
	UploadURL string
	Method    string
	Headers   map[string]string
	ExpiresAt time.Time
}

type CompleteResult struct {
	FileID      uint
	Purpose     string // avatar / attachment
	Status      string // ready
	Filename    string
	ContentType string
	SizeBytes   int64 // 实际大小
	Width       *int  // 非图片为 nil
	Height      *int
	HLSStatus   *string // 视频入队为 "queued"；非视频/未启用为 nil
	CreatedAt   time.Time
}

type MetaResult struct {
	FileID                                 uint
	Purpose, Status, Filename, ContentType string
	SizeBytes                              int64
	Width, Height                          *int
	CreatedAt                              time.Time
	URL                                    *string
	URLExpiresAt                           *time.Time
	HLSStatus                              *string
	HLSURL                                 *string
}

// 返回类型
type AccessResult struct {
	URL       string
	ExpiresAt time.Time
}

// 创建结构体
type FileService struct {
	files repository.FileRepository
	store storage.Store
	opts  FileServiceOptions
}

// 创建构造函数给外面调用
func NewFileService(files repository.FileRepository, store storage.Store, opts FileServiceOptions) *FileService {
	return &FileService{files: files, store: store, opts: opts}
}

// Presign 只做三件事：校验、写 pending、生成签名 PUT URL。
// 文件字节不经过这里，客户端拿到 URL 后直传 R2。
func (s *FileService) Presign(ctx context.Context, userID uint, in PresignInput) (*PresignResult, error) {
	// 1. purpose / content_type / 声明大小
	if in.Purpose != models.FilePurposeAvatar && in.Purpose != models.FilePurposeAttachment {
		return nil, fmt.Errorf("%w: purpose 只能是 avatar 或 attachment", ErrInvalidInput)
	}
	maxBytes, err := s.maxBytesFor(in.Purpose, in.ContentType)
	if err != nil {
		return nil, err
	}
	if in.SizeBytes <= 0 {
		return nil, fmt.Errorf("%w: size_bytes 必须大于 0", ErrInvalidInput)
	}
	if in.SizeBytes > maxBytes {
		return nil, ErrFileTooLarge
	}
	// 2. 文件名只用于展示，绝不进入对象 key
	name, err := sanitizeFilename(in.Filename)
	if err != nil {
		return nil, err
	}

	// 3. 插入 pending 行；ID 由数据库回填，所以 key 先用临时值占位。
	//    配额检查与插入在 repository 的同一个事务里完成（先锁用户行），
	//    并发 presign 不会读到同一个旧计数后一起插入。
	now := time.Now()
	tmp := fmt.Sprintf("tmp/%d/%d", userID, now.UnixNano())
	finalBucket := s.opts.PrivateBucket
	finalPrefix := "files"
	if in.Purpose == models.FilePurposeAvatar {
		finalBucket = s.opts.PublicBucket
		finalPrefix = "avatars"
	}
	expiresAt := now.Add(s.opts.PendingTTL)
	file := models.File{
		UserID:       userID,
		Purpose:      in.Purpose,
		IncomingKey:  "incoming/" + tmp,
		FinalBucket:  finalBucket,
		FinalKey:     finalPrefix + "/" + tmp,
		OriginalName: name,
		ContentType:  in.ContentType,
		SizeBytes:    in.SizeBytes,
		ExpiresAt:    &expiresAt,
	}
	if err := s.files.CreatePendingWithinQuota(ctx, &file, int64(s.opts.MaxPendingPerUser), s.opts.UserQuotaBytes); err != nil {
		if errors.Is(err, repository.ErrQuotaExceeded) {
			return nil, ErrQuotaExceeded
		}
		return nil, err
	}

	// 4. 现在才知道 ID，覆盖成正式 key。
	//    只更新 key，不传 status，所以行仍是 pending。
	incomingKey := fmt.Sprintf("incoming/%d/%d", userID, file.ID)
	finalKey := fmt.Sprintf("%s/%d/%d", finalPrefix, userID, file.ID)

	rows, err := s.files.CompleteIfPending(ctx, file.ID, userID, map[string]any{
		"incoming_key": incomingKey,
		"final_key":    finalKey,
	})
	if err != nil {
		return nil, err
	}
	if rows != 1 {
		return nil, fmt.Errorf("upload: pending 行状态已变化")
	}
	// 5. 生成签名 PUT URL：size_bytes 作为 Content-Length 参与签名，
	//    实际字节数不符会被 R2 拒绝，堵住「声明小、实传大」的配额绕过。
	ttl := s.opts.PresignTTL
	if in.ContentType == "video/mp4" || in.ContentType == "video/webm" {
		ttl = s.opts.PresignTTLVideo
	}
	url, err := s.store.PresignPut(ctx, s.opts.PrivateBucket, incomingKey, in.ContentType, in.SizeBytes, ttl)
	if err != nil {
		return nil, err
	}

	return &PresignResult{
		FileID:    file.ID,
		UploadURL: url,
		Method:    "PUT",
		Headers:   map[string]string{"Content-Type": in.ContentType},
		ExpiresAt: now.Add(ttl),
	}, nil

}

func (s *FileService) Complete(ctx context.Context, userID, fileID uint) (*CompleteResult, error) {
	// 1. 查行：不存在/非本人 404；已 ready 幂等返回；其他终态 409
	file, err := s.files.FindByIDAndUser(ctx, fileID, userID)
	if err != nil {
		return nil, err
	}
	switch file.Status {
	case models.FileStatusReady:
		return completeResult(file), nil
	case models.FileStatusPending:
		// 空的，什么都不做，直接跳出 switch 继续往下
	default:
		return nil, ErrInvalidStatus
	}
	if file.ExpiresAt != nil && time.Now().After(*file.ExpiresAt) {
		s.reject(ctx, file, "expired")
		return nil, ErrInvalidStatus
	}

	// 2. HEAD：对象存在、实际大小、Content-Type；刚 PUT 完的 404 做 3 次退避
	info, err := s.headWithRetry(ctx, s.opts.PrivateBucket, file.IncomingKey)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, ErrObjectMissing
		}
		return nil, err
	}
	maxBytes, err := s.maxBytesFor(file.Purpose, file.ContentType)
	if err != nil {
		return nil, err
	}
	if info.Size <= 0 || info.Size > maxBytes || info.Size > file.SizeBytes {
		s.reject(ctx, file, "size")
		return nil, ErrFileTooLarge
	}
	if info.ContentType != file.ContentType {
		s.reject(ctx, file, "content_type")
		return nil, ErrUnsupportedType
	}

	// 3. 读前 256 KiB 探测真实类型，必须与声明一致
	prefix, err := s.store.GetRange(ctx, s.opts.PrivateBucket, file.IncomingKey, 0, 256<<10)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, ErrObjectMissing
		}
		return nil, err
	}
	if detectMIME(prefix) != file.ContentType {
		s.reject(ctx, file, "magic")
		return nil, ErrUnsupportedType
	}

	// 4. 图片只读头部解尺寸，不解码整张图
	var width, height *int
	if strings.HasPrefix(file.ContentType, "image/") {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(prefix))
		if err != nil {
			s.reject(ctx, file, "decode")
			return nil, ErrUnsupportedType
		}
		maxDim := s.opts.ImageMaxDimension
		if file.Purpose == models.FilePurposeAvatar {
			maxDim = s.opts.AvatarMaxDimension
		}
		if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxDim || cfg.Height > maxDim {
			s.reject(ctx, file, "dimension")
			return nil, ErrFileTooLarge
		}
		width, height = &cfg.Width, &cfg.Height
	}

	// 5. 复制到最终 key；最终对象只能由服务端写入
	if err := s.store.Copy(ctx, s.opts.PrivateBucket, file.IncomingKey,
		file.FinalBucket, file.FinalKey); err != nil {
		return nil, err
	}

	// 6. 条件更新 pending → ready；视频在同一事务里另写工单与 outbox
	now := time.Now()
	updates := map[string]any{
		"status":       models.FileStatusReady,
		"size_bytes":   info.Size,
		"width":        width,
		"height":       height,
		"etag":         info.ETag,
		"completed_at": now,
		"expires_at":   nil,
		"error_code":   nil,
	}

	isVideo := file.ContentType == "video/mp4" || file.ContentType == "video/webm"

	var rows int64
	if isVideo {
		payload, mErr := json.Marshal(map[string]any{
			"file_id": file.ID,
			"attempt": 1,
		})
		if mErr != nil {
			// 还没写库：只清掉刚复制出的最终对象，行仍是 pending
			_ = s.store.Delete(ctx, file.FinalBucket, file.FinalKey)
			return nil, mErr
		}
		rows, err = s.files.CompleteVideoIfPending(ctx, file.ID, userID, updates,
			&models.VideoTranscode{
				Status:      models.TranscodeStatusQueued,
				MaxAttempts: 3,
				NextRunAt:   now,
			},
			&models.Outbox{
				Topic:        transcodeTopic,
				PartitionKey: strconv.FormatUint(uint64(file.ID), 10),
				Payload:      payload,
				AvailableAt:  now,
			})
	} else {
		rows, err = s.files.CompleteIfPending(ctx, file.ID, userID, updates)
	}

	if err != nil {
		// DB 出错但并发方可能已完成：先重查，避免误删对方刚定稿的对象
		if f2, e2 := s.files.FindByIDAndUser(ctx, file.ID, userID); e2 == nil &&
			f2.Status == models.FileStatusReady {
			return completeResult(f2), nil
		}
		_ = s.store.Delete(ctx, file.FinalBucket, file.FinalKey)
		return nil, err
	}
	if rows != 1 {
		// 并发输了：对象相同，不能删最终 key，只重查确认结果
		if f2, e2 := s.files.FindByIDAndUser(ctx, file.ID, userID); e2 == nil &&
			f2.Status == models.FileStatusReady {
			// 另一个 complete 赢了，final key 是它的，保留
			return completeResult(f2), nil
		}
		// 重查不是 ready，说明这条记录已经没有「完成」的可能：
		//   - ErrNotFound：并发的 delete 把记录删了
		//   - pending / rejected：janitor 已经把它处理成终态
		// 此时没有任何记录会指向这个 final key，删掉自己刚复制的那份，
		// 否则 R2 里会留下永远没人清理的无主对象（头像还在公开桶里，key 可猜）。
		_ = s.store.Delete(ctx, file.FinalBucket, file.FinalKey)
		return nil, ErrInvalidStatus
	}

	// 7. 尽力删暂存对象；失败只影响清理，不影响已 ready 的结果
	_ = s.store.Delete(ctx, s.opts.PrivateBucket, file.IncomingKey)

	file.Status = models.FileStatusReady
	file.SizeBytes = info.Size
	file.Width = width
	file.Height = height
	file.ETag = &info.ETag
	file.CompletedAt = &now
	file.ExpiresAt = nil

	res := completeResult(file)
	if isVideo {
		status := models.TranscodeStatusQueued
		res.HLSStatus = &status
	}
	return res, nil
}

// headWithRetry 只在对象暂未出现（404）时退避重试，其他错误立即返回。
func (s *FileService) headWithRetry(ctx context.Context, bucket, key string) (storage.ObjectInfo, error) {
	var lastErr error
	for i := 0; i < 3; i++ {
		info, err := s.store.Head(ctx, bucket, key)
		if err == nil {
			return info, nil
		}
		lastErr = err
		if !errors.Is(err, storage.ErrNotFound) {
			return storage.ObjectInfo{}, err
		}
		select {
		case <-ctx.Done():
			return storage.ObjectInfo{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return storage.ObjectInfo{}, lastErr
}

// reject 把校验失败的行标为 rejected 并删暂存；失败不覆盖原始错误。
func (s *FileService) reject(ctx context.Context, file *models.File, code string) {
	_, _ = s.files.CompleteIfPending(ctx, file.ID, file.UserID, map[string]any{
		"status":     models.FileStatusRejected,
		"error_code": code,
		"expires_at": nil,
	})
	_ = s.store.Delete(ctx, s.opts.PrivateBucket, file.IncomingKey)
}

func completeResult(file *models.File) *CompleteResult {
	return &CompleteResult{
		FileID:      file.ID,
		Purpose:     file.Purpose,
		Status:      file.Status,
		Filename:    file.OriginalName,
		ContentType: file.ContentType,
		SizeBytes:   file.SizeBytes,
		Width:       file.Width,
		Height:      file.Height,
		CreatedAt:   file.CreatedAt,
	}
}

// Meta 返回文件元数据和前端可直接使用的地址；只有本人能查。
//
// 地址规则：
//   - 头像在公开桶：拼 PublicBaseURL，永久有效，不签名；
//   - 附件在私有桶：现场签一个短时 GET，过期时间随响应返回；
//   - 未 ready 的文件还没有可访问对象，URL 留 nil。
//
// 视频额外补 hls_status / hls_url：只有 ready 的视频才建了转码工单，
// hls_url 只在转码完成（status=ready）时给出。
func (s *FileService) Meta(ctx context.Context, userID, fileID uint) (*MetaResult, error) {
	file, err := s.files.FindByIDAndUser(ctx, fileID, userID)
	if err != nil {
		return nil, err
	}

	res := &MetaResult{
		FileID:       file.ID,
		Purpose:      file.Purpose,
		Status:       file.Status,
		Filename:     file.OriginalName,
		ContentType:  file.ContentType,
		SizeBytes:    file.SizeBytes,
		Width:        file.Width,
		Height:       file.Height,
		CreatedAt:    file.CreatedAt,
		URL:          nil,
		URLExpiresAt: nil,
		HLSStatus:    nil,
		HLSURL:       nil,
	}

	// pending / rejected 还没有可访问对象，不签 URL。
	if file.Status == models.FileStatusReady {
		res.URL, res.URLExpiresAt, err = s.accessURL(ctx, file, storage.GetOptions{})
		if err != nil {
			return nil, err
		}
	}

	// 只有 ready 的视频才建了工单；非视频绝不查转码表。
	if file.Status == models.FileStatusReady && isVideoFile(file.ContentType) {
		job, err := s.files.FindTranscodeByFileID(ctx, fileID, userID)
		switch {
		case errors.Is(err, repository.ErrNotFound):
			// 没有工单不算错误：还没排队，hls_status 保持 nil
		case err != nil:
			return nil, err
		default:
			status := job.Status
			res.HLSStatus = &status
			if job.Status == models.TranscodeStatusReady {
				hlsURL := fmt.Sprintf("/api/v1/files/%d/hls/index.m3u8", fileID)
				res.HLSURL = &hlsURL
			}
		}
	}

	return res, nil
}

// hlsSegmentName 只接受 worker 生成的相对切片名：seg_00000.ts。
// manifest 里的其他行要么是 #EXT-* 注释，要么就是非法内容。
var hlsSegmentName = regexp.MustCompile(`^seg_[0-9]{5}\.ts$`)

// HLSManifest 读取私有桶里的 index.m3u8，把切片行改写成短时签名 GET。
//
// 只有本人、且转码 completed 的视频可读：
//   - 查不到文件/没有工单：repository.ErrNotFound（handler 按 404 处理）
//   - queued/processing：ErrTranscodeNotReady（409）
//   - failed：ErrTranscodeFailed（409）
//   - manifest 行不是合法切片名：ErrManifestInvalid（500，不返回半成品）
func (s *FileService) HLSManifest(ctx context.Context, userID, fileID uint) (string, error) {
	job, err := s.files.FindTranscodeByFileID(ctx, fileID, userID)
	if err != nil {
		return "", err
	}

	switch job.Status {
	case models.TranscodeStatusReady:
	case models.TranscodeStatusQueued, models.TranscodeStatusProcessing:
		return "", ErrTranscodeNotReady
	default:
		return "", ErrTranscodeFailed
	}
	if job.PlaylistKey == nil || job.HLSPrefix == nil {
		return "", ErrTranscodeFailed
	}

	manifest, err := s.store.GetObjectText(ctx, s.opts.PrivateBucket, *job.PlaylistKey)
	if err != nil {
		return "", err
	}

	prefix := *job.HLSPrefix
	return rewriteHLSManifest(ctx, manifest, func(ctx context.Context, name string) (string, error) {
		return s.store.PresignGet(ctx, s.opts.PrivateBucket,
			prefix+"/"+name, s.opts.SegmentURLTTL, storage.GetOptions{})
	})
}

// maxHLSSegments 限制一份 manifest 能引用的切片数，避免私有桶里的
// 异常对象导致无界内存与无界次数的逐段签名。
const maxHLSSegments = 10000

// rewriteHLSManifest 保留 #EXT-* 与空行，只把切片行换成签名 URL。
//
// 防御 manifest 注入/路径穿越：切片行必须精确匹配 seg_NNNNN.ts，
// 因此绝对 URL、../、其他文件名都会被拒绝；带 URI= 的标签也不原样透传。
func rewriteHLSManifest(ctx context.Context, manifest string,
	sign func(context.Context, string) (string, error)) (string, error) {
	lines := strings.Split(manifest, "\n")
	var b strings.Builder
	segments := 0
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		switch {
		case line == "":
			b.WriteString(line)
		case strings.HasPrefix(line, "#"):
			if strings.Contains(strings.ToUpper(line), "URI=") {
				return "", fmt.Errorf("%w: 不允许的标签 %q", ErrManifestInvalid, line)
			}
			b.WriteString(line)
		default:
			if !hlsSegmentName.MatchString(line) {
				return "", fmt.Errorf("%w: 非法切片行 %q", ErrManifestInvalid, line)
			}
			segments++
			if segments > maxHLSSegments {
				return "", fmt.Errorf("%w: 切片数超过上限 %d", ErrManifestInvalid, maxHLSSegments)
			}
			url, err := sign(ctx, line)
			if err != nil {
				return "", err
			}
			b.WriteString(url)
		}
		if i < len(lines)-1 {
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

// Download 返回强制下载的签名 GET；仅 ready 的附件可用。
func (s *FileService) Download(ctx context.Context, userID, fileID uint) (*AccessResult, error) {
	return s.accessFile(ctx, userID, fileID, storage.GetOptions{ContentDisposition: "attachment"})
}

// Stream 返回内联播放的签名 GET；Range/206 由 R2 直接处理。
func (s *FileService) Stream(ctx context.Context, userID, fileID uint) (*AccessResult, error) {
	return s.accessFile(ctx, userID, fileID, storage.GetOptions{ContentDisposition: "inline"})
}

// accessURL 按用途选择地址形式：头像走公开域名，附件现场签名。
func (s *FileService) accessURL(ctx context.Context, file *models.File, opts storage.GetOptions) (*string, *time.Time, error) {
	if file.Purpose == models.FilePurposeAvatar {
		url := s.opts.PublicBaseURL + "/" + file.FinalKey
		return &url, nil, nil
	}

	url, err := s.store.PresignGet(ctx, s.opts.PrivateBucket, file.FinalKey, s.opts.FileURLTTL, opts)
	if err != nil {
		return nil, nil, err
	}
	expiresAt := time.Now().Add(s.opts.FileURLTTL)
	return &url, &expiresAt, nil
}

// isVideoFile 判断是否需要转码；与 Complete 里的入队条件保持一致。
func isVideoFile(contentType string) bool {
	return contentType == "video/mp4" || contentType == "video/webm"
}

// detectMIME 只读文件头，返回标准 MIME。MP4/WebM 标准库认不全，单独判断。
func detectMIME(prefix []byte) string {
	if len(prefix) >= 12 && string(prefix[4:8]) == "ftyp" {
		switch string(prefix[8:12]) {
		case "M4A ", "M4B ", "M4P ":
			return "audio/mp4"
		case "heic", "heix", "heim", "heis", "hevc", "hevx", "mif1":
			return "image/heic"
		case "avif", "avis":
			return "image/avif"
		}
		return "video/mp4" // 未知 brand（3gp 等）保持旧行为
	}
	if len(prefix) >= 4 && prefix[0] == 0x1A && prefix[1] == 0x45 &&
		prefix[2] == 0xDF && prefix[3] == 0xA3 {
		return "video/webm"
	}
	// ZIP 有普通、空包、分卷三种头；标准库只认第一种。
	if len(prefix) >= 4 && prefix[0] == 'P' && prefix[1] == 'K' {
		switch {
		case prefix[2] == 3 && prefix[3] == 4,
			prefix[2] == 5 && prefix[3] == 6,
			prefix[2] == 7 && prefix[3] == 8:
			return "application/zip"
		}
	}
	return strings.Split(http.DetectContentType(prefix), ";")[0]
}
func (s *FileService) maxBytesFor(purpose, contentType string) (int64, error) {
	switch purpose {
	case models.FilePurposeAvatar:
		switch contentType {
		case "image/jpeg", "image/png", "image/webp":
			return s.opts.AvatarMaxBytes, nil
		}
	case models.FilePurposeAttachment:
		switch contentType {
		case "image/jpeg", "image/png", "image/webp":
			return s.opts.ImageMaxBytes, nil
		case "video/mp4", "video/webm":
			return s.opts.VideoMaxBytes, nil
		case "application/pdf", "application/zip":
			return s.opts.DocumentMaxBytes, nil
		}
	}
	return 0, ErrUnsupportedType
}

// sanitizeFilename 去掉路径和控制字符，限制 255 字节，只用于展示名。
func sanitizeFilename(name string) (string, error) {
	name = strings.Replace(name, "\\", "/", -1)
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}

	var b strings.Builder
	for _, r := range name {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	name = strings.TrimSpace(b.String())

	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("%w: 文件名不合法", ErrInvalidInput)
	}

	if len(name) > 255 {
		cut := 255
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return name, nil
}

// accessFile 查行 → 校验 ready 与用途 → 按 disposition 签名。
func (s *FileService) accessFile(ctx context.Context, userID, fileID uint, opts storage.GetOptions) (*AccessResult, error) {
	file, err := s.files.FindByIDAndUser(ctx, fileID, userID)
	if err != nil {
		return nil, err
	}
	if file.Status != models.FileStatusReady {
		return nil, ErrInvalidStatus
	}
	// 头像在公开桶，这里只签私有桶里的附件。
	if file.Purpose != models.FilePurposeAttachment {
		return nil, ErrInvalidStatus
	}

	url, expiresAt, err := s.accessURL(ctx, file, opts)
	if err != nil {
		return nil, err
	}
	if url == nil || expiresAt == nil {
		return nil, ErrInvalidStatus
	}
	return &AccessResult{URL: *url, ExpiresAt: *expiresAt}, nil
}

// Delete 删除本人的文件：先改库，再尽力删对象；R2 失败不影响结果。
func (s *FileService) Delete(ctx context.Context, userID, fileID uint) error {
	// 先取快照，成功后才知道要删哪些对象。
	// 已删除的文件这里查不到，属于幂等场景，跳过对象清理。
	file, fileErr := s.files.FindByIDAndUser(ctx, fileID, userID)
	if fileErr != nil && !errors.Is(fileErr, repository.ErrNotFound) {
		return fileErr
	}

	//删除
	if err := s.files.DeleteFile(ctx, fileID, userID); err != nil {
		return err
	}
	if file == nil {
		return nil
	}

	// 以下都是 best-effort：对象删不掉不影响已完成的数据库删除。
	if file.Status == models.FileStatusPending {
		_ = s.store.Delete(ctx, s.opts.PrivateBucket, file.IncomingKey)
		return nil
	}

	bucket := s.opts.PrivateBucket
	if file.Purpose == models.FilePurposeAvatar {
		bucket = s.opts.PublicBucket
	}
	_ = s.store.Delete(ctx, bucket, file.FinalKey)
	if isVideoFile(file.ContentType) {
		_ = s.store.DeletePrefix(ctx, s.opts.PrivateBucket, fmt.Sprintf("hls/%d/%d/", userID, fileID))
	}
	return nil
}

// BindAvatar 把本人的 ready 头像标记为使用中，返回公开 URL。
// 迭代 4 的 PUT /users/me 拿到 URL 后写入 users.avatar_file_id / avatar_url。
func (s *FileService) BindAvatar(ctx context.Context, userID, fileID uint) (string, error) {
	file, err := s.files.FindByIDAndUser(ctx, fileID, userID)
	if err != nil {
		return "", err
	}
	if file.Purpose != models.FilePurposeAvatar || file.Status != models.FileStatusReady {
		return "", ErrInvalidStatus
	}

	rows, err := s.files.AttachAvatar(ctx, fileID, userID)
	if err != nil {
		return "", err
	}
	if rows != 1 {
		return "", ErrInvalidStatus
	}
	return s.opts.PublicBaseURL + "/" + file.FinalKey, nil
}

// UnbindAvatar 清掉 attached_at；本来没绑定也返回 nil（幂等）。
func (s *FileService) UnbindAvatar(ctx context.Context, userID, fileID uint) error {
	_, err := s.files.DetachAvatar(ctx, fileID, userID)
	return err
}
