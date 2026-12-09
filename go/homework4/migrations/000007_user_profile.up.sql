-- 000007 用户资料：昵称、头像绑定、角色与改密时间。
-- avatar_file_id 依赖 000006 的 files 表；ON DELETE SET NULL 保证文件被物理删除时不阻塞用户，
-- 正常的头像替换/解绑走应用层事务清 attached_at。

-- 第 1 步：加列。全部 IF NOT EXISTS，失败后可直接重跑。
ALTER TABLE users ADD COLUMN IF NOT EXISTS nickname varchar(50);
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_file_id bigint REFERENCES files(id) ON DELETE SET NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_url text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS role varchar(20);
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_updated_at timestamptz;

-- 第 2 步：回填存量数据。两条独立 UPDATE，各自只处理 NULL。
UPDATE users SET nickname = username WHERE nickname IS NULL;
UPDATE users SET role = 'user' WHERE role IS NULL;

-- 第 3 步：回填完成后再收紧约束。
ALTER TABLE users ALTER COLUMN nickname SET NOT NULL;
ALTER TABLE users ALTER COLUMN role SET DEFAULT 'user';
ALTER TABLE users ALTER COLUMN role SET NOT NULL;

-- 第 4 步：角色枚举。先删再加，迁移中断后重跑不会报 already exists。
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('user', 'admin'));

-- 第 5 步：索引。
-- 邮箱唯一性改为大小写不敏感：先建新索引再删旧索引，唯一性不出现空窗。
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS users_email_lower_uidx ON users (lower(email));
DROP INDEX IF EXISTS idx_users_email;

-- 审核队列只扫 pending 且未软删的评论，按提交时间升序、id 兜底。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comments_pending_created_at_id
  ON comments (created_at, id)
  WHERE status = 'pending' AND deleted_at IS NULL;
