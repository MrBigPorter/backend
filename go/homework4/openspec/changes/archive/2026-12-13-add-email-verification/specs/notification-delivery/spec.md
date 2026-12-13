# Spec Delta

## MODIFIED Requirements

### Requirement: 邮件事件登记与去重

注册验证、登录提醒、改密通知、评论审核结果四类事件 MUST 在对应业务变更的同一数据库事务内写入 `notification_deliveries` 与 outbox 行。每行 MUST 记录 `event_id`、事件类型、目标用户、事件发生时的收件邮箱快照、模板数据、初始状态 `pending`、`attempts=0`、`max_attempts=4` 与 `next_run_at=now()`。`event_id` MUST 全局唯一；同一 `event_id` 重复登记 MUST 不新增投递行，也 MUST NOT 新增 outbox 行。业务事务回滚时，投递行与 outbox 行 MUST 一并回滚。注册 MUST 使用 `register_verify` 事件与 `register_verify:<user_id>` 事件 ID；重发 MUST 使用 `register_verify:<user_id>:<UUID>`，不得复用注册事件 ID。

#### Scenario: 注册成功登记欢迎投递

- **WHEN** 新用户注册成功
- **THEN** 该场景自本 change 起被「注册成功登记验证投递」取代，注册不再登记 `register_welcome`

#### Scenario: 注册成功登记验证投递

- **WHEN** 新用户注册成功
- **THEN** 同一事务内新增一条 `register_verify` 投递与一条 `notification.email` outbox 行，`event_id` 为 `register_verify:<user_id>`

#### Scenario: 重发登记独立事件

- **WHEN** 未验证用户请求重发验证邮件
- **THEN** 新增一条 `register_verify` 投递，`event_id` 以 `register_verify:<user_id>:` 开头且与注册事件不同

#### Scenario: 登录成功登记提醒投递

- **WHEN** 已注册且已验证用户登录成功
- **THEN** 同一事务内新增一条 `login_alert` 投递，每次登录的 `event_id` 互不相同

#### Scenario: 重复事件不重复登记

- **WHEN** 同一业务事件以相同 `event_id` 再次登记
- **THEN** 投递行数量不变，outbox 行数量也不变

#### Scenario: 业务事务回滚

- **WHEN** 注册、登录、改密或审核在写入投递后因数据库错误回滚
- **THEN** 投递行与 outbox 行均不存在，不留下孤立事件

#### Scenario: 投递登记失败阻断业务提交

- **WHEN** 写 `notification_deliveries` 或 outbox 失败
- **THEN** 业务事务整体回滚，接口按既有数据库错误返回 500、`code=50000`

### Requirement: 邮件内容与隐私边界

四类邮件模板 MUST NOT 包含密码、密码哈希、评论正文或收件邮箱以外的用户敏感数据。注册验证邮件 MUST 包含一次性验证链接（详见 `email-verification`），其明文 token MAY 出现在邮件正文的链接中，但 MUST NOT 写入投递表、outbox、token 表明文列或日志。审核结果邮件 MAY 包含评论 ID、文章 ID 与审核状态，MUST NOT 包含评论内容。运行日志 MUST 对收件邮箱脱敏（如 `p***@example.com`），MUST NOT 记录完整收件邮箱、邮件正文、验证 token、SMTP 用户名或 SMTP 密码。outbox payload MUST NOT 携带收件邮箱、模板数据或验证 token。

#### Scenario: 验证邮件包含一次性链接

- **WHEN** worker 渲染 `register_verify` 邮件
- **THEN** 正文包含指向 `/api/v1/auth/verify-email` 的链接，链接之外不出现 token，库与日志中不出现明文 token

#### Scenario: 审核邮件不含评论正文

- **WHEN** 评论审核结果邮件被渲染
- **THEN** 邮件主题与正文只出现评论 ID、文章 ID、审核状态，不出现评论正文

#### Scenario: 日志对邮箱脱敏

- **WHEN** worker 记录投递开始、成功或失败日志
- **THEN** 日志中的收件邮箱为脱敏形式，不出现完整地址

#### Scenario: outbox 不携带隐私

- **WHEN** 检查任一邮件通知 outbox 行的 payload
- **THEN** payload 只有 `delivery_id`，没有邮箱、模板数据或验证 token

#### Scenario: SMTP 凭据不落日志

- **WHEN** SMTP 连接或认证失败
- **THEN** 错误日志不出现 SMTP 用户名、密码或完整认证报文
