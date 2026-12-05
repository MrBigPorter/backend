-- down
-- 只删三个索引，不删除 pg_trgm 扩展：
-- 可能有其他查询依赖它，且删除扩展需要更高权限。
DROP INDEX IF EXISTS idx_posts_title_trgm;
DROP INDEX IF EXISTS idx_posts_hot;
DROP INDEX IF EXISTS idx_comments_post_status_created_id;