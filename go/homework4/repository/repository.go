package repository

import "gorm.io/gorm"

// selectUserPublic 是文章/评论加载作者时统一的列投影。
// 只查 id、username、nickname、avatar_url；
// password、email、token_version、role、avatar_file_id 不会离开数据库。
func selectUserPublic(db *gorm.DB) *gorm.DB {
	return db.Select("id", "username", "nickname", "avatar_url")
}
