-- up
-- 第 1 步：加列，status 先允许 NULL
ALTER TABLE posts ADD COLUMN IF NOT EXISTS status text;
ALTER TABLE posts ADD COLUMN IF NOT EXISTS view_count bigint NOT NULL DEFAULT 0;
ALTER TABLE posts ADD COLUMN IF NOT EXISTS deleted_at timestamptz;

-- 第 2 步：回填旧文章
UPDATE posts SET status = 'published' WHERE status is NULL;

-- 第 3 步：新文章默认 draft，然后才能 NOT NULL
ALTER TABLE posts ALTER COLUMN status SET DEFAULT 'draft';
ALTER TABLE posts ALTER COLUMN status SET NOT NULL;

-- 第 4 步：CHECK 约束
ALTER TABLE posts ADD CONSTRAINT posts_status_check
 CHECK (status IN ('draft','published'));

-- 第 5 步：三个部分索引
-- 公开列表：查 published 且未删除，按时间倒序
CREATE INDEX IF NOT EXISTS  idx_posts_status_created_at_id 
  ON posts (status, created_at DESC, id DESC)
  WHERE deleted_at IS NULL;

-- 作者列表：查某个用户的文章，含草稿，按时间倒序
CREATE INDEX IF NOT EXISTS idx_posts_user_id_created_at_id
    ON posts (user_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;

-- 软删清理/审计：只关心已删除的行
CREATE INDEX IF NOT EXISTS idx_posts_deleted_at
    ON posts (deleted_at)
    WHERE deleted_at IS NOT NULL;