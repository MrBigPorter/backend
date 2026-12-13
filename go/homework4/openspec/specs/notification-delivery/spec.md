# notification-delivery Specification

## Purpose
把注册、登录、改密、评论审核产生的用户通知登记为可重试的邮件投递，通过事务性 outbox、Kafka 与独立 worker 异步发送，保证业务请求不被 SMTP 可用性拖累，并对重复事件与重复消息保持幂等。

## Requirements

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

### Requirement: 邮件消息契约与分区

发往 Kafka 的 outbox 行 MUST 使用 topic `notification.email`、3 个分区，`partition_key` MUST 为目标用户的 `user_id` 十进制字符串。消息体 MUST 只包含 `delivery_id`，MUST NOT 包含收件邮箱、模板数据或任何用户信息。失败重试再次发布时 MUST 继续使用同一 topic 与同一 `partition_key`。投递耗尽或不可重试时 MUST 向 `notification.email.dlq` 写入一条死信，消息体 MAY 包含 `delivery_id` 与失败原因，但 MUST NOT 包含邮件正文或收件邮箱。

#### Scenario: 主消息只带投递 ID

- **WHEN** relay 发布一条邮件通知 outbox 行
- **THEN** 消息 topic 为 `notification.email`，key 为用户 ID，value 只含 `delivery_id`

#### Scenario: 同一用户进入同一分区

- **WHEN** 同一用户产生多条邮件通知
- **THEN** 这些消息使用相同的 `partition_key`，进入同一分区

#### Scenario: 延迟重试按可用时间发布

- **WHEN** 一次失败重试写入 `available_at=now()+1m` 的 outbox 行
- **THEN** relay 在该时间之前不发布，到达后才发布同 topic、同 key 的消息

#### Scenario: 死信不含隐私

- **WHEN** 投递耗尽或遇到不可重试错误
- **THEN** `notification.email.dlq` 收到对应死信，消息体不出现收件邮箱或邮件正文

### Requirement: 邮件投递 worker 领取与幂等

`mail-worker` MUST 通过一条条件 UPDATE 领取 `status='pending'`、`attempts < max_attempts` 且 `next_run_at <= now()` 的投递，领取时把状态改为 `processing`、`attempts` 加 1 并记录 `locked_at` 与 `worker_id`。发送成功后 MUST 以 `status='processing' AND worker_id=?` 为条件标记 `sent` 并写 `sent_at`。重复 Kafka 消息、已被其他 worker 领取、已 `sent` 或已 `failed` 的投递 MUST 领取 0 行并直接提交 offset，MUST NOT 重复发信。并发领取同一投递时 MUST 最多一个 worker 成功。

#### Scenario: 领取并发送成功

- **WHEN** worker 收到一条 `pending` 且到期的投递消息
- **THEN** 条件 UPDATE 领取成功，SMTP 发送成功，投递变为 `sent` 并记录 `sent_at`

#### Scenario: 重复消息不重复发送

- **WHEN** 同一 `delivery_id` 的 Kafka 消息被重复投递
- **THEN** 第二次及以后领取 0 行，直接提交 offset，不发第二封邮件

#### Scenario: 终态不可再领取

- **WHEN** 投递已经是 `sent` 或 `failed`
- **THEN** 任何消息都不能把它改回 `processing`

#### Scenario: 并发领取只有一个赢家

- **WHEN** 两个 worker 并发处理同一个 `delivery_id`
- **THEN** 只有一个条件 UPDATE 命中 1 行，另一个命中 0 行

### Requirement: 邮件失败重试与死信

可重试失败 MUST 把投递改回 `pending`，按 1m、5m、15m 计算 `next_run_at`，并在同一事务写一条 `available_at` 等于 `next_run_at` 的 outbox 行。`attempts` 在领取时加 1，`max_attempts=4` 表示首次发送加三次重试。第 4 次仍失败或遇到不可重试错误（模板不存在、事件类型未知、收件人非法）时 MUST 把状态改为 `failed`、记录 `last_error`，并向 `notification.email.dlq` 写入一条死信。SMTP 超时与连接失败 MUST 视为可重试；停机取消导致的失败 MUST NOT 消耗重试次数，留给 stale 回收处理。

#### Scenario: 首次失败一分钟后重试

- **WHEN** 首次发送遇到 SMTP 超时
- **THEN** 投递回到 `pending`，`next_run_at` 约为当前时间加 1 分钟，并写入同时间的延迟 outbox 行

#### Scenario: 退避序列为 1m、5m、15m

- **WHEN** 同一投递连续失败
- **THEN** 三次重试的 `next_run_at` 依次约为当前时间加 1 分钟、5 分钟、15 分钟

#### Scenario: 重试耗尽进入死信

- **WHEN** 第 4 次发送仍失败
- **THEN** 投递变为 `failed`，`last_error` 非空，`notification.email.dlq` 收到一条死信

#### Scenario: 不可重试错误立即失败

- **WHEN** 模板缺失、事件类型未知或收件人非法
- **THEN** 不做退避重试，直接变为 `failed` 并写死信

#### Scenario: 停机取消不消耗重试次数

- **WHEN** worker 在发送过程中收到停机信号导致发送被取消
- **THEN** 本次失败不计入 `attempts`，投递由 stale 回收重新领取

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

### Requirement: 邮件运行配置与故障隔离

本地开发环境 MUST 提供 Mailpit 作为 SMTP 接收端，生产环境 MUST 通过环境变量或配置文件注入 SMTP 主机、端口、凭据、发件人与 TLS 模式；测试 MUST 使用 fake mailer，MUST NOT 连接真实 SMTP。`mail_enabled=false` 时 worker MUST 正常退出，API 不受影响。SMTP、Kafka 或 mail-worker 故障 MUST NOT 改变注册、登录、改密、审核接口的成功响应；这些故障只能表现为投递重试、死信或 worker 日志。

#### Scenario: SMTP 停机不影响业务接口

- **WHEN** SMTP 服务不可用，用户注册、登录、改密或管理员审核
- **THEN** 业务接口仍按原契约成功返回，投递留在 `pending` 等待重试

#### Scenario: Kafka 停机不影响业务写入

- **WHEN** Kafka 不可用，业务事务写入 outbox
- **THEN** 业务接口成功，outbox 行保持未发布，relay 恢复后补发

#### Scenario: 关闭邮件功能

- **WHEN** `mail_enabled=false` 启动 worker
- **THEN** worker 正常退出，不消费消息，API 与其他进程不受影响

#### Scenario: 测试不连真实 SMTP

- **WHEN** 运行邮件 worker、模板与 repository 测试
- **THEN** 所有发送走 fake mailer，不产生外部 SMTP 连接
