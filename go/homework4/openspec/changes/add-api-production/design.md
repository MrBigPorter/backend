# Design

## Context

- 现状（见 proposal.md）：[router/router.go](../../../router/router.go) 在 `New` 中硬编码 `r.SetTrustedProxies(nil)`；路由选项通过 `router.Option` 传入（`WithEnv`、`WithLogger` 等），`internal/app/build.go` 从 `config.Config` 组装选项，`New` 签名保持不变。
- 配置：`config/config.go` 的 `Load` 用 viper 设默认值并读取 `config/config.<env>.yaml`；跨字段/格式校验集中在 `config/validate.go`，用 `errors.Join` 一次报全部错误。
- 中间件顺序：`RequestID → AccessLog → Recovery → BodyLimit`，之后才按 public/protected/admin/upload 分组挂超时、鉴权与限流。
- 依赖：`go.mod` 目前没有 swaggo/gin-swagger，也没有 CORS 中间件。

## Goals / Non-Goals

**Goals:**

- 三条新配置项（`swagger_enabled`、`cors_allowed_origins`、`trusted_proxies`）走现有 config 加载与启动校验，非法值在监听前失败。
- Swagger 静态生成物入库，`make swagger` 可重复生成，CI 拦截漂移。
- CORS 预检在鉴权与限流之前由独立中间件直接返回，不进入业务路由。

**Non-Goals:**

- 不改业务 handler/DTO 的字段与错误码；不做 API 文档鉴权门户；不做 CORS 通配符、正则或多 domain 层级匹配；不做可信代理自动发现。

## Decisions

### 1. Swagger：swaggo 注解 + gin-swagger，生成物放 `docs/swagger/`

- 在 `main.go` 写通用 API 信息注解（`@title`、`@version` 等），在各 handler 方法上写 `@Summary`、`@Tags`、`@Param`、`@Success`、`@Failure`、`@Router`、`@Security`（Bearer 时声明 `@SecurityDefinitions.apikey Bearer`）。DTO 结构体用 `swag` 注释补充字段说明与示例值——**不使用真实密钥、token 或个人信息**。
- 生成命令固定在 Makefile：`swag init -g main.go -o docs/swagger --parseInternal`（swag 版本在 Makefile/CI 中钉死，避免不同机器输出不一致）。生成物 `docs/swagger/docs.go`、`swagger.json`、`swagger.yaml` 全部入库。
- 路由：`router.Option` 增加 `WithSwagger(enabled bool)`；开启时注册 `GET /swagger/*any` 到 `ginSwagger.WrapHandler(swaggerFiles.Handler)`，并在 router 包 blank import `blog/docs/swagger`；未开启时不注册该路由，由现有 `NoRoute` 返回 404 JSON。
- 开关：`config.Config` 增加 `SwaggerEnabled bool`；`Load` 中 `v.SetDefault("swagger_enabled", env != "prod")`，`config.dev.yaml` 写 `true`、`config.prod.yaml` 写 `false`，仍可被环境变量 `SWAGGER_ENABLED` 覆盖。生产要临时开放时在部署 env 显式打开。
- CI：`.github/workflows/ci.yml` 的 lint job 加一步安装钉死版本的 swag 并执行 `make swagger`，再 `git diff --exit-code -- docs/swagger`。
- 备选：手写 `openapi.yaml` 并静态托管——零依赖但接口改动时容易漏改，无法在 CI 自动核对生成物，放弃。

### 2. CORS：新中间件 `middleware/cors.go`

- 配置：`CORSAllowedOrigins string`（yaml/env `cors_allowed_origins`，逗号分隔）。辅助方法 `CORSAllowedOriginList() []string` 去空白、去重、跳过空项；`config/validate.go` 新增 `validateCORS`：对每项用 `url.Parse` 校验：
  - 必须 `http` 或 `https`、`Host` 非空、无 `User`/`Path`（`/` 也算非法，含尾部斜杠）/`RawQuery`/`Fragment`；
  - 拒绝 `*`；
  - 规范化结果与原文一致（防大小写/默认端口歧义），出错用中文指出具体项。
- 中间件签名：`middleware.CORS(allowedOrigins []string) gin.HandlerFunc`，内部构建 `map[string]struct{}` 做 O(1) 精确匹配。
- 行为：
  - 请求带 `Origin` 时响应加 `Vary: Origin`（即使是普通请求，防缓存串源）。
  - 若方法为 `OPTIONS` 且带 `Origin` 与 `Access-Control-Request-Method`：视为预检，**在中间件内直接结束**：
    - origin 在允许列表且请求方法在 `GET/POST/PUT/PATCH/DELETE/OPTIONS` 内 → `204` + `Access-Control-Allow-Origin: <origin>`、`Access-Control-Allow-Methods`、`Access-Control-Allow-Headers: Authorization, Content-Type, X-Request-ID, Range`、`Access-Control-Max-Age: 600`；
    - 否则 → `204` 且不发任何 `Access-Control-Allow-*`（浏览器按 Fetch 规范拦截，不额外 403，也不落入鉴权/限流/业务路由）。
  - 非预检请求：允许 origin → 设置 `Access-Control-Allow-Origin: <origin>` 与 `Access-Control-Expose-Headers: X-Request-ID`；不允许 → 不加头，继续正常流程。
  - 永不设置 `Access-Control-Allow-Credentials`（认证通过 `Authorization: Bearer`，不依赖 cookie）。
- 装配：`router.Options` 增加 `WithCORS(origins []string)`；在 `BodyLimit` 之后、`v1` 分组之前通过 `r.Use` 注册，保证预检先于分组鉴权/限流，也保证 `NoMethod` 不会抢走预检。
- 备选：引入 `gin-contrib/cors` 第三方中间件——可用但预检/凭据默认行为需要额外配置理解成本，本项目规则简单，自写 ~80 行便于测试与掌控，放弃新依赖。

### 3. 可信代理：配置化替代硬编码

- 配置：`TrustedProxies string`（yaml/env `trusted_proxies`），辅助方法 `TrustedProxyList() []string` 去空白；`validateTrustedProxies` 对每项尝试 `net.ParseCIDR`，失败再尝试 `net.ParseIP`（Gin 接受单个 IP 与 CIDR），都失败则启动失败并给出具体值。
- 路由：`router.Options` 增加 `WithTrustedProxies(list []string)`；`New` 中删除硬编码，改为：
  ```go
  if err := r.SetTrustedProxies(o.trustedProxies); err != nil {
      // 配置层已校验；这里兜底回退不信任任何代理
      _ = r.SetTrustedProxies(nil)
  }
  ```
  `o.trustedProxies` 默认为 `nil`，保持现有未配置行为不变。
- 装配：`internal/app/build.go` 传 `router.WithTrustedProxies(cfg.TrustedProxyList())`、`router.WithCORS(cfg.CORSAllowedOriginList())`、`router.WithSwagger(cfg.SwaggerEnabled)`。
- 部署：`deploy/compose.prod.yml` 的 api 环境补 `TRUSTED_PROXIES: ${TRUSTED_PROXIES:-127.0.0.1/32}`（Caddy 与 app 同宿主机反代到 127.0.0.1:8080 时 TCP 对端为回环）；`deploy/README.md`、`docs/environment.md`、`docs/runbook.md` 更新说明与配置示例，并删掉「上线前必须补 TRUSTED_PROXIES」的待办表述。

## Risks / Trade-offs

- [Swagger 漂移] 注解和路由改动不同步导致文档过时 → CI 执行 `make swagger` 后检查 `docs/swagger` 无 diff；本地 `make swagger` 一条命令修复。
- [生产误开文档暴露管理端接口说明] → prod 默认 `swagger_enabled=false`，只有显式环境变量覆盖才打开；文档不含真实数据。
- [CORS 预检绕过限流被刷] 预检只做头匹配并 204，不触达数据库/鉴权/业务；若需限流可在上层反代处理，当前接受。
- [可信代理配得过宽让客户端伪造 X-Forwarded-For] → 默认空；文档只推荐回环或 Caddy 所在网段；非法值启动失败。
- [新增依赖体积] gin-swagger/files 增加二进制体积与依赖 → 只在开启时挂路由，依赖静态编译、无运行时网络请求；安全扫描随 CI 走。
- [旧测试因 router 新选项受影响] → 所有新选项默认零值保持旧行为，现有 `router.New` 调用与测试无需改动。

## Migration Plan

- 无数据库迁移、无接口契约变化。
- 发布顺序：先更新部署环境变量（`TRUSTED_PROXIES`，可选 `CORS_ALLOWED_ORIGINS`）→ 部署新镜像；配置项缺省时行为与旧版一致（不信任代理、不发 CORS 头、无 Swagger）。
- 回滚：直接切回旧镜像；旧版忽略未知环境变量，无需先改配置。

## Open Questions

（无）
