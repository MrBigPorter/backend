-- 000011 回滚（有损）：所有点赞记录与已落库点赞计数丢失，posts 其余数据保留
DROP TABLE post_likes;

ALTER TABLE posts DROP COLUMN like_count;
