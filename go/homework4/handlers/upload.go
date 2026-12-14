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

// Presign 处理 POST /api/v1/uploads/presign。
//
// @Summary 申请上传预签名
// @Description 返回 R2 预签名 POST 上传地址；按用途（avatar/attachment）校验大小与类型，按用户限流。
// @Tags uploads
// @Security Bearer
// @Accept json
// @Produce json
// @Param request body presignRequest true "预签名请求体"
// @Success 201 {object} response.Response{data=presignResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 413 {object} response.Response "文件超过大小限制（41300）"
// @Failure 415 {object} response.Response "不支持的文件类型（41500）"
// @Failure 429 {object} response.Response "上传配额已用完或触发限流（42900）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Failure 503 {object} response.Response "上传功能暂不可用（50301）"
// @Router /api/v1/uploads/presign [post]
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
//
// @Summary 确认上传完成
// @Description 校验对象是否存在、类型与大小是否符合声明，并把文件状态更新为 ready。
// @Tags uploads
// @Security Bearer
// @Produce json
// @Param id path int true "文件 ID" minimum(1)
// @Success 200 {object} response.Response{data=completeResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文件不存在或已失效（40400）"
// @Failure 409 {object} response.Response "文件状态已变化（40900）"
// @Failure 413 {object} response.Response "文件超过大小限制（41300）"
// @Failure 415 {object} response.Response "文件类型与声明不一致（41500）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Failure 503 {object} response.Response "上传功能暂不可用（50301）"
// @Router /api/v1/uploads/{id}/complete [post]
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
//
// @Summary 获取文件元数据
// @Description 仅文件所有者可读，他人文件按 404 处理；返回签名访问地址与有效期。
// @Tags uploads
// @Security Bearer
// @Produce json
// @Param id path int true "文件 ID" minimum(1)
// @Success 200 {object} response.Response{data=metaResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文件不存在或已失效（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Failure 503 {object} response.Response "上传功能暂不可用（50301）"
// @Router /api/v1/files/{id} [get]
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

// DownLoad 处理 GET /api/v1/files/{id}/download，返回 302 到强制下载的签名 GET。
//
// @Summary 下载文件
// @Description 成功时 302 重定向到强制下载的签名地址；仅文件所有者可访问。
// @Tags uploads
// @Security Bearer
// @Param id path int true "文件 ID" minimum(1)
// @Success 302 {string} string "重定向到签名下载地址"
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文件不存在或已失效（40400）"
// @Failure 409 {object} response.Response "文件尚未就绪（40900）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Failure 503 {object} response.Response "上传功能暂不可用（50301）"
// @Router /api/v1/files/{id}/download [get]
func (h *UploadHandler) DownLoad(ctx *gin.Context) {
	h.redirectToFile(ctx, h.files.Download)
}

// Stream 处理 GET /api/v1/files/{id}/stream，返回 302 到内联播放的签名 GET，Range 由 R2 处理。
//
// @Summary 在线播放/预览文件
// @Description 成功时 302 重定向到内联播放的签名地址；仅文件所有者可访问，Range 由 R2 处理。
// @Tags uploads
// @Security Bearer
// @Param id path int true "文件 ID" minimum(1)
// @Success 302 {string} string "重定向到内联播放地址"
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文件不存在或已失效（40400）"
// @Failure 409 {object} response.Response "文件尚未就绪（40900）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Failure 503 {object} response.Response "上传功能暂不可用（50301）"
// @Router /api/v1/files/{id}/stream [get]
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
//
// @Summary 获取 HLS 播放清单
// @Description 仅文件所有者且转码完成的视频可读；返回 m3u8 文本，切片行指向短时签名 GET。
// @Tags uploads
// @Security Bearer
// @Produce application/vnd.apple.mpegurl
// @Param id path int true "文件 ID" minimum(1)
// @Success 200 {string} string "m3u8 清单文本"
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文件不存在或已失效（40400）"
// @Failure 409 {object} response.Response "视频正在转码或转码失败（40900）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Failure 503 {object} response.Response "上传功能暂不可用（50301）"
// @Router /api/v1/files/{id}/hls/index.m3u8 [get]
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
//
// @Summary 删除文件
// @Description 已删除再删仍返回 200（幂等）；正在使用或转码中的文件返回 409。
// @Tags uploads
// @Security Bearer
// @Produce json
// @Param id path int true "文件 ID" minimum(1)
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "文件不存在或已失效（40400）"
// @Failure 409 {object} response.Response "文件正在使用或转码中（40900）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/files/{id} [delete]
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
