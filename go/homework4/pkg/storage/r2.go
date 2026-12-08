package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// R2Config 是构造 S3 客户端所需的最小配置。
// 桶名不在这里：每个方法都显式传 bucket，避免把业务命名固定进客户端。
type R2Config struct {
	AccountID       string
	Endpoint        string
	Region          string
	AccessKeyID     string
	SecretAccessKey string
}

// R2 是 Cloudflare R2 的 S3 兼容实现。
type R2 struct {
	client    *s3.Client
	presigner *s3.PresignClient
}

var _ Store = (*R2)(nil)

// NewR2 构造 path-style 的 S3 客户端。
// R2 使用 https://<account_id>.r2.cloudflarestorage.com，region 固定 auto。
func NewR2(cfg R2Config) (*R2, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	if endpoint == "" {
		if strings.TrimSpace(cfg.AccountID) == "" {
			return nil, fmt.Errorf("storage: r2_account_id 和 r2_endpoint 不能同时为空")
		}
		endpoint = fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.AccountID)
	}
	if cfg.AccessKeyID == "" || cfg.SecretAccessKey == "" {
		return nil, fmt.Errorf("storage: R2 access key 和 secret 不能为空")
	}

	region := cfg.Region
	if region == "" {
		region = "auto"
	}

	awsCfg := aws.Config{
		Region:      region,
		Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})

	return &R2{
		client:    client,
		presigner: s3.NewPresignClient(client),
	}, nil
}

// PresignPut 把 Content-Length 一起签进去，限死客户端只能上传 size 字节。
// R2 不支持 POST policy（实测 501），但会校验签名头：多传/少传都返回 403。
func (r *R2) PresignPut(ctx context.Context, bucket, key, contentType string, size int64, ttl time.Duration) (string, error) {
	req, err := r.presigner.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(size),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("storage: presign put %s/%s: %w", bucket, key, err)
	}
	return req.URL, nil
}

func (r *R2) PresignGet(ctx context.Context, bucket, key string, ttl time.Duration, opts GetOptions) (string, error) {
	input := &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}
	if opts.ContentDisposition != "" {
		input.ResponseContentDisposition = aws.String(opts.ContentDisposition)
	}

	req, err := r.presigner.PresignGetObject(ctx, input, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("storage: presign get %s/%s: %w", bucket, key, err)
	}
	return req.URL, nil
}

func (r *R2) Head(ctx context.Context, bucket, key string) (ObjectInfo, error) {
	out, err := r.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return ObjectInfo{}, mapS3Error(err, "head", bucket, key)
	}
	return ObjectInfo{
		Size:        aws.ToInt64(out.ContentLength),
		ContentType: aws.ToString(out.ContentType),
		ETag:        aws.ToString(out.ETag),
	}, nil
}

func (r *R2) Copy(ctx context.Context, srcBucket, srcKey, dstBucket, dstKey string) error {
	// CopySource 必须是 URL 编码的 bucket/key；不编码时含空格或特殊字符的 key 会失败。
	source := url.PathEscape(srcBucket + "/" + srcKey)
	_, err := r.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(dstBucket),
		Key:        aws.String(dstKey),
		CopySource: aws.String(source),
	})
	if err != nil {
		return mapS3Error(err, "copy", srcBucket, srcKey)
	}
	return nil
}

func (r *R2) Delete(ctx context.Context, bucket, key string) error {
	// S3 的 DeleteObject 本身幂等：对象不存在也返回成功。
	_, err := r.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("storage: delete %s/%s: %w", bucket, key, err)
	}
	return nil
}

func (r *R2) DeletePrefix(ctx context.Context, bucket, prefix string) error {
	paginator := s3.NewListObjectsV2Paginator(r.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("storage: list %s/%s: %w", bucket, prefix, err)
		}
		if len(page.Contents) == 0 {
			continue
		}

		// ListObjectsV2 单页最多 1000 个，正好是 DeleteObjects 的上限。
		objects := make([]types.ObjectIdentifier, 0, len(page.Contents))
		for _, obj := range page.Contents {
			objects = append(objects, types.ObjectIdentifier{Key: obj.Key})
		}

		if _, err := r.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket),
			Delete: &types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		}); err != nil {
			return fmt.Errorf("storage: delete prefix %s/%s: %w", bucket, prefix, err)
		}
	}
	return nil
}

func (r *R2) GetRange(ctx context.Context, bucket, key string, offset, length int64) ([]byte, error) {
	if offset < 0 || length <= 0 {
		return nil, fmt.Errorf("storage: range offset=%d length=%d 非法", offset, length)
	}

	// Range 是闭区间：bytes=0-262143 表示前 262144 字节。
	end := offset + length - 1
	out, err := r.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
		Range:  aws.String(fmt.Sprintf("bytes=%d-%d", offset, end)),
	})
	if err != nil {
		return nil, mapS3Error(err, "range", bucket, key)
	}
	defer out.Body.Close()

	// LimitReader 兜底：即使服务端忽略 Range，也不会把整个对象读进内存。
	return io.ReadAll(io.LimitReader(out.Body, length))
}

func (r *R2) GetObject(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	out, err := r.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, mapS3Error(err, "get", bucket, key)
	}
	return out.Body, nil
}

// PutObject 把 body 写成一个对象。body 必须正好是 size 字节：
// S3 的 ContentLength 是签名/传输的一部分，对不上会直接报错。
func (r *R2) PutObject(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	_, err := r.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		Body:          body,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(contentType),
	})
	if err != nil {
		return fmt.Errorf("storage: put %s/%s: %w", bucket, key, err)
	}
	return nil
}

func (r *R2) GetObjectText(ctx context.Context, bucket, key string) (string, error) {
	body, err := r.GetObject(ctx, bucket, key)
	if err != nil {
		return "", err
	}
	defer body.Close()

	data, err := io.ReadAll(body)
	if err != nil {
		return "", fmt.Errorf("storage: read %s/%s: %w", bucket, key, err)
	}
	return string(data), nil
}

// mapS3Error 把 SDK 错误转成 storage 哨兵；目前只区分 404，其余保留原始错误链。
func mapS3Error(err error, op, bucket, key string) error {
	var respErr *awshttp.ResponseError
	if errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound {
		return fmt.Errorf("%w: %s %s/%s", ErrNotFound, op, bucket, key)
	}
	return fmt.Errorf("storage: %s %s/%s: %w", op, bucket, key, err)
}
