// Package storage 抽象对象存储。业务层只依赖 Store，不直接依赖 S3 SDK，
// 方便测试注入 fake，也方便以后更换存储实现。
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// ErrDisabled 表示上传功能未启用。上层据此返回 503，而不是把内部错误透传。
var ErrDisabled = errors.New("storage: upload disabled")

// ErrNotFound 表示对象不存在。上层据此区分“还没上传”和真正的存储故障。
var ErrNotFound = errors.New("storage: object not found")

// Store 是上传链路需要的对象存储能力。
//
// 对象存储没有目录：key 是扁平字符串，incoming/、files/、hls/ 只是前缀，
// Copy/Delete 不会“建目录”，只按完整 key 操作。
type Store interface {
	// PresignPut 生成直传 PUT 的签名 URL。key 必须由服务端生成，不能来自客户端。
	// size 会作为 Content-Length 参与签名：客户端只能上传恰好这么多字节，
	// 多传或少传都会被 R2 以签名不匹配拒绝（403）。content-type 同样参与签名。
	PresignPut(ctx context.Context, bucket, key, contentType string, size int64, ttl time.Duration) (string, error)

	// PresignGet 生成下载/播放的签名 URL。
	// opts 可指定 Content-Disposition，用于 PDF/ZIP 强制附件下载。
	PresignGet(ctx context.Context, bucket, key string, ttl time.Duration, opts GetOptions) (string, error)

	// Head 读取对象元数据。complete 用它核对实际大小与 Content-Type。
	Head(ctx context.Context, bucket, key string) (ObjectInfo, error)

	// Copy 把源对象复制到目标 key，支持跨桶（头像从私有桶复制到公开桶）。
	Copy(ctx context.Context, srcBucket, srcKey, dstBucket, dstKey string) error

	// Delete 删除单个对象。对象不存在应视为成功。
	Delete(ctx context.Context, bucket, key string) error

	// DeletePrefix 删除某个前缀下的全部对象，用于清理 HLS 输出。
	DeletePrefix(ctx context.Context, bucket, prefix string) error

	// GetRange 读取对象的一段字节，用于内容探测（前 256 KiB）。
	GetRange(ctx context.Context, bucket, key string, offset, length int64) ([]byte, error)

	// GetObject 以流式方式读取整个对象，供转码 worker 下载原视频。
	// 调用方负责 Close。
	GetObject(ctx context.Context, bucket, key string) (io.ReadCloser, error)

	// PutObject 由服务端直接写入对象，供转码 worker 上传 HLS 切片与 manifest。
	// 客户端上传走 PresignPut；这个方法只给可信的内部进程用。
	PutObject(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error

	// GetObjectText 读取小文本对象，用于 HLS manifest。
	GetObjectText(ctx context.Context, bucket, key string) (string, error)
}

// ObjectInfo 是 Head 返回的最小元数据集合，避免把 SDK 类型泄漏到业务层。
type ObjectInfo struct {
	Size        int64
	ContentType string
	ETag        string
}

// GetOptions 控制预签名 GET 的响应头。
type GetOptions struct {
	// ContentDisposition 为空时不覆盖；attachment 用于强制下载。
	ContentDisposition string
}
