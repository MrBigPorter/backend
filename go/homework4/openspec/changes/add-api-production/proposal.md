# Proposal

## Why

迭代 6 的目标是生产化收尾，而对外接口目前还差三块上线必备能力：没有可浏览的接口文档，前端跨域调用会被浏览器拦截，以及反向代理（Caddy）后 `router.New` 固定 `SetTrustedProxies(nil)`，Gin 取到的客户端 IP 全是反代地址，导致公开接口限流全站共用一个桶。`runtime-hardening` 规格已要求「显式配置可信代理」，但实现还没有配置入口。

## What Changes

- 新增 Swagger 文档：使用 swaggo 注解 +
  `github.com/swaggo/gin-swagger` 在 `/swagger/index.html` 提供 UI 与 `/swagger/doc.json`；`make swagger` 重新生成 `docs/swagger/`。
- 新增配置 `swagger_enabled`：dev/test 默认 `true`，prod 默认 `false`，关闭时 Swagger 路由返回 404。
- 新增 CORS 中间件与配置 `cors_allowed_origins`（逗号分隔完整 origin）；空值不发 CORS 头；允许列表精确匹配；预检 `OPTIONS` 在鉴权/限流之前返回 204；因认证用 Bearer，不启用 `Access-Control-Allow-Credentials`。
- 新增配置 `trusted_proxies`（逗号分隔 IP/CIDR）：空值等价现有 `SetTrustedProxies(nil)`；非空时传给 Gin；非法值在配置校验阶段启动失败。
- 部署配置补 `TRUSTED_PROXIES=127.0.0.1/32`（Caddy 在本机反代的场景）并同步部署/运行文档。
- 不新增数据库迁移，不改业务接口的请求/响应契约。

## Capabilities

### New Capabilities

- `api-documentation`: OpenAPI/Swagger 生成与托管、开关与生产隐藏、生成物与代码同步。
- `cross-origin-access`: CORS 允许列表、预检处理、响应头契约、配置校验与安全边界。

### Modified Capabilities

- `runtime-hardening`: 可信代理边界从「由代码决定」改为「由配置显式决定」，增加非法配置快速失败与部署配置要求。

## Impact

- 代码：`config/config.go`、`config/config.dev.yaml`、`config/config.prod.yaml`、`router/router.go`、新增 `middleware/cors.go`、各 `handlers/*.go` 的 swag 注解、`internal/app/build.go`、`Makefile`、`go.mod`。
- 生成物：`docs/swagger/`（`docs.go`、`swagger.json`、`swagger.yaml`）。
- 部署与文档：`.github/workflows/ci.yml` 增加生成物一致性检查、`deploy/compose.prod.yml`、`deploy/README.md`、`docs/environment.md`、`docs/runbook.md`、`docs/architecture.md`、`docs/api.md`、`docs/testing.md`、`docs/test-report.md`。
- 依赖：新增 `github.com/swaggo/swag`、`github.com/swaggo/gin-swagger`、`github.com/swaggo/files`（或等价 gin-swagger 包）。
- 非目标：不改业务接口字段、不做 API 鉴权文档门户、不做多级 CORS 通配符/正则、不接入运行时代理自动发现。
