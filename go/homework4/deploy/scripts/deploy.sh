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

# 只读取变量值用于非空检查；错误信息只列变量名，不输出任何值。
runtime_env_file="${RUNTIME_ENV_FILE:-$env_dir/runtime.env}"

read_env_value() {
  local key="$1" line val="" trimmed
  if [ -n "${!key:-}" ]; then
    printf '%s' "${!key}"
    return 0
  fi
  [ -f "$runtime_env_file" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    trimmed="${line#"${line%%[![:space:]]*}"}"
    case "$trimmed" in
      ''|'#'*) continue ;;
      export\ *) trimmed="${trimmed#export }" ;;
    esac
    if [[ "$trimmed" == *=* ]] && [ "${trimmed%%=*}" = "$key" ]; then
      val="${trimmed#*=}"
      val="${val%"${val##*[![:space:]]}"}"
      case "$val" in
        \"*\") val="${val:1:${#val}-2}" ;;
        \'*\') val="${val:1:${#val}-2}" ;;
      esac
    fi
  done <"$runtime_env_file"
  printf '%s' "$val"
}

preflight_observability() {
  local key val missing=() smtp_user smtp_password
  if [ ! -f "$runtime_env_file" ]; then
    echo "prod 启用观测栈需要 runtime.env：$runtime_env_file 不存在" >&2
    exit 1
  fi
  for key in GRAFANA_ADMIN_PASSWORD ALERT_EMAIL_TO ALERT_SMTP_HOST ALERT_SMTP_PORT ALERT_SMTP_FROM; do
    val="$(read_env_value "$key")"
    [ -n "$val" ] || missing+=("$key")
  done
  smtp_user="$(read_env_value ALERT_SMTP_USER)"
  smtp_password="$(read_env_value ALERT_SMTP_PASSWORD)"
  if [ -n "$smtp_user" ] && [ -z "$smtp_password" ]; then
    missing+=("ALERT_SMTP_PASSWORD")
  fi
  if [ -z "$smtp_user" ] && [ -n "$smtp_password" ]; then
    missing+=("ALERT_SMTP_USER")
  fi
  if [ "${#missing[@]}" -gt 0 ]; then
    echo "prod 启用观测栈缺少必填变量或值为空：${missing[*]}" >&2
    echo "请在 $runtime_env_file 补齐（仅列出变量名，不输出变量值）" >&2
    exit 1
  fi
}

if [ "$env_name" = "prod" ]; then
  preflight_observability
fi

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
  # 生产启用观测栈；同时显式读取 .env 与 runtime.env 做插值（Grafana 密码来自 runtime.env）。
  compose+=(--profile full --profile observability --env-file .env --env-file runtime.env)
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
