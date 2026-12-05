#!/usr/bin/env bash
# 为分页、搜索、热门、索引验证造 10 万文章 + 20 万评论。
#
# 用法：
#   SEED_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
#     bash scripts/seed-large.sh
#   bash scripts/seed-large.sh '<dsn>' 100000 200000
#
# 只允许独立测试/演练库；拒绝 blog / postgres / template*。
# 可重复执行：先删掉 seed_large 用户的旧数据，再重新造。
# 造出的数据：90% published、10% draft，view_count 0–999，时间递减。
set -euo pipefail
cd "$(dirname "$0")/.."

# 支持两种调用：
#   bash scripts/seed-large.sh '<dsn>' [posts] [comments]
#   SEED_DATABASE_URL='<dsn>' bash scripts/seed-large.sh [posts] [comments]
# 第一个位置参数是纯数字时按 posts 解释，否则按 DSN 解释。
if [[ "${1:-}" =~ ^[0-9]+$ ]]; then
  URL=${SEED_DATABASE_URL:-}
  POSTS=$1
  COMMENTS=${2:-200000}
else
  URL=${1:-${SEED_DATABASE_URL:-}}
  POSTS=${2:-100000}
  COMMENTS=${3:-200000}
fi

if [ -z "$URL" ]; then
  echo "用法: SEED_DATABASE_URL='<dsn>' bash scripts/seed-large.sh [posts] [comments]" >&2
  exit 1
fi
case "$POSTS$COMMENTS" in
  *[!0-9]* | "")
    echo "posts/comments 必须是正整数" >&2
    exit 1
    ;;
esac

psql_do() { psql "$URL" -v ON_ERROR_STOP=1 -q "$@"; }
psql_val() { psql "$URL" -qAt -c "$1"; }

DBNAME=$(psql_val 'select current_database()')
case "$DBNAME" in
  blog | postgres | template0 | template1 | "")
    echo "拒绝：${DBNAME} 不是测试/演练库" >&2
    exit 1
    ;;
esac

echo "目标库：${DBNAME}，posts=${POSTS}，comments=${COMMENTS}"

psql_do -v posts="$POSTS" -v comments="$COMMENTS" <<'SQL'
BEGIN;

-- 先清旧数据：comments 会随 posts 级联删除，这里显式删一遍便于重跑。
DELETE FROM comments WHERE user_id IN (SELECT id FROM users WHERE username = 'seed_large');
DELETE FROM posts    WHERE user_id IN (SELECT id FROM users WHERE username = 'seed_large');
DELETE FROM users    WHERE username = 'seed_large';

INSERT INTO users (username, email, password, created_at, updated_at)
VALUES ('seed_large', 'seed_large@example.com', 'seed', now(), now());

INSERT INTO posts (title, content, user_id, status, view_count, created_at, updated_at)
SELECT 'seed 文章 ' || g,
       'seed content ' || g,
       u.id,
       CASE WHEN g % 10 = 0 THEN 'draft' ELSE 'published' END,
       g % 1000,
       now() - (g || ' seconds')::interval,
       now()
FROM generate_series(1, :posts) g
CROSS JOIN (SELECT id FROM users WHERE username = 'seed_large') u;

-- 评论均匀分到 seed 文章上：row_number 与 generate_series 取模关联。
WITH seed_posts AS (
  SELECT id,
         user_id,
         row_number() OVER (ORDER BY id) - 1 AS rn
  FROM posts
  WHERE user_id = (SELECT id FROM users WHERE username = 'seed_large')
)
INSERT INTO comments (post_id, user_id, content, status, created_at, updated_at)
SELECT p.id,
       p.user_id,
       'seed comment ' || g,
       'approved',
       now() - (g || ' seconds')::interval,
       now()
FROM generate_series(1, :comments) g
JOIN seed_posts p ON p.rn = (g - 1) % :posts;

COMMIT;
SQL

echo -n "完成："
psql_val "select (select count(*) from posts where user_id = (select id from users where username = 'seed_large')) || ' posts / ' || (select count(*) from comments where user_id = (select id from users where username = 'seed_large')) || ' comments'"
