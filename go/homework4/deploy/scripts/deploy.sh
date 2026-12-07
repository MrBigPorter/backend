#!/usr/bin/env bash
# 在 VPS 上执行一次部署：备份 → 迁移 → 启动 → 健康检查 → 失败回滚。
# 用法：IMAGE_TAG=v1.2.3 ./scripts/deploy.sh <staging|prod>
set -euo pipefail

env_name="${1:?用法: deploy.sh <staging|prod>}"
case "$env_name" in
  staging) app_port=8081 ;;
  prod) app_port=8080 ;;
  *) echo "未知环境: $env_name" >&2; exit 2 ;;
esac

env_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$env_dir"

new_tag="${IMAGE_TAG:?IMAGE_TAG 未设置}"
# 只接受安全的 tag 字符；不允许空、空格、引号或斜杠。
[[ "$new_tag" =~ ^[A-Za-z0-9._-]{1,128}$ ]] || { echo "IMAGE_TAG 非法: $new_tag" >&2; exit 2; }
[ -f .env ] || { echo "缺少 $env_dir/.env" >&2; exit 1; }
old_tag="$(awk -F= '/^IMAGE_TAG=/{v=$2} END{print v}' .env)"
[ -n "$old_tag" ] || { echo ".env 缺少 IMAGE_TAG" >&2; exit 1; }

# staging 与 prod 共用一把锁，避免同时迁移。
exec 9>"${TMPDIR:-/tmp}/blog-deploy.lock"
flock -n 9 || { echo "已有部署在执行" >&2; exit 1; }

compose=(docker compose)
migrate_cmd=(docker compose)
if [ "$env_name" = "prod" ]; then
  compose+=(--profile full)
fi
compose+=(-f compose.base.yml -f "compose.$env_name.yml")
migrate_cmd+=(--profile tools -f compose.base.yml -f "compose.$env_name.yml")

set_tag() {
  local value="$1" tmp
  tmp="$(mktemp "$env_dir/.env.XXXXXX")"
  awk -v tag="$value" '
    BEGIN { done = 0 }
    /^IMAGE_TAG=/ { print "IMAGE_TAG=" tag; done = 1; next }
    { print }
    END { if (!done) print "IMAGE_TAG=" tag }
  ' "$env_dir/.env" >"$tmp"
  chmod 600 "$tmp"
  mv "$tmp" "$env_dir/.env"
}

echo "==> $env_name: $old_tag -> $new_tag"

echo "==> 备份数据库"
"$env_dir/scripts/backup.sh" "$env_dir"

# migrate 服务和新 app 用同一份 IMAGE_TAG，所以迁移前先改 .env。
set_tag "$new_tag"

echo "==> 检查迁移状态"
version_out="$("${migrate_cmd[@]}" run --rm migrate version 2>&1)" || {
  set_tag "$old_tag"
  echo "$version_out" >&2
  echo "迁移状态检查失败，已恢复 IMAGE_TAG" >&2
  exit 1
}
echo "$version_out"
if grep -q 'dirty=true' <<<"$version_out"; then
  set_tag "$old_tag"
  echo "数据库处于 dirty 状态，停止部署；按 runbook 人工处理" >&2
  exit 1
fi

echo "==> 执行迁移"
if ! "${migrate_cmd[@]}" run --rm migrate up; then
  set_tag "$old_tag"
  echo "迁移失败，已恢复 IMAGE_TAG；旧 app 未重启" >&2
  exit 1
fi

echo "==> 拉取镜像"
"${compose[@]}" pull

echo "==> 启动"
"${compose[@]}" up -d --remove-orphans

healthy=0
for _ in $(seq 1 45); do
  if curl -fsS "http://127.0.0.1:$app_port/healthz" >/dev/null 2>&1; then
    healthy=1
    break
  fi
  sleep 2
done

if [ "$healthy" = "1" ]; then
  echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) env=$env_name tag=$new_tag old=$old_tag status=ok" >>"$env_dir/releases.log"
  echo "==> 部署成功: $new_tag"
  exit 0
fi

echo "健康检查失败，回滚到 $old_tag" >&2
set_tag "$old_tag"
"${compose[@]}" up -d --no-deps api || true
echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) env=$env_name tag=$new_tag old=$old_tag status=rollback" >>"$env_dir/releases.log"
exit 1
