package service

import "errors"

var (
	ErrInvalidInput     = errors.New("invalid input")
	ErrUsernameTaken    = errors.New("username taken")
	ErrEmailTaken       = errors.New("email taken")
	ErrEmailNotVerified = errors.New("email not verified")
	// ErrInvalidVerificationToken 邮箱验证链接无效：缺失、乱码、过期、已使用或不存在。
	// handler 统一映射成 400/40000，不向客户端暴露具体原因。
	ErrInvalidVerificationToken = errors.New("invalid verification token")
	ErrInvalidCredentials       = errors.New("invalid credentials")
	// ErrResendTooSoon 重发验证邮件仍在 60 秒冷却内。
	// handler 映射成 429/42900，并带 Retry-After。
	ErrResendTooSoon   = errors.New("verification resend too soon")
	ErrPostNotFound    = errors.New("not found the post")
	ErrCommentNotFound = errors.New("comment not found")
	ErrForbidden       = errors.New("forbidden")
	ErrInvalidStatus   = errors.New("invalid status")
	ErrUnsupportedType = errors.New("unsupported content type")
	ErrFileTooLarge    = errors.New("file too large")
	ErrQuotaExceeded   = errors.New("upload quota exceeded")
	ErrObjectMissing   = errors.New("uploaded object missing")

	ErrTranscodeNotReady = errors.New("transcode not ready")
	ErrTranscodeFailed   = errors.New("transcode failed")
	ErrManifestInvalid   = errors.New("invalid hls manifest")

	// ErrWrongPassword 旧密码不对，或改密条件更新命中 0 行（已被并发改过）。
	ErrWrongPassword = errors.New("wrong password")
	// ErrCommentAlreadyReviewed 审核时评论已不在 pending，被另一个管理员抢先处理。
	ErrCommentAlreadyReviewed = errors.New("comment already reviewed")
	// ErrRoleForbidden 角色不允许执行该操作（如非 admin 调管理接口）。
	ErrRoleForbidden = errors.New("role forbidden")
	// ErrAvatarFileInvalid 绑定的文件不是本人上传的、用途不是 avatar、未就绪或已删除。
	ErrAvatarFileInvalid = errors.New("avatar file invalid")
	// ErrTooManyTags 一篇文章的标签数超过上限（去重后仍 >5）。
	// handler 映射成 400/40001，与普通参数错误（40000）区分。
	ErrTooManyTags = errors.New("too many tags")
	// ErrFileServiceUnavailable 文件服务未启用（上传功能关闭），头像绑定无法完成。
	ErrFileServiceUnavailable = errors.New("file service unavailable")
)
