package app

import (
	"blog/models"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// errSchemaNotMigrated 是所有「数据库结构落后于代码」错误的共同标记。
// 调用方用 errors.Is 判断，打印交给上层，不在检查函数里 os.Exit。
var errSchemaNotMigrated = errors.New("数据库未迁移：请先执行 make migrate-up")

// postLifecycleColumns 是迭代 2 新增、启动时必须存在的列。
var postLifecycleColumns = []string{"status", "view_count", "deleted_at"}

// checkSchema 只检查、不改结构。建表/加列由 make migrate-up 负责。
func checkSchema(conn *gorm.DB) error {
	if !conn.Migrator().HasTable(&models.Comment{}) {
		return errSchemaNotMigrated
	}
	if !conn.Migrator().HasTable(&models.Post{}) {
		return fmt.Errorf("%w: posts 表不存在", errSchemaNotMigrated)
	}
	if !conn.Migrator().HasTable(&models.File{}) {
		return fmt.Errorf("%w: files 表不存在", errSchemaNotMigrated)
	}
	if !conn.Migrator().HasTable(&models.VideoTranscode{}) {
		return fmt.Errorf("%w: video_transcodes 表不存在", errSchemaNotMigrated)
	}
	if !conn.Migrator().HasTable(&models.Outbox{}) {
		return fmt.Errorf("%w: outbox 表不存在", errSchemaNotMigrated)
	}
	for _, col := range postLifecycleColumns {
		if !conn.Migrator().HasColumn(&models.Post{}, col) {
			return fmt.Errorf("%w: posts 缺少列 %s", errSchemaNotMigrated, col)
		}
	}
	return nil
}
