-- 000010 回滚（有损）：所有标签与文章标签关联都会丢失，posts 数据保留
-- 先删 post_tags（其索引随表一起删除），再删 tags；
-- 顺序不能反：tags 被关联时，先删它需要先清掉 post_tags

DROP TABLE post_tags;

DROP TABLE tags;
