package service

import "errors"

var (
	ErrInvalidInput       = errors.New("invalid input")
	ErrUsernameTaken      = errors.New("username taken")
	ErrEmailTaken         = errors.New("email taken")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrPostNotFound       = errors.New("not found the post")
	ErrCommentNotFound    = errors.New("comment not found")
	ErrForbidden          = errors.New("forbidden")
	ErrInvalidStatus      = errors.New("invalid status")
	ErrUnsupportedType    = errors.New("unsupported content type")
	ErrFileTooLarge       = errors.New("file too large")
	ErrQuotaExceeded      = errors.New("upload quota exceeded")
	ErrObjectMissing      = errors.New("uploaded object missing")

	ErrTranscodeNotReady = errors.New("transcode not ready")
	ErrTranscodeFailed   = errors.New("transcode failed")
	ErrManifestInvalid   = errors.New("invalid hls manifest")
)
