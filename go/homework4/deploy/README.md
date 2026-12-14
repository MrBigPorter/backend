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
│   ├── observability/    # 与仓库 deploy/observability 同步：Loki/Alloy/Prometheus/Alertmanager/Grafana/Kafka exporter 配置
│   ├── .env              # 0600，非敏感插值
│   ├── runtime.env       # 0600，数据库/JWT/R2/观测密码与告警 SMTP
│   └── scripts/backup.sh
├── staging/              # 同上，换成 compose.staging.yml
├── backups/{prod,staging}/
├── tmp/worker/           # 65534:65534
└── caddy/Caddyfile
```

`app` 只绑 `127.0.0.1:8080/8081`；公网只开 Caddy 的 80/443。db/redis/kafka 不发布宿主端口。观测栈中带 Web/API 的四个宿主端口都只绑 `127.0.0.1`（Grafana 3000、Prometheus 9090、Loki 3100、Alertmanager 9093），Alloy 与 `kafka-exporter` 不发布宿主端口，不对外网开放。api/relay/worker/mail-worker 的指标端口 9091 也都不发布到宿主。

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

生产启用观测栈（`deploy.sh prod` 会自动带 `--profile observability`）前，还要在 `runtime.env` 填齐：

- `LOG_LEVEL=info`（`warn` 会过滤每 5 分钟心跳，导致 `ApiLogSilence` 误报、worker 心跳指标停止更新）、`LOG_FORMAT=json`、`METRICS_ENABLED=true`、`METRICS_BIND=0.0.0.0:9091`（api/relay/worker/mail-worker 共用同一份运行时变量；容器内监听 9091，不发布到宿主）；
- `GRAFANA_ADMIN_PASSWORD`、`ALERT_EMAIL_TO`、`ALERT_SMTP_HOST`、`ALERT_SMTP_PORT`、`ALERT_SMTP_FROM`；
- 需要认证时 `ALERT_SMTP_USER` / `ALERT_SMTP_PASSWORD` 成对填写；`ALERT_SMTP_REQUIRE_TLS` 按服务商设置（通常 `true`）。

`deploy.sh prod` 会在备份/迁移前检查这些变量非空，报错只列变量名不打印值。各变量含义见
[../docs/environment.md](../docs/environment.md) §3.4–§3.5 与 [../docs/observability.md](../docs/observability.md)。

## 3. 部署

固定顺序：**备份并校验可恢复 → 检查迁移非 dirty → 新镜像 expand 迁移 → 拉取/启动新镜像 → 健康检查与冒烟**。备份或迁移失败必须在启动新镜像前停止。

```bash
cd /opt/blog/prod

# 1) 备份并校验：backup.sh 自动检查非空、pg_restore -l 可读并生成 .sha256
out="$(./scripts/backup.sh /opt/blog/prod)"
(cd /opt/blog/backups/prod && sha256sum -c "$(basename "$out").sha256")

# 2) 检查迁移状态：必须 dirty=false；dirty=true 立即停止并按 runbook 人工处理
docker compose --profile tools -f compose.base.yml -f compose.prod.yml run --rm migrate version

# 3) 迁移（.env 已切到新 IMAGE_TAG；migrate 也需要 JWT_SECRET、KAFKA_BROKERS 和 config/）
docker compose --profile tools -f compose.base.yml -f compose.prod.yml run --rm migrate up

# 4) 拉镜像并启动（prod 启用观测栈；--env-file 让 Grafana/SMTP 等从 runtime.env 插值）
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile full --profile observability pull
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile full --profile observability up -d

# 5) 健康检查与冒烟：/healthz 只证明 DB 可连，还要请求本次新增业务接口
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:9090/-/ready
curl -fsS http://127.0.0.1:3000/api/health
```

正常发布直接执行 `deploy/scripts/deploy.sh prod`：脚本会自动追加 `--profile full --profile observability` 和
`--env-file .env --env-file runtime.env`，并在改动 `.env` 前完成观测变量预检；`migrate` 命令保持 `--profile tools` 不变。
`deploy.sh` 在健康检查失败（约 90 秒）时会自动恢复旧 `IMAGE_TAG` 并只重启 `api`。

重要发布前可在独立恢复库验证备份，不覆盖生产库：

```bash
c=(docker compose --env-file .env --env-file runtime.env -f compose.base.yml -f compose.prod.yml)
"${c[@]}" exec -T db sh -c 'createdb -U "$POSTGRES_USER" blog_restore'
"${c[@]}" exec -T db sh -c 'pg_restore -U "$POSTGRES_USER" -d blog_restore --no-owner --no-privileges --exit-on-error' < "$out"
"${c[@]}" exec -T db sh -c 'psql -U "$POSTGRES_USER" -d blog_restore -Atc "select version,dirty from schema_migrations;"'
"${c[@]}" exec -T db sh -c 'dropdb -U "$POSTGRES_USER" blog_restore'
```

staging 用 `compose.staging.yml`，且**不要**加 `--profile full`：R2 未配置时 worker 会退出并反复重启。
staging 默认不启用观测栈；如确需手动启用，显式加 `--profile observability`，并在 `deploy/.env` 或环境变量中
覆盖 `LOKI_PORT`、`PROMETHEUS_PORT`、`GRAFANA_PORT`、`ALERTMANAGER_PORT`，避免与同机 prod 的默认回环端口冲突；
同时填齐 `runtime.env` 的观测变量并以 `--env-file .env --env-file runtime.env` 启动。

配置静态校验（不启动容器，CI 的 lint job 也会跑）：

```bash
cd go/homework4 && make observability-config
bash scripts/test-observability-config.sh   # 临时副本负例回归，不改工作区
```

校验覆盖六个观测服务、worker 日志标签/观测网络/指标环境、Prometheus 目标映射（deploy 服务 `relay`/`worker` 对应逻辑 `service=relay`/`transcode-worker`）、13 条告警与 runbook 锚点、Alertmanager 抑制、两张看板、`kafka-exporter` 网络/无宿主端口与无真实凭据。

## 4. 回滚

首选回滚只切回旧镜像并重启 `api`，**不执行迁移、保留新 schema**：

```bash
cd /opt/blog/prod
# 先把 .env 的 IMAGE_TAG 改回上一个版本，再只重建 api：
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile full --profile observability \
  up -d --no-deps api
curl -fsS http://127.0.0.1:8080/healthz
```

staging 把 `compose.prod.yml` 换成 `compose.staging.yml`，不加 `--profile full`：

```bash
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.staging.yml up -d --no-deps api
```

要点：

- 回滚后 schema 仍停留在新版本（当前为 10），新表与新增数据（如 `tags`/`post_tags`）保留；再切回新镜像后仍可查到。
- 旧镜像不包含新增接口，相关路由返回 404 属预期；回滚后按旧版本能力做冒烟验收。
- **不要用旧镜像运行 `migrate up/down`**，也不要为回滚而执行 `migrate down`。
- `migrate down` 仅当 schema 本身必须回退、已停写并已备份时作为最后手段：`000009` down 会丢全部邮箱验证状态与未使用 token；`000010` down 会丢全部标签与文章标签关联（`posts` 保留）。数据不能丢时用 §3 的整库备份恢复。
- 迁移失败且 `dirty=true` 时停止发布，不强行 `force`，按 [../docs/runbook.md](../docs/runbook.md) §3.2 / §3.6 人工处理。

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

## 8. 观测栈运维（prod）

prod 启用 `--profile observability` 后会额外启动 `loki`、`alloy`、`grafana`、`prometheus`、`alertmanager`、`kafka-exporter` 六个容器，配置来自 `deploy/observability/`，与本地根 compose 使用同一份共享定义（见 [../docs/observability.md](../docs/observability.md)）。`relay`、`worker`（逻辑服务名 `transcode-worker`）与 `mail-worker` 属于 `full` profile，随 prod 正常启动并接入观测网络与日志采集（`blog_logs` 标签、`internal`/`egress`/`observability` 网络）。

- **资源要求**：compose 已给六个观测服务设上限（Loki 0.5 CPU/512m、Prometheus 0.5/512m、Grafana 0.5/512m、Alloy 0.25/256m、Alertmanager 0.25/256m、`kafka-exporter` 0.25/192m），合计约 2.25 CPU/2.2 GB 上限；VPS 还需给 db/api/worker 留余量，建议至少 4 GB 内存。Loki 7 天日志、Prometheus 15 天指标会占用宿主磁盘，需关注卷占用并设磁盘告警/清理策略。
- **Kafka 网络**：`kafka-exporter` 在共享文件只加入 `observability`，deploy 覆盖后额外加入 `internal` 以只读访问 `kafka:9092`；Kafka 本身不加入 `observability` 网络。exporter 没有任何宿主端口。
- **Docker socket 风险**：Alloy 只读挂载 `/var/run/docker.sock` 以读取容器日志。该 socket 权限很高，仅限受信宿主机启用观测栈，不要把 socket 挂进其它容器或暴露 Docker API；非默认 socket 可用 `DOCKER_SOCK` 指定；macOS Colima 本机演练保持默认 `/var/run/docker.sock`，不要把宿主 `$HOME/.colima/default/docker.sock` 填进去（容器 bind 源在 VM 内解析，会变成空目录）。
- **查看入口（均只绑 `127.0.0.1`，需要本机或 SSH 端口转发）**：
  - Grafana：`http://127.0.0.1:3000`，账号 `admin`，密码为 `runtime.env` 的 `GRAFANA_ADMIN_PASSWORD`；
  - Prometheus：`http://127.0.0.1:9090`（targets/rules/alerts）；
  - Loki：`http://127.0.0.1:3100`；
  - Alertmanager：`http://127.0.0.1:9093`（`/api/v2/alerts`）；
  - 应用与 worker 指标只在容器网络内：`api:9091`、`relay:9091`、`worker:9091`（逻辑 `service=transcode-worker`）、`mail-worker:9091`，`kafka-exporter:9308`（`service=kafka`），均由 Prometheus 抓取，宿主不发布 9091/9308；可在容器内用 `docker compose ... exec -T prometheus wget -qO- http://relay:9091/metrics` 验证。
  - 日志逻辑服务名：`api`、`relay`、`transcode-worker`（deploy 服务名 `worker`）、`mail-worker`；Loki 查询用 `{service="relay"}` 等逻辑名，不是 deploy 服务名或容器名。
- **查看日志/指标/告警**：

```bash
cd /opt/blog/prod
# 观测栈与业务容器日志
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile full --profile observability \
  logs -f api relay worker mail-worker loki alloy prometheus alertmanager grafana kafka-exporter
# 查看 Prometheus 抓取与告警
curl -s http://127.0.0.1:9090/api/v1/targets
curl -s http://127.0.0.1:9090/api/v1/rules
curl -s http://127.0.0.1:9093/api/v2/alerts
# 查看 Loki 规则（Loki 3.3.2）
curl -s http://127.0.0.1:3100/prometheus/api/v1/rules
```

告警触发后的排查与恢复步骤见 [../docs/runbook.md](../docs/runbook.md) 的「告警处置」以及各 worker/Kafka 小节；告警邮件来自 Alertmanager 配置的 SMTP，`send_resolved: true` 会在恢复后补发恢复邮件。`WorkerDown` 会按相同 `service` 抑制心跳/采样/积压告警，Kafka lag 告警仍然可见。

- **临时关闭观测栈（保留数据卷）**：

```bash
cd /opt/blog/prod
docker compose --env-file .env --env-file runtime.env \
  -f compose.base.yml -f compose.prod.yml --profile observability stop \
  loki alloy grafana prometheus alertmanager kafka-exporter
```

注意：重新执行 `deploy.sh prod` 或 `up -d` 会按 prod profile 再次拉起观测栈；**不要**对生产执行 `down -v`（会删掉数据库与观测数据卷）。如果只是排障临时停用，停用期间不产生日志/指标/告警，内存与端口释放后应尽快恢复。
