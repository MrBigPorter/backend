-- up
-- 000005：查询索引（标题搜索、热门文章、评论分页）
--
-- 三份索引共同的规则：
-- 1. WHERE 决定「哪些行进目录」，不是建索引的前置条件；
--    建索引时数据库扫全表，只抄符合条件的行，之后写入自动维护。
-- 2. 查询必须带上同样的条件，优化器才敢用这份部分索引；
--    漏了条件，它无法保证索引里包含查询需要的全部行。
-- 3. 条件对上也不保证一定用，优化器还会比较走索引和全表扫的成本。
--
-- CREATE INDEX CONCURRENTLY 不能在事务块内执行；
-- migrations/embed.go 已开启 MultiStatementEnabled，语句逐条执行。

-- 第 1 步：trigram 扩展，标题模糊搜索依赖它
-- pg_trgm 把字符串切成连续 3 个字符的片段（trigram），
-- 例如「生活小技巧」会切出「生活小」「活小技」等。
-- GIN 索引记录「片段 → 行 id」，所以 title ILIKE '%关键词%' 也能先查片段，
-- 不用逐行扫描；普通 B-tree 只能做前缀匹配，前导 % 用不上。
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

-- 第 2 步：标题搜索 GET /posts?q=
--
-- (title public.gin_trgm_ops)：
--   被索引的列只有 title；gin_trgm_ops 告诉索引按 trigram 切分标题。
--   这也是前导 % 的 ILIKE 能用上它的原因。
--
-- WHERE status='published' AND deleted_at IS NULL：
--   目录只收「已发布且未删除」的文章，草稿和已删除文章不进目录。
--   查询必须同样带上这两个条件，优化器才敢用这份索引。
--
-- 例：查询 title ILIKE '%生活小%' AND status='published' AND deleted_at IS NULL
--     → 查片段「生活小」→ 得到候选行 → 回表确认 → 返回结果。
CREATE INDEX CONCURRENTLY idx_posts_title_trgm
  ON posts USING gin (title public.gin_trgm_ops)
  WHERE status = 'published' AND deleted_at IS NULL;

-- 第 3 步：热门文章 GET /posts/hot
--
-- (view_count DESC, id DESC)：
--   目录内部按「浏览量从大到小，相同再按 id 从大到小」排好。
--   查询 ORDER BY view_count DESC, id DESC LIMIT 20 时，
--   直接读目录最前面 20 条，不需要把全部文章取出来再排序。
--
-- WHERE status='published' AND deleted_at IS NULL：
--   同样只收已发布、未删除的文章，目录更小。
--   查询条件必须带上这两个过滤，才能匹配这份部分索引。
CREATE INDEX CONCURRENTLY idx_posts_hot
  ON posts (view_count DESC, id DESC)
  WHERE status = 'published' AND deleted_at IS NULL;

-- 第 4 步：评论分页 GET /posts/:id/comments
--
-- (post_id, status, created_at ASC, id ASC)：
--   等值过滤列在前（post_id、status），排序列在后（created_at、id）。
--   查询 WHERE post_id=5 AND status='approved'
--        ORDER BY created_at ASC, id ASC
--   时，索引先定位到「这篇文章的已通过评论」，
--   且这段区间内部已经按时间排好，不需要额外 Sort。
--
-- 为什么 status 在括号里，而不是像文章索引那样放进 WHERE？
--   因为评论 status 有 pending/approved/rejected 多种值，
--   查询要选其中一种，所以它必须是目录里的列。
--
-- WHERE deleted_at IS NULL：
--   deleted_at 对所有查询都是「未删除」，是固定条件，
--   放进 WHERE 收窄目录，不必再占索引列。
CREATE INDEX CONCURRENTLY idx_comments_post_status_created_id
  ON comments (post_id, status, created_at ASC, id ASC)
  WHERE deleted_at IS NULL;
