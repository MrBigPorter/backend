# runtime-hardening Specification

## Purpose
规定应用在启动、生产运行、代理边界和测试入口上的最小安全基线：配置错误必须快速失败，生产日志不得输出调试信息，客户端 IP 不得被请求头伪造，测试不得在数据库用例被跳过时仍报告成功。

## Requirements

### Requirement: 启动配置校验

应用启动前 MUST 校验端口在 1–65535、数据库 URL 非空；生产模式 MUST 拒绝默认开发 JWT 密钥。任一校验失败 MUST 在监听端口前以非零状态退出，并输出可定位的配置错误。

#### Scenario: 端口越界

- **WHEN** 配置端口为 `0`、负数或大于 `65535`
- **THEN** 进程在监听前退出，退出码非零，错误信息指出端口不合法

#### Scenario: 生产模式使用默认密钥

- **WHEN** 以生产模式启动且 JWT 密钥为 `dev-secret-change-me-at-least-32-bytes`
- **THEN** 进程拒绝启动，退出码非零，且不监听端口

#### Scenario: 数据库 URL 为空

- **WHEN** 数据库 URL 为空字符串
- **THEN** 进程拒绝启动，退出码非零，且不尝试连接数据库

#### Scenario: 合法配置

- **WHEN** 端口、数据库 URL 与 JWT 密钥均合法
- **THEN** 应用正常启动并监听端口

### Requirement: 生产运行模式

生产模式下应用 MUST NOT 向日志输出调试级路由注册信息；开发与测试模式 MAY 保留调试信息。运行模式的取值 MUST 由启动配置决定，而不是代码里固定写死。

#### Scenario: 生产模式日志

- **WHEN** 以生产模式启动并完成路由注册
- **THEN** 启动日志中不出现调试级路由表行

#### Scenario: 开发模式日志

- **WHEN** 以开发模式启动并完成路由注册
- **THEN** 允许出现调试级路由表行，便于本地排障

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

### Requirement: 测试入口完整性

默认测试入口 MUST 在缺少 `TEST_DATABASE_URL` 时非零退出，MUST NOT 把跳过的数据库用例报告为成功；只跑不依赖数据库的单元测试时，MUST 使用单独入口并明确其范围。

#### Scenario: 缺少测试库

- **WHEN** 未设置 `TEST_DATABASE_URL` 时执行默认测试入口
- **THEN** 命令以非零状态退出，并提示需要测试库

#### Scenario: 单元测试入口

- **WHEN** 执行纯单元测试入口
- **THEN** 只运行不依赖数据库的用例，不把数据库集成测试计入结果

#### Scenario: 提供测试库

- **WHEN** 设置了独立测试库的 `TEST_DATABASE_URL` 后执行默认测试入口
- **THEN** 数据库集成测试实际执行，结果中不出现因缺少环境变量产生的跳过
