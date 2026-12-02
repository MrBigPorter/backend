-- down
-- 有损：软删除的文章会在这里被物理删除
DELETE FROM posts WHERE deleted_at IS NOT NULL;

-- 先删新增的三个索引
DROP INDEX IF EXISTS idx_posts_status_created_at_id;
DROP INDEX IF EXISTS idx_posts_user_id_created_at_id;
DROP INDEX IF EXISTS idx_posts_deleted_at;


-- 再删 CHECK 约束
ALTER TABLE posts DROP CONSTRAINT IF EXISTS posts_status_check;

-- 最后删三列（view_count 的计数也会丢失）
ALTER TABLE posts DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE posts DROP COLUMN IF EXISTS view_count;
ALTER TABLE posts DROP COLUMN IF EXISTS status;