#!/usr/bin/env bash
# 迁移前备份 PostgreSQL。用法：
#   ./scripts/backup.sh /opt/blog/prod [备份目录]
# 备份写在本机；生产必须再复制到 VPS 之外（R2 备份桶或另一台机器）。
set -euo pipefail
umask 077

env_dir="${1:?用法: backup.sh <staging|prod 目录> [备份目录]}"
env_name="$(basename "$env_dir")"
backup_dir="${2:-/opt/blog/backups/$env_name}"

mkdir -p "$backup_dir"
cd "$env_dir"

compose=(docker compose -f compose.base.yml -f "compose.$env_name.yml")
ts="$(date -u +%Y%m%dT%H%M%SZ)"
out="$backup_dir/blog-$env_name-$ts.dump"

# 容器内的 POSTGRES_* 来自 runtime.env，这里不 source 密钥。
"${compose[@]}" exec -T db sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' >"$out"

test -s "$out" || { echo "备份为空: $out" >&2; exit 1; }
"${compose[@]}" exec -T db pg_restore -l <"$out" >/dev/null || {
  echo "备份不可读: $out" >&2
  exit 1
}

sha256sum "$out" >"$out.sha256"
echo "$out"
