-- 回滚顺序与 up 相反：先删引用方 posts，再删被引用的 users
-- 会丢数据，只在测试库执行

DROP TABLE IF EXISTS posts;
DROP TABLE IF EXISTS users;
