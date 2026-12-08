-- 000006 只新建三张表；down 按外键依赖逆序删除。
-- 对象存储中的 incoming/、files/、avatars/、hls/ 不随迁移删除，
-- 由桶生命周期规则与 runbook 清理。
DROP TABLE IF EXISTS outbox;
DROP TABLE IF EXISTS video_transcodes;
DROP TABLE IF EXISTS files;
DROP INDEX IF EXISTS idx_outbox_published;
