package handlers

import (
	"blog/pkg/response"
	"blog/pkg/storage"
	"blog/repository"
	"blog/service"
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

// UploadHandler 持有上传业务服务。
type UploadHandler struct {
	files *service.FileService
}

// NewUploadHandler 注入已装配好的 FileService。
func NewUploadHandler(files *service.FileService) *UploadHandler {
	return &UploadHandler{files: files}
}

// UploadRoutes 注册上传相关路由；鉴权与超时由外层分组负责。
func (h *UploadHandler) UploadRoutes(rg *gin.RouterGroup) {
	rg.POST("/uploads/presign", h.Presign)
	rg.POST("/uploads/:id/complete", h.Complete)
	rg.GET("/files/:id", h.Get)
	rg.GET("/files/:id/download", h.DownLoad)
	rg.GET("/files/:id/stream", h.Stream)
	rg.GET("/files/:id/hls/index.m3u8", h.HLSManifest)
	rg.DELETE("/files/:id", h.Delete)
}

// 预签名
func (h *UploadHandler) Presign(ctx *gin.Context) {
	// 1. 输入：JSON 四个字段 + 从 context 拿 userID
	var input presignRequest
	if err := ctx.ShouldBindJSON(&input); err != nil {
		response.BadRequest(ctx, "参数不合法")
		return
	}

	userID, ok := currentUserID(ctx)
	if !ok {
		return
	}

	// 2. 业务校验与入库都在 service
	res, err := h.files.Presign(ctx.Request.Context(), userID, service.PresignInput{
		Purpose:     input.Purpose,
		ContentType: input.ContentType,
		Filename:    input.Filename,
		SizeBytes:   input.SizeBytes,
	})
	if err != nil {
		// 3. 哨兵错误逐个翻译成 HTTP；其他错误交给 respondInternal。
		switch {
		case errors.Is(err, service.ErrInvalidInput):
			response.BadRequest(ctx, "参数不合法")
		case errors.Is(err, service.ErrUnsupportedType):
			response.UnsupportedMediaType(ctx, "不支持的文件类型")
		case errors.Is(err, service.ErrFileTooLarge):
			response.PayloadTooLarge(ctx, "文件超过大小限制")
		case errors.Is(err, service.ErrQuotaExceeded):
			response.TooManyRequests(ctx, "上传配额已用完", 60)
		case errors.Is(err, storage.ErrDisabled):
			response.Unavailable(ctx, "上传功能暂不可用")
		default:
			respondInternal(ctx, err, "服务器内部错误")
		}
		return
	}

	// 4. 成功：签名 URL 不能进缓存
	ctx.Header("Cache-Control", "no-store")
	response.Created(ctx, presignResponse{
		FileID:    res.FileID,
		UploadURL: res.UploadURL,
		Method:    res.Method,
		Headers:   res.Headers,
		ExpiresAt: res.ExpiresAt,
	})
}

// Complete 完成确认：路径 id + 登录用户交给 service，错误逐个翻译。
func (h *UploadHandler) Complete(ctx *gin.Context) {
	// 1. 先解析路径 id，再确认登录用户；非法输入不碰数据库。
	fileID, ok := pathID(ctx)
	if !ok {
		return
	}
	userID, ok := currentUserID(ctx)
	if !ok {
		return
	}

	// 2. 校验、复制、状态更新都在 service；这里只负责错误映射。
	res, err := h.files.Complete(ctx.Request.Context(), userID, fileID)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNotFound), errors.Is(err, service.ErrObjectMissing):
			response.NotFound(ctx, "文件不存在或已失效")
		case errors.Is(err, service.ErrInvalidStatus):
			response.Conflict(ctx, "文件状态已变化，请重新发起上传")
		case errors.Is(err, service.ErrFileTooLarge):
			response.PayloadTooLarge(ctx, "文件超过大小限制")
		case errors.Is(err, service.ErrUnsupportedType):
			response.UnsupportedMediaType(ctx, "文件类型与声明不一致")
		case errors.Is(err, storage.ErrDisabled):
			response.Unavailable(ctx, "上传功能暂不可用")
		default:
			respondInternal(ctx, err, "服务器内部错误")
		}
		return
	}

	// 3. 成功：元数据不能进缓存。
	ctx.Header("Cache-Control", "no-store")
	response.Ok(ctx, completeResponse{
		FileID:      res.FileID,
		Purpose:     res.Purpose,
		Status:      res.Status,
		Filename:    res.Filename,
		ContentType: res.ContentType,
		SizeBytes:   res.SizeBytes,
		Width:       res.Width,
		Height:      res.Height,
		HLSStatus:   res.HLSStatus,
		CreatedAt:   res.CreatedAt,
	})
}

// Get 返回文件元数据与可访问地址；仅本人可读，他人文件按 404 处理。
func (h *UploadHandler) Get(ctx *gin.Context) {
	fileID, ok := pathID(ctx)
	if !ok {
		return
	}
	userID, ok := currentUserID(ctx)
	if !ok {
		return
	}

	res, err := h.files.Meta(ctx.Request.Context(), userID, fileID)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNotFound):
			response.NotFound(ctx, "文件不存在或已失效")
		case errors.Is(err, storage.ErrDisabled):
			response.Unavailable(ctx, "上传功能暂不可用")
		default:
			respondInternal(ctx, err, "服务器内部错误")
		}
		return
	}

	// 签名地址会过期，元数据不能进缓存。
	ctx.Header("Cache-Control", "no-store")
	response.Ok(ctx, metaResponse{
		FileID:       res.FileID,
		Purpose:      res.Purpose,
		Status:       res.Status,
		Filename:     res.Filename,
		ContentType:  res.ContentType,
		SizeBytes:    res.SizeBytes,
		Width:        res.Width,
		Height:       res.Height,
		URL:          res.URL,
		URLExpiresAt: res.URLExpiresAt,
		HLSStatus:    res.HLSStatus,
		HLSURL:       res.HLSURL,
		CreatedAt:    res.CreatedAt,
	})
}

// DownLoad 返回 302 到强制下载的签名 GET。
func (h *UploadHandler) DownLoad(ctx *gin.Context) {
	h.redirectToFile(ctx, h.files.Download)
}

// Stream 返回 302 到内联播放的签名 GET，Range 由 R2 处理。
func (h *UploadHandler) Stream(ctx *gin.Context) {
	h.redirectToFile(ctx, h.files.Stream)
}

// redirectToFile 两个接口共用：解析 id/用户、映射错误、302。
func (h *UploadHandler) redirectToFile(ctx *gin.Context,
	access func(context.Context, uint, uint) (*service.AccessResult, error)) {
	fileID, ok := pathID(ctx)
	if !ok {
		return
	}
	userID, ok := currentUserID(ctx)
	if !ok {
		return
	}

	res, err := access(ctx.Request.Context(), userID, fileID)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNotFound):
			response.NotFound(ctx, "文件不存在或已失效")
		case errors.Is(err, service.ErrInvalidStatus):
			response.Conflict(ctx, "文件尚未就绪")
		case errors.Is(err, storage.ErrDisabled):
			response.Unavailable(ctx, "上传功能暂不可用")
		default:
			respondInternal(ctx, err, "服务器内部错误")
		}
		return
	}

	// 签名 URL 是临时凭证，不能被缓存。
	ctx.Header("Cache-Control", "no-store")
	ctx.Redirect(http.StatusFound, res.URL)
}

// HLSManifest 返回改写后的 m3u8：切片行指向 R2 的短时签名 GET。
// 只有本人、且转码完成的视频可读；不缓存，避免签名 URL 被复用。
func (h *UploadHandler) HLSManifest(ctx *gin.Context) {
	fileID, ok := pathID(ctx)
	if !ok {
		return
	}
	userID, ok := currentUserID(ctx)
	if !ok {
		return
	}

	manifest, err := h.files.HLSManifest(ctx.Request.Context(), userID, fileID)
	if err != nil {
		switch {
		case errors.Is(err, repository.ErrNotFound):
			response.NotFound(ctx, "文件不存在或已失效")
		case errors.Is(err, service.ErrTranscodeNotReady):
			response.Conflict(ctx, "视频正在转码，请稍后再试")
		case errors.Is(err, service.ErrTranscodeFailed):
			response.Conflict(ctx, "视频转码失败，无法播放")
		case errors.Is(err, storage.ErrDisabled):
			response.Unavailable(ctx, "上传功能暂不可用")
		default:
			respondInternal(ctx, err, "服务器内部错误")
		}
		return
	}

	ctx.Header("Cache-Control", "no-store")
	ctx.Data(http.StatusOK, "application/vnd.apple.mpegurl", []byte(manifest))
}

// Delete 删除本人的文件；已删除再删仍返回 200。
func (h *UploadHandler) Delete(ctx *gin.Context) {
	fileID, ok := pathID(ctx)
	if !ok {
		return
	}
	userID, ok := currentUserID(ctx)
	if !ok {
		return
	}

	if err := h.files.Delete(ctx.Request.Context(), userID, fileID); err != nil {
		switch {
		case errors.Is(err, repository.ErrNotFound):
			response.NotFound(ctx, "文件不存在或已失效")
		case errors.Is(err, repository.ErrFileInUse):
			response.Conflict(ctx, "文件正在使用或转码中，无法删除")
		default:
			respondInternal(ctx, err, "服务器内部错误")
		}
		return
	}

	response.Ok(ctx, nil)
}
