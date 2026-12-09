-- down：回滚 000007。删列会丢失昵称/头像/角色/改密时间，只在测试库或确认可丢时执行。

-- 第 1 步：删审核队列索引。
DROP INDEX IF EXISTS idx_comments_pending_created_at_id;

-- 第 2 步：恢复大小写敏感的唯一索引，再删 lower(email) 索引。
-- 若库内已有仅大小写不同的重复邮箱，这一步会失败；先按 docs/runbook.md 去重。
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email ON users (email);
DROP INDEX IF EXISTS users_email_lower_uidx;

-- 第 3 步：删五列。role 列删除时 users_role_check 自动消失。
ALTER TABLE users DROP COLUMN IF EXISTS password_updated_at;
ALTER TABLE users DROP COLUMN IF EXISTS role;
ALTER TABLE users DROP COLUMN IF EXISTS avatar_url;
ALTER TABLE users DROP COLUMN IF EXISTS avatar_file_id;
ALTER TABLE users DROP COLUMN IF EXISTS nickname;
