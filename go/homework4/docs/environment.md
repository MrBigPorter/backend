# 环境配置（迭代 0）

## 1. 本机基础环境（一次性）

| 项 | 现状 | 要做 |
|---|---|---|
| Go | 1.27.4 已装 | — |
| Docker CLI | 29.6.1 已装 | — |
| Docker daemon（colima） | 运行中（Virtualization.Framework，aarch64） | 重启电脑后先 `colima start` |
| Docker Compose | v5.3.1 已装 | — |
| curl | 已装 | 冒烟脚本 |
| jq | 1.7.1 已装 | 从登录响应提取 token |
| psql | 18.4 已装 | 连 5433 验证 |
| make | GNU Make 3.81 已装 | 迭代 1 起用 |
| 端口 5432 | 本机 PG 18.4 占用 | 项目统一用 5433 |
| 端口 8080 | 空闲 | app HTTP |
| Git | homework4 不是仓库 | 迭代 6 加 CI 前再 init（可选） |

## 2. 数据库容器（compose 设计）

| 项 | 值 |
|---|---|
| 镜像 | postgres:18-alpine |
| 容器名 | blog-db |
| 账号/密码/库 | blog / blog / blog |
| 端口 | 宿主机 5433 → 容器 5432（仅开发期映射） |
| 数据卷 | pg_data:/var/lib/postgresql（18+ 新布局，数据在子目录 `18/docker`） |
| 健康检查 | pg_isready -U blog -d blog（5s 间隔） |

## 3. 应用环境变量

| 变量 | 开发值 | 说明 |
|---|---|---|
| DATABASE_URL | host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable | 容器内改为 host=db port=5432 |
| JWT_SECRET | 随便一个长字符串 | 生产必须 ≥32 字节并走 Secret |
| PORT | 8080 | 监听端口 |

- `.env` 不提交；`.env.example` 提交
- `go run` 不会自动读 `.env`：用 `set -a; source .env; set +a`，或装 direnv
- 迭代 1 换 Viper 后由配置文件 + 环境变量覆盖

## 4. Go 模块与依赖

- `go mod init blog`
- 依赖：gin、gorm.io/gorm、gorm.io/driver/postgres、golang-jwt/jwt/v5、golang.org/x/crypto（bcrypt）
- 国内网络可设 `GOPROXY=https://goproxy.cn,direct`
- 验证：`go mod tidy && go build ./...`

## 5. 工具按迭代引入

| 迭代 | 工具 | 用途 |
|---|---|---|
| 0 | curl、jq、Postman（可选） | 冒烟测试 |
| 1 | golang-migrate CLI、golangci-lint、make、Viper | 迁移、静态检查、命令入口、配置 |
| 3 | redis-cli（容器内） | 查缓存 key |
| 6 | swag CLI | 生成 Swagger |

## 6. 环境文件与忽略

- `.env`（本地，不提交）
- `.env.example`（提交，模板）
- `.gitignore`：`.env`、`*.log`
- 不使用 SQLite，不产生 blog.db

## 7. 验证清单

```bash
go version                                # go1.27.4
docker compose version                    # v5.x
colima status                             # running
docker compose up -d --wait db            # 拉起并等 healthy
psql "host=localhost port=5433 user=blog password=blog dbname=blog sslmode=disable" -c 'select 1'
set -a; source .env; set +a
go build ./...
go run .                                  # 代码阶段再执行
curl -s localhost:8080/healthz
```

## 8. 常见坑

| 坑 | 现象 | 解法 |
|---|---|---|
| 5432 被本机 PG 占用 | 端口冲突/连错库 | 统一用 5433 |
| colima 未启动 | cannot connect to docker daemon | `colima start` |
| `.env` 没被加载 | 连库用默认值或报错 | `source .env` 或用 direnv |
| 首次拉镜像慢 | up 卡住 | 等 pull，或先 `docker pull postgres:18-alpine` |
| 删卷丢数据 | 数据消失 | 备份 pg_data，别随意 `down -v` |
| sslmode=disable 用于生产 | 安全风险 | 仅本地开发 |
| 默认 JWT_SECRET 上线 | token 可伪造 | 生产换 Secret 并轮换 |

## 9. 阶段 1 不需要

Redis（迭代 3）、Prometheus/Swagger（迭代 6）、golang-migrate/测试库（迭代 1）、K8s/CI（迭代 6）。
