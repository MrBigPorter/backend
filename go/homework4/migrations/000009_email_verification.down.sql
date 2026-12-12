-- 000009 回滚（有损）：所有验证状态与未使用 token 都会丢失
-- 先删 token 表（其索引随表一起删除），再删 users 上的验证时间列

DROP TABLE email_verification_tokens;

ALTER TABLE users DROP COLUMN email_verified_at;
