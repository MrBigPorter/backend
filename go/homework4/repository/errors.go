package repository

import "errors"

// ErrNotFound 表示按条件查询没有命中记录。
// repository 只翻译 gorm.ErrRecordNotFound；唯一键/外键错误保持原样，
// 让 service 继续用 constraint name 区分具体冲突。
var ErrNotFound = errors.New("repository: not found")

// ErrFileInUse 表示文件正被使用（已绑定头像）或正在转码，不能删除。
var ErrFileInUse = errors.New("repository: file in use")

// ErrQuotaExceeded 表示在事务内检查后，pending 数量或总字节配额已超限。
// service 把它映射成对外的 ErrQuotaExceeded（429）。
var ErrQuotaExceeded = errors.New("repository: quota exceeded")
