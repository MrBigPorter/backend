-- 000010：标签系统
-- 1) tags 存标签名；name 唯一，保证同名标签只有一行，可被多篇文章复用
-- 2) post_tags 是文章与标签的多对多关联表
--    复合主键 (post_id, tag_id) 防止同一篇文章重复关联同一个标签
-- 3) 两个外键都 ON DELETE CASCADE：删文章或删标签时只清理关联行，
--    不会删除 posts 或 tags 里的数据，标签因此可以继续复用
-- 4) idx_post_tags_tag_id 用于「按标签反查文章」；
--    复合主键最左列是 post_id，单独按 tag_id 查询用不上它

CREATE TABLE tags (
    id bigserial PRIMARY KEY,
    name varchar(30) NOT NULL UNIQUE
);

CREATE TABLE post_tags (
    post_id bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    tag_id bigint NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (post_id, tag_id)
);

-- 按标签筛选文章时走这个索引：WHERE tag_id = ?
CREATE INDEX idx_post_tags_tag_id ON post_tags (tag_id);
