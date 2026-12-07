#!/usr/bin/env bash
# 在 GitHub Actions runner 上执行：把 deploy/ 同步到 VPS，再触发远程部署。
# 需要的环境变量见 deploy/README.md 的 Secrets 表。
set -euo pipefail

# 无论从哪里调用，都同步脚本上一级（deploy/）的内容。
deploy_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$deploy_dir"

: "${VPS_HOST:?VPS_HOST 未设置}"
: "${VPS_USER:?VPS_USER 未设置}"
: "${VPS_SSH_KEY:?VPS_SSH_KEY 未设置}"
: "${VPS_KNOWN_HOSTS:?VPS_KNOWN_HOSTS 未设置}"
: "${DEPLOY_PATH:?DEPLOY_PATH 未设置}"
: "${IMAGE_TAG:?IMAGE_TAG 未设置}"
: "${DEPLOY_ENV:?DEPLOY_ENV 未设置}"

# 这些值会被拼进远端 shell 命令，先做白名单校验，避免 tag/路径里带引号。
[[ "$IMAGE_TAG" =~ ^[A-Za-z0-9._-]{1,128}$ ]] || { echo "IMAGE_TAG 非法: $IMAGE_TAG" >&2; exit 2; }
[[ "$DEPLOY_ENV" =~ ^(staging|prod)$ ]] || { echo "DEPLOY_ENV 非法: $DEPLOY_ENV" >&2; exit 2; }
[[ "$DEPLOY_PATH" == /* && "$DEPLOY_PATH" != *"'"* ]] || { echo "DEPLOY_PATH 必须是绝对路径且不含单引号" >&2; exit 2; }

port="${VPS_PORT:-22}"
[[ "$port" =~ ^[0-9]{1,5}$ ]] || { echo "VPS_PORT 非法: $port" >&2; exit 2; }

install -d -m 0700 ~/.ssh
printf '%s\n' "$VPS_SSH_KEY" >~/.ssh/id_ed25519
chmod 600 ~/.ssh/id_ed25519
printf '%s\n' "$VPS_KNOWN_HOSTS" >~/.ssh/known_hosts
chmod 600 ~/.ssh/known_hosts

ssh_opts=(-p "$port" -o StrictHostKeyChecking=yes -o BatchMode=yes)

ssh "${ssh_opts[@]}" "$VPS_USER@$VPS_HOST" "mkdir -p '$DEPLOY_PATH'"

# .env / runtime.env 只存在 VPS 上；--delete 不会删被 exclude 的文件。
rsync -az --delete \
  --exclude .env \
  --exclude runtime.env \
  --exclude releases.log \
  -e "ssh ${ssh_opts[*]}" \
  ./ "$VPS_USER@$VPS_HOST:$DEPLOY_PATH/"

ssh "${ssh_opts[@]}" "$VPS_USER@$VPS_HOST" \
  "cd '$DEPLOY_PATH' && chmod +x scripts/*.sh && IMAGE_TAG='$IMAGE_TAG' ./scripts/deploy.sh '$DEPLOY_ENV'"
