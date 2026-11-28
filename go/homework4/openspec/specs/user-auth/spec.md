# user-auth Specification

## Purpose
为用户注册提供账号创建能力：访客提交用户名、邮箱和密码后建立可登录的账号，并保证账号标识唯一、密码安全存储、错误可预期。

## Requirements

### Requirement: 用户注册

未登录访客 SHALL 能通过 `POST /api/v1/register` 使用 username、email、password 创建账号。成功后 SHALL 返回 201 与公开用户信息，不下发 token，不创建登录态。

#### Scenario: 注册成功

- **WHEN** 提交未占用的合法 username、email、password
- **THEN** 返回 HTTP 201，body 为 `code=0`，data 含 id、username、email、created_at

#### Scenario: 注册不产生登录态

- **WHEN** 注册成功
- **THEN** 响应不含 token，服务端不保存会话或登录状态

### Requirement: 注册输入校验

注册请求 MUST 校验 username、email、password 三个字段。username 归一化后 MUST 为 3–50 个字符（按 rune 计）且仅含 `a-z0-9_`；email MUST 为合法邮箱格式（含 `@` 与带 `.` 的域名）且不超过 254 字节；password MUST 为 6–72 字节。任一校验失败 MUST 返回 400 与 `code=40000`，且不写入数据库。

#### Scenario: 字段缺失

- **WHEN** username、email、password 任一缺失或为空
- **THEN** 返回 400，`code=40000`

#### Scenario: 用户名长度或字符非法

- **WHEN** 归一化后的 username 少于 3 个或多于 50 个字符，或含空格、中文、`<script>`、控制字符等非 `a-z0-9_` 字符
- **THEN** 返回 400，`code=40000`

#### Scenario: 邮箱格式非法

- **WHEN** email 不符合邮箱格式或超过 254 字节
- **THEN** 返回 400，`code=40000`

#### Scenario: 密码长度越界

- **WHEN** password 少于 6 字节或多于 72 字节
- **THEN** 返回 400，`code=40000`

#### Scenario: 请求体不是合法 JSON

- **WHEN** 请求体无法解析为 JSON
- **THEN** 返回 400，使用统一响应格式 `{code,message}`，`code=40000`

### Requirement: 输入归一化

username 和 email MUST 在查重与入库前去除首尾空白并转为小写；password MUST NOT 做 trim 或改写。入库与响应中的 username、email MUST 是归一化后的值。

#### Scenario: 首尾空白被去除

- **WHEN** 提交 `" porter "` 与 `" porter@example.com "`
- **THEN** 账号以 `porter` / `porter@example.com` 创建，库中不存在带空白的值

#### Scenario: 大小写被归一化

- **WHEN** 提交 `Porter` 与 `PORTER@EXAMPLE.COM`
- **THEN** 入库为 `porter` 与 `porter@example.com`

### Requirement: 账号唯一性

username 与 email MUST 全局唯一，比较 MUST 在归一化后进行，因此大小写变体视为同一值。重复时 MUST 统一返回 409 与 `code=40900`，message 统一为「用户名或邮箱已被注册」，不指出具体冲突字段。并发注册同一标识时 MUST 由数据库唯一约束兜底，保证最多一个请求成功。

#### Scenario: 用户名重复

- **WHEN** username 已存在
- **THEN** 返回 409，`code=40900`，message 为「用户名或邮箱已被注册」

#### Scenario: 邮箱重复

- **WHEN** email 已存在
- **THEN** 返回 409，`code=40900`，message 为「用户名或邮箱已被注册」

#### Scenario: 大小写变体冲突

- **WHEN** 已注册 `Porter`，再注册 `porter`
- **THEN** 返回 409，不创建第二条记录

#### Scenario: 并发同名注册

- **WHEN** 两个请求同时注册同一 username
- **THEN** 一个返回 201，另一个返回 409，数据库中只有一条记录

### Requirement: 密码安全存储

password MUST 使用 bcrypt 哈希后入库，MUST NOT 以明文出现在数据库、日志或响应中。注册响应 MUST NOT 包含 password 或密码哈希。

#### Scenario: 数据库只存哈希

- **WHEN** 注册成功
- **THEN** users 表中 password 列是 bcrypt 哈希，不是明文

#### Scenario: 响应不含敏感字段

- **WHEN** 注册成功
- **THEN** 响应 data 的 key 只有 id、username、email、created_at，不含 password

#### Scenario: 日志不含密码

- **WHEN** 注册成功或失败并写日志
- **THEN** 日志不出现 password 明文或哈希

### Requirement: 注册异常处理

数据库查询错误 MUST NOT 被当作「账号不存在」继续注册。数据库不可用 MUST 返回 500 与 `code=50000`，不泄露内部错误细节。未知的唯一约束冲突 MUST 返回 500 并记录日志，不得猜测为 409。

#### Scenario: 数据库不可用

- **WHEN** 注册时数据库连接失败
- **THEN** 返回 500，`code=50000`，message 不包含 SQL 或内部错误

#### Scenario: 未知唯一约束冲突

- **WHEN** 插入触发非 username/email 的唯一约束
- **THEN** 返回 500，`code=50000`，并记录日志
