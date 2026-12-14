# Spec Delta

## MODIFIED Requirements

### Requirement: 可信代理边界

应用默认 MUST NOT 信任任何代理转发头；只有显式配置 `trusted_proxies`（逗号分隔 IP/CIDR）后，才允许从来自这些地址的请求的转发头推导客户端 IP。未配置或配置为空时，带 `X-Forwarded-For` 的请求 MUST 仍以真实连接地址作为客户端 IP；配置中存在非法 IP/CIDR 时，进程 MUST 在监听端口前非零退出。

#### Scenario: 默认忽略转发头

- **WHEN** 未配置可信代理（或 `trusted_proxies` 为空），请求同时带有伪造的 `X-Forwarded-For`
- **THEN** 访问日志与业务上下文中的客户端 IP 仍是真实连接地址

#### Scenario: 显式配置可信代理

- **WHEN** 运维在 `trusted_proxies` 中配置了可信代理网段（如 `127.0.0.1/32`），且请求来自该网段
- **THEN** 应用按配置从转发头解析客户端 IP

#### Scenario: 非可信来源伪造转发头

- **WHEN** `trusted_proxies` 只配置了 `127.0.0.1/32`，请求来自其他地址并携带 `X-Forwarded-For`
- **THEN** 应用忽略转发头，客户端 IP 仍为真实连接地址

#### Scenario: 非法可信代理配置快速失败

- **WHEN** `trusted_proxies` 包含无法解析的 IP/CIDR（如 `127.0.0.1/99` 或 `not-an-ip`）
- **THEN** 进程在监听端口前以非零状态退出，错误信息指出可信代理配置不合法
