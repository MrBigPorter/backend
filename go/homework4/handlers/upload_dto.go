package handlers

import "time"

type presignRequest struct {
	Purpose     string `json:"purpose" binding:"required" enums:"avatar,attachment" example:"attachment"` // 用途：avatar 头像 / attachment 附件
	Filename    string `json:"filename" binding:"required" example:"example.pdf"`                         // 原始文件名
	ContentType string `json:"content_type" binding:"required" example:"application/pdf"`                 // MIME 类型，必须在允许列表内
	SizeBytes   int64  `json:"size_bytes" binding:"required" example:"1024"`                              // 文件大小（字节），不能超过该用途上限
}

type presignResponse struct {
	FileID    uint              `json:"file_id" example:"1"`                                      // 文件 ID，后续 complete/get 使用
	UploadURL string            `json:"upload_url" example:"https://r2.example.com/incoming/1/1"` // R2 预签名上传地址
	Method    string            `json:"method" example:"POST"`                                    // 上传方法
	Headers   map[string]string `json:"headers"`                                                  // 上传时必须携带的请求头
	ExpiresAt time.Time         `json:"expires_at"`                                               // 上传地址过期时间（RFC3339）
}

// metaResponse 是 GET /files/{id} 的返回体；无地址或未转码时对应字段为 null。
type metaResponse struct {
	FileID       uint       `json:"file_id" example:"1"`                    // 文件 ID
	Purpose      string     `json:"purpose" example:"attachment"`           // avatar / attachment
	Status       string     `json:"status" example:"ready"`                 // pending / ready / deleted / rejected
	Filename     string     `json:"filename" example:"example.pdf"`         // 原始文件名
	ContentType  string     `json:"content_type" example:"application/pdf"` // MIME 类型
	SizeBytes    int64      `json:"size_bytes" example:"1024"`              // 文件大小（字节）
	Width        *int       `json:"width" example:"0"`                      // 图片/视频宽度，未知为 null
	Height       *int       `json:"height" example:"0"`                     // 图片/视频高度，未知为 null
	URL          *string    `json:"url"`                                    // 短时签名访问地址，不可用时为 null
	URLExpiresAt *time.Time `json:"url_expires_at"`                         // 地址过期时间，不可用时为 null
	HLSStatus    *string    `json:"hls_status" example:"done"`              // 视频转码状态，非视频为 null
	HLSURL       *string    `json:"hls_url"`                                // HLS 清单地址，不可用时为 null
	CreatedAt    time.Time  `json:"created_at"`                             // 创建时间（RFC3339）
}

// completeResponse 是完成确认的返回体；宽高与 hls_status 可为 null。
type completeResponse struct {
	FileID      uint      `json:"file_id" example:"1"`                    // 文件 ID
	Purpose     string    `json:"purpose" example:"attachment"`           // avatar / attachment
	Status      string    `json:"status" example:"ready"`                 // ready
	Filename    string    `json:"filename" example:"example.pdf"`         // 原始文件名
	ContentType string    `json:"content_type" example:"application/pdf"` // MIME 类型
	SizeBytes   int64     `json:"size_bytes" example:"1024"`              // 文件大小（字节）
	Width       *int      `json:"width" example:"0"`                      // 图片/视频宽度，未知为 null
	Height      *int      `json:"height" example:"0"`                     // 图片/视频高度，未知为 null
	HLSStatus   *string   `json:"hls_status" example:"done"`              // 视频转码状态，非视频为 null
	CreatedAt   time.Time `json:"created_at"`                             // 创建时间（RFC3339）
}
