# 部署占位（VPS + Docker Compose）

当前 VPS 还没到位，这里只放可审查的部署文件，不连接任何真实机器。
本地开发继续用仓库根的 `docker-compose.yml`，两者互不影响。

## 1. 目录布局

VPS 上每个环境一份独立目录，compose project、卷、数据库、R2 桶和 JWT 都不共用：

```text
/opt/blog/
├── prod/
│   ├── compose.base.yml
│   ├── compose.prod.yml
│   ├── .env              # 0600，非敏感插值
│   ├── runtime.env       # 0600，数据库/JWT/R2
│   └── scripts/backup.sh
├── staging/              # 同上，换成 compose.staging.yml
├── backups/{prod,staging}/
├── tmp/worker/           # 65534:65534
└── caddy/Caddyfile
```

`app` 只绑 `127.0.0.1:8080/8081`；公网只开 Caddy 的 80/443。db/redis/kafka 不发布宿主端口。

## 2. 首次准备

```bash
# Ubuntu 24.04，root
apt-get update && apt-get install -y docker.io docker-compose-v2 caddy
systemctl enable --now docker caddy

useradd --create-home --shell /bin/bash deploy
usermod -aG docker deploy

install -d -o deploy -g deploy -m 0755 /opt/blog/prod /opt/blog/staging
install -d -o deploy -g deploy -m 0700 /opt/blog/backups/prod /opt/blog/backups/staging
install -d -o 65534 -g 65534 -m 0700 /opt/blog/tmp/worker
```

把本目录的 compose 文件、`scripts/` 和示例 env 同步到对应环境目录，再：

```bash
cp .env.example .env
cp runtime.env.example runtime.env
chmod 600 .env runtime.env
# 编辑 IMAGE_TAG、COMPOSE_PROJECT_NAME 和全部 CHANGE_ME
```

`runtime.env` 里 `POSTGRES_*` 与 `DATABASE_URL` 必须一致；`JWT_SECRET` 至少 32 字节。
生产 `UPLOAD_ENABLED=true` 时必须填完整 R2，缺字段会启动失败。

## 3. 部署

```bash
cd /opt/blog/prod

# 1) 拉镜像
docker compose -f compose.base.yml -f compose.prod.yml --profile full pull

# 2) 备份（迁移前必须做）
./scripts/backup.sh /opt/blog/prod

# 3) 迁移；migrate 也需要 JWT_SECRET、KAFKA_BROKERS 和 config/
docker compose -f compose.base.yml -f compose.prod.yml --profile tools run --rm migrate up

# 4) 启动
docker compose -f compose.base.yml -f compose.prod.yml --profile full up -d

# 5) 健康检查
curl -fsS http://127.0.0.1:8080/healthz
```

staging 用 `compose.staging.yml`，且**不要**加 `--profile full`：R2 未配置时 worker 会退出并反复重启。

## 4. 回滚

1. 改 `.env` 的 `IMAGE_TAG` 为上一个版本；
2. 跳过 migrate，直接 `docker compose ... up -d`；
3. 再查 `/healthz`。

生产 schema 默认向前修复，不用 `migrate down`。迁移失败且 `dirty=true` 时停止发布，按
[../docs/runbook.md](../docs/runbook.md) 人工处理。

## 5. 打 tag 自动发布（默认关闭）

`.github/workflows/release.yml` 由 `v*.*.*` tag 触发，流程固定为：

```text
tag vX.Y.Z
  └─ ci（复用 ci.yml）        测试/构建/扫描不过就停
       └─ publish              PUSH_IMAGES=true 才推 GHCR
            └─ deploy-staging  DEPLOY_ENABLED=true 才部署
                 └─ deploy-prod  GitHub Environment production 审批后部署
```

仓库变量（Settings → Variables）：

| 变量 | 默认 | 作用 |
|---|---|---|
| `PUSH_IMAGES` | 未设置（等价 false） | `true` 才构建并推 `ghcr.io/mrbigporter/backend-{api,relay,worker}` |
| `DEPLOY_ENABLED` | 未设置（等价 false） | `true` 才执行 SSH 部署 |
| `STAGING_URL` / `PRODUCTION_URL` | 可选 | Actions 页面上的环境链接 |

镜像 tag 为 `vX.Y.Z`、`sha-<short>`；不含 `-` 的正式版额外打 `latest`。部署只用 `vX.Y.Z`，不用 `latest`。

部署动作由 `scripts/remote-deploy.sh`（runner 上）和 `scripts/deploy.sh`（VPS 上）完成：
rsync 同步 `deploy/` → 备份 → 检查迁移是否 dirty → `migrate up` → `pull` → `up -d` →
轮询 `/healthz`（最多 90 秒）→ 失败则换回旧 `IMAGE_TAG` 并只重启 `api`。
`.env`、`runtime.env`、`releases.log` 不会被 rsync 覆盖或删除。

脚本拒绝不安全的 `IMAGE_TAG`（只允许字母、数字、`.`、`_`、`-`），`DEPLOY_ENV` 只接受
`staging`/`prod`，`DEPLOY_PATH` 必须是绝对路径。

## 6. GitHub Secrets 名称

只在需要部署时配置，值不要写进仓库：

| 名称 | 用途 |
|---|---|
| `VPS_HOST` | VPS 地址 |
| `VPS_PORT` | SSH 端口 |
| `VPS_USER` | `deploy` |
| `VPS_SSH_KEY` | ed25519 私钥 |
| `VPS_KNOWN_HOSTS` | 固定的 host key |
| `DEPLOY_PATH` | 如 `/opt/blog/prod` |
| `GHCR_USERNAME` / `GHCR_TOKEN` | 私有镜像只读拉取（可选） |

`VPS_PORT` 可省略，默认 22。若 GHCR 包是私有的，VPS 上要先做一次
`docker login ghcr.io`（用只读 token），否则 `deploy.sh` 的 `pull` 会 401。

真实 R2 验收另用 `R2_TEST_*`，不要复用生产桶。

## 7. 上线前别忘了

- 可信代理：`compose.prod.yml` 已给 api 注入 `TRUSTED_PROXIES: ${TRUSTED_PROXIES:-127.0.0.1/32}`，
  对应宿主机 Caddy 反代到 `127.0.0.1:8080` 的场景；改反代地址或 Docker 网桥来源时，
  在 `deploy/.env` 覆盖 `TRUSTED_PROXIES`（逗号分隔 IP/CIDR，只填真实反代网段）。
  不配置或填错会让 `ClientIP()` 取到代理 IP，全站共用限流桶、访问日志变成代理地址。
- Docker published port 会绕过 ufw，必须靠 `127.0.0.1:` 绑定，云安全组兜底。
- 单机备份防不了主机丢失；备份要复制到 VPS 之外，并定期做恢复演练。
- 单 app 容器 recreate 会有秒级停机；零停机要双副本 + Caddy 负载均衡，首版不做。
