-- 000011：文章点赞与计数
-- 1) posts.like_count 记录已落库点赞数；CHECK 防止负数，默认 0
-- 2) post_likes 主键 (user_id, post_id) 保证同一用户重复点赞幂等
-- 3) 两个外键 ON DELETE CASCADE：物理删除用户或文章时清理点赞行
-- 4) 主键最左列是 user_id，按 post_id 查询/统计需要 idx_post_likes_post_id

ALTER TABLE posts
    ADD COLUMN like_count bigint NOT NULL DEFAULT 0 CHECK (like_count >= 0);

CREATE TABLE post_likes (
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    post_id bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, post_id)
);

CREATE INDEX idx_post_likes_post_id ON post_likes (post_id);
