package storage

import (
	"context"
	"io"
	"time"
)

// Disabled 是上传未启用时的实现。所有方法都返回 ErrDisabled，
// 上层统一映射为 503，而不是让请求走到 nil 客户端 panic。
type Disabled struct{}

var _ Store = Disabled{}

func (Disabled) PresignPut(context.Context, string, string, string, int64, time.Duration) (string, error) {
	return "", ErrDisabled
}

func (Disabled) PresignGet(context.Context, string, string, time.Duration, GetOptions) (string, error) {
	return "", ErrDisabled
}

func (Disabled) Head(context.Context, string, string) (ObjectInfo, error) {
	return ObjectInfo{}, ErrDisabled
}

func (Disabled) Copy(context.Context, string, string, string, string) error {
	return ErrDisabled
}

func (Disabled) Delete(context.Context, string, string) error {
	return ErrDisabled
}

func (Disabled) DeletePrefix(context.Context, string, string) error {
	return ErrDisabled
}

func (Disabled) GetRange(context.Context, string, string, int64, int64) ([]byte, error) {
	return nil, ErrDisabled
}

func (Disabled) GetObject(context.Context, string, string) (io.ReadCloser, error) {
	return nil, ErrDisabled
}

func (Disabled) PutObject(context.Context, string, string, io.Reader, int64, string) error {
	return ErrDisabled
}

func (Disabled) GetObjectText(context.Context, string, string) (string, error) {
	return "", ErrDisabled
}
