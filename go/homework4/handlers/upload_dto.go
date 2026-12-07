package handlers

import "time"

type presignRequest struct {
	Purpose     string `json:"purpose" binding:"required"`
	Filename    string `json:"filename" binding:"required"`
	ContentType string `json:"content_type" binding:"required"`
	SizeBytes   int64  `json:"size_bytes" binding:"required"`
}

type presignResponse struct {
	FileID    uint              `json:"file_id"`
	UploadURL string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expires_at"`
}

// metaResponse 是 GET /files/{id} 的返回体；无地址或未转码时对应字段为 null。
type metaResponse struct {
	FileID       uint       `json:"file_id"`
	Purpose      string     `json:"purpose"`
	Status       string     `json:"status"`
	Filename     string     `json:"filename"`
	ContentType  string     `json:"content_type"`
	SizeBytes    int64      `json:"size_bytes"`
	Width        *int       `json:"width"`
	Height       *int       `json:"height"`
	URL          *string    `json:"url"`
	URLExpiresAt *time.Time `json:"url_expires_at"`
	HLSStatus    *string    `json:"hls_status"`
	HLSURL       *string    `json:"hls_url"`
	CreatedAt    time.Time  `json:"created_at"`
}

// completeResponse 是完成确认的返回体；宽高与 hls_status 可为 null。
type completeResponse struct {
	FileID      uint      `json:"file_id"`
	Purpose     string    `json:"purpose"`
	Status      string    `json:"status"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	Width       *int      `json:"width"`
	Height      *int      `json:"height"`
	HLSStatus   *string   `json:"hls_status"`
	CreatedAt   time.Time `json:"created_at"`
}
