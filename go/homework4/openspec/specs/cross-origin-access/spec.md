# cross-origin-access Specification

## Purpose
通过显式允许列表控制浏览器跨源访问，让受信任的前端来源能正确地发起预检与携带 Bearer token 的 API 请求，同时默认不向任意来源开放响应。

## Requirements

### Requirement: 跨域允许列表配置与校验

系统 MUST 通过配置项 `cors_allowed_origins`（逗号分隔）指定允许的完整 origin，每项形如 `scheme://host[:port]`。空值表示不启用跨域响应头；非法项、通配符 `*`、带路径或尾部斜杠的项 MUST 在启动配置校验阶段导致进程非零退出。

#### Scenario: 空允许列表

- **WHEN** `cors_allowed_origins` 为空
- **THEN** 应用正常启动，且任何响应都不带 `Access-Control-Allow-Origin`

#### Scenario: 合法允许多个来源

- **WHEN** `cors_allowed_origins` 为 `https://app.example.com,http://localhost:3000`
- **THEN** 应用正常启动并精确匹配这两个 origin

#### Scenario: 非法配置快速失败

- **WHEN** 配置包含 `*`、`https://a.example.com/path` 或 `https://a.example.com/` 等非法写法
- **THEN** 进程在监听端口前以非零状态退出，错误信息指出跨域配置不合法

### Requirement: 普通请求的跨域响应头

对允许列表内的 Origin，响应 MUST 返回与请求 Origin 精确相等的 `Access-Control-Allow-Origin`、`Vary: Origin` 并暴露 `X-Request-ID`；对不在列表内的 Origin，MUST NOT 返回任何跨域响应头，但仍按正常流程返回业务响应（不额外返回 403）。响应 MUST NOT 返回 `Access-Control-Allow-Credentials`。

#### Scenario: 允许的来源发起普通请求

- **WHEN** `https://app.example.com` 的浏览器请求任意 API 接口且来源在允许列表中
- **THEN** 响应带 `Access-Control-Allow-Origin: https://app.example.com`、`Vary: Origin` 与 `Access-Control-Expose-Headers: X-Request-ID`

#### Scenario: 不允许的来源

- **WHEN** 请求携带不在允许列表中的 `Origin`
- **THEN** 业务响应正常返回，且响应中没有任何 `Access-Control-Allow-*` 头

#### Scenario: 不启用凭据模式

- **WHEN** 检查任意跨域响应头
- **THEN** 不存在 `Access-Control-Allow-Credentials`

### Requirement: 预检请求处理

对带 `Origin` 与 `Access-Control-Request-Method` 的 `OPTIONS` 预检请求，允许来源与允许方法（`GET`、`POST`、`PUT`、`PATCH`、`DELETE`、`OPTIONS`）MUST 返回 `204` 并带 `Access-Control-Allow-Methods`、`Access-Control-Allow-Headers`（至少含 `Authorization`、`Content-Type`、`X-Request-ID`、`Range`）与 `Access-Control-Max-Age`。预检 MUST 在鉴权与限流之前完成，不要求 `Authorization` 头。

#### Scenario: 合法预检不带令牌

- **WHEN** 允许来源发起 `OPTIONS` 预检请求访问受保护接口且不带 `Authorization`
- **THEN** 返回 `204`（而不是 `401`），响应带允许的 origin、方法与请求头

#### Scenario: 不允许的来源或方法预检

- **WHEN** 预检的 `Origin` 不在允许列表，或请求方法不在允许方法内
- **THEN** 返回 `204` 或正常拒绝，且响应不含 `Access-Control-Allow-Origin`

#### Scenario: 预检不执行业务

- **WHEN** 发起任意合法 `OPTIONS` 预检请求
- **THEN** 不调用文章、评论、上传等业务处理逻辑
