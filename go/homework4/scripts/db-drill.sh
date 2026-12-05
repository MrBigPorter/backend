#!/usr/bin/env bash
# 000005 迁移演练，一条命令跑完：
#   造数 → 正常迁移（计时）→ 注入失败 → 查看坏索引 → 按 runbook 恢复 → 验收
#
# 用法：
#   make db-drill
#   DRILL_DATABASE_URL='host=localhost port=5433 user=blog password=blog dbname=blog_drill sslmode=disable' \
#     bash scripts/db-drill.sh
#
# 只允许对独立演练库执行，默认 blog_mig005；拒绝 blog / postgres / template*。
set -euo pipefail
cd "$(dirname "$0")/.."

URL="${DRILL_DATABASE_URL:-host=localhost port=5433 user=blog password=blog dbname=blog_mig005 sslmode=disable}"

psql_do()  { psql "$URL" -v ON_ERROR_STOP=1 -q "$@"; }
psql_val() { psql "$URL" -qAt -c "$1"; }
say()      { printf '\n=== %s ===\n' "$*"; }
migrate()  { DATABASE_URL="$URL" go run ./cmd/migrate "$@"; }
show_indexes() {
  psql_val "select c.relname, i.indisvalid
            from pg_index i join pg_class c on c.oid = i.indexrelid
            where c.relname in ('idx_posts_title_trgm','idx_posts_hot','idx_comments_post_status_created_id')
            order by 1;"
}
show_counts() {
  psql_val "select (select count(*) from posts) || ' posts / ' || (select count(*) from comments) || ' comments'"
}

say "0. 检查目标库"
DBNAME=$(psql_val 'select current_database()')
case "$DBNAME" in
  blog|postgres|template0|template1|"") echo "拒绝：$DBNAME 不是演练库"; exit 1 ;;
esac
echo "目标库：$DBNAME"

say "1. 准备到版本 4"
if [ "$(psql_val "select to_regclass('public.schema_migrations') is not null")" != "t" ]; then
  migrate up
fi
ver=$(psql_val "select version from schema_migrations order by version desc limit 1")
if [ "$ver" -gt 4 ]; then
  migrate down $((ver - 4))
elif [ "$ver" -lt 4 ]; then
  migrate up
  ver=$(psql_val "select version from schema_migrations order by version desc limit 1")
  [ "$ver" -gt 4 ] && migrate down $((ver - 4))
fi
echo "当前版本：$(psql_val 'select version, dirty from schema_migrations order by version desc limit 1')"

say "2. 造数（仅当 posts 为空）"
if [ "$(psql_val 'select count(*) from posts')" = "0" ]; then
  psql_do <<'SQL'
INSERT INTO users (username, email, password)
SELECT 'vol_user_' || g, 'vol_user_' || g || '@example.com', 'hash'
FROM generate_series(1, 100) g
ON CONFLICT (username) DO NOTHING;

INSERT INTO posts (title, content, user_id, status, view_count, created_at, updated_at)
SELECT 'volume post ' || g, 'content ' || g,
       (SELECT min(id) FROM users) + (g % 100),
       'published', g % 10000,
       now() - (g || ' seconds')::interval,
       now() - (g || ' seconds')::interval
FROM generate_series(1, 100000) g;

INSERT INTO comments (post_id, user_id, content, status, created_at, updated_at)
SELECT (SELECT min(id) FROM posts) + (g % 100000),
       (SELECT min(id) FROM users) + (g % 100),
       'comment ' || g, 'approved',
       now() - (g || ' seconds')::interval,
       now() - (g || ' seconds')::interval
FROM generate_series(1, 200000) g;

ANALYZE posts;
ANALYZE comments;
SQL
fi
echo "行数：$(show_counts)"

now_ms() { python3 -c 'import time; print(int(time.time()*1000))'; }

say "3. 正常迁移 4→5（计时）"
start=$(now_ms)
migrate up
echo "耗时：$(( $(now_ms) - start ))ms"
show_indexes

say "4. 打回版本 4"
migrate down 1

say "5. 注入失败：100ms 语句超时，让 CREATE INDEX CONCURRENTLY 失败"
psql_do -c "ALTER DATABASE \"$DBNAME\" SET statement_timeout = '100ms'"
if migrate up; then
  echo "预期失败，但迁移成功了——请检查数据集大小"
else
  echo "迁移按预期失败"
fi
psql_do -c "ALTER DATABASE \"$DBNAME\" RESET statement_timeout"

say "6. 失败后的状态"
psql_val "select version, dirty from schema_migrations order by version desc limit 1"
show_indexes

say "7. 按 runbook 3.2 恢复"
for idx in idx_posts_title_trgm idx_posts_hot idx_comments_post_status_created_id; do
  psql_do -c "DROP INDEX CONCURRENTLY IF EXISTS $idx"
done
migrate force 4
migrate up

say "8. 验收"
psql_val "select version, dirty from schema_migrations order by version desc limit 1"
show_indexes
echo "行数：$(show_counts)"
echo "完成：版本应为 5 dirty=false，三个索引 indisvalid=t，行数不变。"
