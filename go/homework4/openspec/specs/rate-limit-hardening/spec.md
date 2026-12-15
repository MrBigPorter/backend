# rate-limit-hardening Specification

## Purpose

规定限流器在异常 key 数量和进程关闭场景下的边界：限流记录必须有硬上限，满时淘汰最旧记录，关闭时必须等待后台清理任务结束，同时保持既有 429 与按 key 隔离行为不变。

## Requirements

### Requirement: 限流记录数量硬上限

每个限流器实例的 key 记录数 MUST 不超过 `rate_limit_max_entries`。当新 key 到达且已达到上限时，MUST 先删除 `lastSeen` 最早的记录再插入新 key；已存在的 key MUST 只更新最近访问时间，不触发淘汰。被淘汰的 key 再次出现时 MUST 作为新 key 创建新的令牌桶。

#### Scenario: 未满时不同 key 独立记录

- **WHEN** 限流上限为 2，依次访问 key A 和 key B
- **THEN** 两个 key 都存在且各自独立计数，记录数为 2

#### Scenario: 满时淘汰最旧记录

- **WHEN** 上限为 2，key A 最早访问、key B 随后访问、key A 再次访问后 key C 首次到达
- **THEN** key B 被删除，key A 与 key C 保留，记录数仍为 2

#### Scenario: 被淘汰 key 重新计数

- **WHEN** key B 已被淘汰后再次发起请求
- **THEN** 为 key B 创建新的令牌桶并按突发额度重新放行

### Requirement: 回收与并发安全

空闲清理 MUST 继续删除超过 `rate_limit_idle_seconds` 未访问的记录；清理、插入、淘汰和读取 MUST 在并发请求下保持数据安全，且任何时刻记录数 MUST 不超过上限。

#### Scenario: 并发唯一 key 不越界

- **WHEN** 多个 goroutine 并发访问远超上限的唯一 key，并同时触发清理
- **THEN** 并发检查不出现 data race，且记录数始终不超过上限

#### Scenario: 空闲记录仍被回收

- **WHEN** 某个 key 的最后访问时间早于当前时间超过空闲时长，清理任务执行
- **THEN** 该 key 被删除，未过期的记录保留

### Requirement: 确定性关闭

关闭限流器 MUST 通知后台清理任务停止并等待其真正退出；重复调用或并发调用 MUST 安全且不 panic、不死锁。关闭返回后 MUST NOT 残留该限流器的后台清理 goroutine。

#### Scenario: 关闭等待后台任务

- **WHEN** 创建一个启用清理任务的限流器后调用关闭
- **THEN** 关闭返回时清理任务已退出，goleak 检查无残留 goroutine

#### Scenario: 重复与并发关闭

- **WHEN** 对同一限流器重复调用关闭，或多个 goroutine 同时调用关闭
- **THEN** 所有调用安全返回，不 panic、不死锁

### Requirement: 最大条目配置

配置项 `rate_limit_max_entries` MUST 默认为 10000，MUST 支持 `RATE_LIMIT_MAX_ENTRIES` 环境变量覆盖，启动校验 MUST 拒绝小于等于 0 的值。公开限流器与上传限流器 MUST 各自独立使用该上限。

#### Scenario: 默认值与覆盖

- **WHEN** 配置未指定最大条目
- **THEN** 使用默认值 10000；设置 `RATE_LIMIT_MAX_ENTRIES=500` 后加载为 500

#### Scenario: 非法上限拒绝启动

- **WHEN** `rate_limit_max_entries` 配置为 0 或负数
- **THEN** 配置校验失败并指出该项必须大于 0

### Requirement: 既有请求行为兼容

加固后 MUST 保持原有超限响应与隔离语义：超限返回 429、`code=42900` 和 `Retry-After`；公开 IP 限流与上传 `user:<id>` 限流相互独立；OPTIONS 请求不消耗配额。

#### Scenario: 超限仍返回 429

- **WHEN** 同一 key 在短时间内超过突发配额
- **THEN** 超出请求返回 429、`code=42900` 且带不小于 1 的 `Retry-After`

#### Scenario: 公开与上传限流独立

- **WHEN** 某 IP 的公开配额已耗尽，同一用户调用上传接口
- **THEN** 上传限流只按 `user:<id>` 判断，不因公开 IP 配额被拒绝
