package repository

import "errors"

// ErrNotFound 表示按条件查询没有命中记录。
// repository 只翻译 gorm.ErrRecordNotFound；唯一键/外键错误保持原样，
// 让 service 继续用 constraint name 区分具体冲突。
var ErrNotFound = errors.New("repository: not found")
