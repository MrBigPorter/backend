-- 000009：邮箱验证
-- 1) users 增加 email_verified_at；存量用户回填为已验证，避免升级后被登录门禁锁死
-- 2) 新增 email_verification_tokens；表中只保存 token 的 SHA-256 哈希，不保存明文

ALTER TABLE users ADD COLUMN email_verified_at timestamptz NULL;

UPDATE users SET email_verified_at = now() WHERE email_verified_at IS NULL;

CREATE TABLE email_verification_tokens (
    id bigserial PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- SHA-256 十六进制，固定 64 字符；明文只出现在邮件链接里
    token_hash char(64) NOT NULL UNIQUE,
    expires_at timestamptz NOT NULL,
    -- 非空表示已被使用，用于保证单次使用
    used_at timestamptz NULL,
    -- 同时用于重发接口的 60 秒冷却判断
    created_at timestamptz NOT NULL DEFAULT now()
);

-- 每个用户最多一条未使用 token；生成新 token 时先失效旧的，并发插入由该索引仲裁
CREATE UNIQUE INDEX email_verification_tokens_user_unused_uidx
    ON email_verification_tokens (user_id)
    WHERE used_at IS NULL;

-- 供后续清理过期 token 使用
CREATE INDEX email_verification_tokens_expires_at_idx
    ON email_verification_tokens (expires_at);

-- 重发冷却按 user_id 取最近一条 created_at；没有这个索引，10 万行时会全表扫描。
-- 部分唯一索引只覆盖「未使用」的 token，不能替代这里「所有 token」的排序查询。
CREATE INDEX email_verification_tokens_user_created_idx
    ON email_verification_tokens (user_id, created_at DESC);
