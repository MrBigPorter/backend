# Tasks

> 产品代码由用户编写，测试与文档由助手配合完成；每项都写明完成判据。本变更无数据库迁移，`make migrate-version` 保持为 10。

## 1. 配置项与启动校验

- [x] 1.1 在 `config/config.go` 增加 `SwaggerEnabled`、`CORSAllowedOrigins`、`TrustedProxies` 三个字段与 `CORSAllowedOriginList()`、`TrustedProxyList()` 辅助方法；`Load` 中设默认 `swagger_enabled` 为 `env != "prod"`，`config.dev.yaml` 写 `true`、`config.prod.yaml` 写 `false`，并在 `config/validate.go` 实现跨域 origin 与可信代理格式校验后接入 `Load`。判据：`go build ./...` 通过，配置缺省时现有测试不受影响
- [x] 1.2 配置测试覆盖：`cors_allowed_origins` 合法拆分去重与 `*`/带路径/尾斜杠拒绝；`trusted_proxies` 合法 IP/CIDR 拆分与非法值拒绝；`swagger_enabled` 在 dev/test 默认 true、prod 默认 false 且可被环境变量覆盖。判据：`TestCORSAllowedOriginList`、`TestValidateCORSRejectsInvalidOrigins`、`TestTrustedProxyList`、`TestValidateTrustedProxies`、`TestLoadSwaggerEnabledDefaults` 通过
- [x] 1.3 更新 `docs/environment.md` 的三项配置说明（默认值、格式、Caddy 反代场景示例）。判据：文档中的键名与 `config/config.go` 字段一致

## 2. 可信代理配置化

- [x] 2.1 `router` 增加 `WithTrustedProxies([]string)`，`New` 中移除硬编码 `SetTrustedProxies(nil)`，改为按传入列表设置并在失败时回退不信任任何代理；`internal/app/build.go` 传入 `cfg.TrustedProxyList()`。判据：未传选项的现有路由测试行为不变
- [x] 2.2 路由测试：默认空配置下携带伪造 `X-Forwarded-For` 仍取真实连接 IP；配置 `127.0.0.1/32` 时采信转发头；非可信来源仍忽略转发头。判据：`TestRouterTrustedProxiesDefaultIgnoresForwardedFor`、`TestRouterTrustedProxiesConfiguredUsesForwardedFor`、`TestRouterTrustedProxiesRejectsUntrustedSource` 通过
- [x] 2.3 部署与运维文档补可信代理：`deploy/compose.prod.yml` 的 api 环境增加 `TRUSTED_PROXIES: ${TRUSTED_PROXIES:-127.0.0.1/32}`，更新 `deploy/README.md`、`docs/runbook.md`、`docs/architecture.md` 并删除「上线前必须补 TRUSTED_PROXIES」的待办提示。判据：三处文档均给出同宿主机 Caddy 的配置示例与不配时的限流影响

## 3. Swagger 文档生成与托管

- [x] 3.1 引入 `swaggo/swag`、`swaggo/gin-swagger`、`swaggo/files` 依赖；`Makefile` 新增 `swagger` 目标（钉死 swag 版本）生成 `docs/swagger/docs.go|swagger.json|swagger.yaml`；`main.go` 添加通用 API 注解与 Bearer 安全定义。判据：连续执行两次 `make swagger` 输出一致且 `git diff -- docs/swagger` 为空，`go build ./...` 通过
- [x] 3.2 为所有公开、管理端与上传 handler 方法及 DTO 补 swag 注解（含认证/管理员标记、参数、响应、错误码），不写真实密钥、验证 token 或个人数据；重新生成 `docs/swagger/`。判据：`TestSwaggerDocCoversRegisteredRoutes`（生成文档的路径/方法与 Gin 实际注册路由一致）与 `TestSwaggerDocNoSensitiveExamples` 通过
- [x] 3.3 `router` 增加 `WithSwagger(bool)`：开启时注册 `GET /swagger/*any` 提供 UI 与 `doc.json`，关闭时不注册并由现有 `NoRoute` 返回 404；`internal/app/build.go` 传入 `cfg.SwaggerEnabled`。判据：`TestRouterSwaggerEnabledServesUIAndDoc`、`TestRouterSwaggerDisabledReturns404` 通过
- [x] 3.4 `.github/workflows/ci.yml` 的 lint job 增加钉死版本安装 swag、执行 `make swagger` 并 `git diff --exit-code -- docs/swagger`；更新 `docs/api.md` 增加 Swagger 访问说明与生产默认关闭说明，`docs/testing.md` 补充文档生成物校验口径。判据：按文档示例访问 `/swagger/index.html` 返回 200，YAML 语法正确

## 4. CORS 中间件

- [x] 4.1 新增 `middleware/cors.go`：`CORS(allowedOrigins []string)` 精确匹配允许列表，普通请求设置 `Access-Control-Allow-Origin`、`Vary: Origin`、`Access-Control-Expose-Headers: X-Request-ID`，永不设置 `Access-Control-Allow-Credentials`；预检 `OPTIONS`（带 `Origin` 与 `Access-Control-Request-Method`）在中间件内直接 204/或仅返回无 CORS 头，不进入后续处理；空允许列表不发任何跨域头。判据：`go test ./middleware` 中新增 CORS 用例通过
- [x] 4.2 `router` 增加 `WithCORS([]string)` 并在 `BodyLimit` 之后、`v1` 分组之前注册；`internal/app/build.go` 传入 `cfg.CORSAllowedOriginList()`。判据：`TestRouterCORSPreflightBypassesAuthAndRateLimit` 通过
- [x] 4.3 CORS 测试覆盖：允许来源预检 204 与头齐全、不允许来源不发头但业务响应正常、预检不带 `Authorization` 不返回 401、预检不进入业务 handler、无凭据头、空允许列表无头、并发预检无竞争。判据：`TestCORSAllowListPreflight`、`TestCORSPreflightSkipsAuth`、`TestCORSDisallowedOriginNoHeaders`、`TestCORSNoCredentialsHeader`、`TestCORSDisabledWhenEmpty`、`TestCORSConcurrentPreflightIsStateless`（`-race`）通过
- [x] 4.4 更新 `docs/api.md` 增加 CORS 行为与预检说明，`docs/architecture.md` 更新中间件顺序图，`docs/environment.md` 补生产配置示例。判据：按文档 `curl -X OPTIONS` 示例复现 204 与响应头

## 5. 集成验收与对抗性反查

- [x] 5.1 运行 smoke：用开发配置启动服务，验证 `/swagger/index.html` 与 `/swagger/doc.json` 可访问；`SWAGGER_ENABLED=false` 时两者 404；允许来源预检 204、非允许来源无 CORS 头；带伪造 `X-Forwarded-For` 在未配置可信代理时不影响客户端 IP。判据：命令输出与预期一致并记录到 `docs/test-report.md`
- [x] 5.2 全量测试：`TEST_DATABASE_URL=postgres://blog:blog@localhost:5433/blog_test?sslmode=disable go test -race -count=1 -v ./...` 零失败零跳过；用 `scripts/test-report-stats.sh <log>` 更新 `docs/test-report.md` 统计块并新增本节测试章节；`docs/requirements.md` 标注迭代 6 的 6a 已完成（迭代 6 整体仍为进行中，待 6b/6c）。判据：`make check-report TEST_LOG=<log>` 通过
- [x] 5.3 更新 `docs/testing.md` 的测试口径：Swagger 文档与路由一致性、CORS 预检不触发鉴权/限流、可信代理默认与显式配置三组用例的归属包。判据：文档中的测试名在代码中存在且归属包正确

## 6. 门禁与归档准备

- [x] 6.1 运行 `gofmt -l .`、`go vet ./...`、`make check-matrix ALL=1`、`TEST_DATABASE_URL=postgres://blog:blog@localhost:5433/blog_test?sslmode=disable make check-tests`。判据：全部命令退出码为 0
- [x] 6.2 运行 `openspec validate add-api-production --strict` 与 `openspec validate --specs`。判据：均输出 valid，既有 13 个主 spec 不回归

## 集成验收与对抗性反查

### 测试矩阵

| 维度 | 状态 | 验证落点 |
|---|---|---|
| 正例 | 覆盖 | 任务 1.2、2.2、3.3、3.4、4.2、4.3、5.1 |
| 反例 | 覆盖 | 任务 1.2、2.2、3.3、4.3 |
| 并发 | 覆盖 | 任务 4.3（`TestCORSConcurrentPreflightIsStateless`，`-race`） |
| 异常故障 | 覆盖 | 任务 1.2（非法配置启动失败）、5.2（全量 `-race`） |
| 生命周期 | 不适用 | 本变更无后台任务、持久化资源或运行期重载；三项配置只在进程启动时读取，由配置测试与启动校验覆盖 |
| 数据量 | 不适用 | CORS 匹配为允许列表 O(1) 查表，Swagger 为静态生成文件，不存在随数据量增长的路径 |
| 安全 | 覆盖 | 任务 2.2（伪造转发头）、3.2/3.3（生产默认隐藏与无敏感示例）、4.3（无凭据、未允许来源不发头）、6.2 |

## Workflow follow-up

- 用户确认提交后，按 `openspec-archive-change` 归档 `add-api-production`，同步 `api-documentation`、`cross-origin-access`、`runtime-hardening` 三个主 spec。
- 归档后运行 `openspec validate --specs` 并确认迭代 6 的 6a 状态写入文档。
