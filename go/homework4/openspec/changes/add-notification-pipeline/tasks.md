# Tasks

## 1. 前置检查与迁移 000008

- [ ] 1.1 确认 `make migrate-version` 为 7，`users`/`comments`/`outbox` 结构齐全，且 000008 尚未被 tags 占用；验证：命令输出 7，`migrations/` 无 000008 文件
- [ ] 1.2 更新 `docs/database.md` 的 Schema 演进表：登记 000008 为 `notification_deliveries`，把 tags 占位从 000008 顺延为 000010；验证：文档中三个编号与 `docs/roadmap.md`、`docs/requirements.md` 一致
- [ ] 1.3 新增 `migrations/000008_notification_deliveries.up.sql`：建表、status CHECK、`event_id` 唯一约束、claim/locked/user 索引；验证：空库 `up` 到 8 后 `\d notification_deliveries` 显示全部列与索引
- [ ] 1.4 新增 `migrations/000008_notification_deliveries.down.sql`：按相反顺序删索引与表；验证：`down 1` 后表不存在、版本回到 7
- [ ] 1.5 更新 `migrations/migrate_test.go`：7→8、up/down/up、约束与索引、既有表数据不变；验证：`go test ./migrations` 通过
- [ ] 1.6 迁移演练：空库、有数据测试库、1 万用户/10 万投递行；记录耗时与 down 后结果；验证：演练记录写入 `docs/runbook.md` 的 000008 段
- [ ] 1.7 更新 `docs/database.md` 的 ER 图、新表说明与 down 数据丢失警告；验证：文档中的列名与迁移文件逐项一致

## 2. 模型、repository 与事件登记

- [ ] 2.1 在 `models` 新增 `NotificationDelivery` 与事件类型常量，JSON 不暴露 `recipient_email`/`template_data`；验证：模型测试断言字段与表名
- [ ] 2.2 新增 `repository/notification.go`：`CreateDeliveryWithOutbox`（同事务、`ON CONFLICT` 去重）、`Claim`、`MarkSent`、`Fail`、`RecoverStale`、`DeleteTerminalBefore`；验证：repository 测试覆盖每个方法
- [ ] 2.3 抽出通用 outbox 写入 helper，复用 `insertOutboxAt` 的延迟 `available_at` 语义；验证：转码与通知两条路径的 outbox 行都由同一 helper 生成
- [ ] 2.4 定稿事务接入方式（repository `...WithEvent` 方法或 `repository.NotificationEvent` + 同一 `*gorm.DB`），并把选择写回 `design.md`；验证：design.md 决策段不再有「二选一未定」
- [ ] 2.5 repository 测试：事务回滚、`event_id` 唯一、重复登记不写 outbox、claim 0 行、mark sent 条件、stale 回收；验证：`go test ./repository -run Notification` 通过

## 3. 四类业务事件接入

- [ ] 3.1 注册成功在同一事务登记 `register_welcome`；201/八字段/无 token 不变；验证：注册相关 handler 与 service 测试通过
- [ ] 3.2 登录成功在同一事务登记 `login_alert`，JWT 在提交后签发，401/500 契约不变；验证：登录测试通过，连续登录产生不同 `event_id`
- [ ] 3.3 改密成功在同一事务登记 `password_changed:<user_id>:<token_version>`；验证：改密测试通过，`token_version+1` 与旧 token 失效行为不变
- [ ] 3.4 审核条件更新命中 1 行时登记 `comment_moderation:<comment_id>:<status>`；验证：审核测试通过，404/409 不产生投递
- [ ] 3.5 新增事件测试：注册/登录/改密/审核各登记一条投递、事务回滚不留行、并发审核只登记一次；验证：`go test ./service ./handlers` 相关用例通过
- [ ] 3.6 回归现有注册、登录、改密、审核测试，确认响应字段与错误码零变化；验证：`make test` 通过

## 4. outbox、Kafka topic 与 relay

- [ ] 4.1 通知消息 payload 只含 `delivery_id`，`partition_key` 使用 `user_id` 十进制字符串；验证：relay 测试断言 topic/key/value
- [ ] 4.2 本地与部署 compose 的 `kafka-init` 新增 `notification.email`（3 分区）与 `notification.email.dlq`（1 分区）；验证：`make kafka-up` 后 `make kafka-topics` 列出两个 topic
- [ ] 4.3 验证 relay 发布通知 topic、未来 `available_at` 不发布、Kafka 失败保留未发布行；验证：`go test ./cmd/outbox-relay` 通过
- [ ] 4.4 安全断言：outbox payload 与 DLQ payload 不含邮箱、正文或模板数据；验证：relay 测试中的 payload 断言通过

## 5. mailer 抽象与模板

- [ ] 5.1 新增 `pkg/mailer`：`Mailer` 接口、`Message`、可重试/不可重试错误分类；验证：包级测试覆盖接口与错误分类
- [ ] 5.2 SMTP 实现：host/port/auth/TLS 三模式、发送 deadline、Mailpit 无认证可用；验证：单元测试用不可达地址断言超时与错误映射
- [ ] 5.3 新增 `pkg/mailer/mailertest` fake：记录发出的 `Message`，支持注入发送错误；验证：fake 自身测试通过
- [ ] 5.4 四类模板与主题、确定性 `Message-ID`；审核邮件不含评论正文，模板不含密码/token；验证：模板测试断言必含字段与禁止字段
- [ ] 5.5 更新 `docs/testing.md` 的 fake mailer 约定；验证：文档中的模板测试名与仓库测试一致

## 6. mail-worker 领取、重试、DLQ、停机

- [ ] 6.1 新增 `cmd/mail-worker/main.go`：配置、logger、DB、consumer、mailer、worker pool、SIGTERM；验证：`mail_enabled=false` 时进程正常退出
- [ ] 6.2 新增 `cmd/mail-worker/worker.go`：Poll → 解析 `delivery_id` → Claim → Send → MarkSent；重复消息 commit；验证：worker 测试覆盖成功与重复消息
- [ ] 6.3 失败处理：1m/5m/15m 延迟 outbox、耗尽/不可重试写 DLQ、停机取消不消耗 attempts；验证：worker 测试断言 `next_run_at`、outbox `available_at`、DLQ 行
- [ ] 6.4 stale 回收：`processing` 超时回 `pending` 或 `failed`+DLQ；验证：worker/repository 测试覆盖两种分支
- [ ] 6.5 终端记录清理：按保留期批量删除 `sent`/`failed`；验证：repository 测试断言只删过期终态行
- [ ] 6.6 worker 测试：成功、重复、退避序列、耗尽、stale、停机 drain、SMTP 失败、DB 失败、日志脱敏；验证：`go test ./cmd/mail-worker ./pkg/mailer` 通过
- [ ] 6.7 更新 `docs/testing.md` 的迭代 4.5 worker 测试段；验证：文档列出的用例与仓库一致

## 7. 配置、装配与编排

- [ ] 7.1 `config/config.go` 新增 mail/SMTP 字段与默认值，`config/validate.go` 新增校验；验证：`go test ./config` 覆盖合法/非法组合
- [ ] 7.2 `config/config.dev.yaml` 指向 Mailpit，`config.prod.yaml` 留空由环境变量注入；验证：dev 启动 worker 时连接 `localhost:1025`
- [ ] 7.3 `.env.example` 与 `docs/environment.md` 新增 mail/SMTP 变量说明；验证：文档中的变量名与 `config` 字段一一对应
- [ ] 7.4 `Dockerfile` 增加 mail-worker 构建产物与运行阶段；验证：`docker build` 产出 mailworker 阶段
- [ ] 7.5 根 `docker-compose.yml` 增加 `mailpit`（1025/8025）与 `mail-worker`；验证：`docker compose up -d mailpit mail-worker` 后两者健康
- [ ] 7.6 `deploy/compose.base.yml` 增加 `mail-worker`（`profiles: ["full"]`，不启动 Mailpit），`deploy/runtime.env.example` 增加 SMTP；验证：`docker compose --profile full config` 通过
- [ ] 7.7 `Makefile` 增加 `mail-worker` 目标，`kafka-up` 覆盖新 topic；验证：`make mail-worker` 能启动服务
- [ ] 7.8 `docs/runbook.md` 增加 SMTP 故障、DLQ 查看/重放、stale 恢复、000008 回滚；验证：每条命令可在本地执行

## 8. 跨链路文档同步

- [ ] 8.1 `docs/architecture.md`：组件图、启动/关闭顺序、并发表、目录树、安全风险加入 mail-worker/Mailpit；验证：文档中的服务名与 compose 一致
- [ ] 8.2 `docs/api.md`：声明 4.5 无新增 HTTP 接口，邮件为异步内部链路；验证：接口清单无新增行
- [ ] 8.3 `docs/errors.md`：声明邮件失败不映射为 API 错误码；验证：错误码总表无新增 code
- [ ] 8.4 新增 `docs/mail-flow.md`：事件 → 事务 → outbox → relay → Kafka → worker → SMTP → Mailpit 全链路，仿 `docs/upload-flow.md` 的结构；验证：文档中的配置项与代码锚点可查
- [ ] 8.5 `docs/requirements.md`、`docs/roadmap.md`：4.5 拆成 4.5a/4.5b 并更新状态；验证：两处编号与 `docs/database.md` 一致
- [ ] 8.6 `README.md`：当前阶段、服务表、目录树、命令、迭代历史加入 mail-worker/Mailpit；验证：README 中的命令可执行
- [ ] 8.7 `docs/test-report.md`：新增邮件投递小节，统计块由 `scripts/test-report-stats.sh` 生成；验证：`make check-report TEST_LOG=<log>` 通过
- [ ] 8.8 更新 `docs/development-loop.md` 的证据表（如本迭代走完整闭环）；验证：每条验收标准有测试名或命令

## 9. 集成验收与对抗性反查

- [ ] 9.1 compose 起 db/kafka/relay/mailpit/mail-worker，注册后 Mailpit 收到欢迎信；验证：Mailpit UI 可见邮件，任务 3.1 的投递变为 `sent`
- [ ] 9.2 四类事件逐一触发并在 Mailpit 收到，事件类型与模板对应；验证：四条邮件主题与 `event_type` 一一匹配
- [ ] 9.3 SMTP 停机：四类业务仍成功，worker 按 1m/5m/15m 重试，恢复后补发；验证：停机演练记录与 outbox `available_at` 日志
- [ ] 9.4 Kafka 停机：业务写入与 outbox 成功，relay 恢复后补发；验证：停 Kafka 后注册成功，恢复后收到邮件
- [ ] 9.5 worker 强杀：`processing` 记录在 stale 后被回收，`attempts` 不被重复消耗；验证：强杀演练与 `notification_deliveries` 状态查询
- [ ] 9.6 数据量：100 万投递行下 `EXPLAIN (ANALYZE, BUFFERS)` 验证 claim 走 `(next_run_at,id)` 部分索引，清理批量耗时可控；验证：执行计划与耗时记录
- [ ] 9.7 安全：日志脱敏、payload 只有 `delivery_id`、模板无敏感信息、SMTP 密码不落日志；验证：日志抽查与测试断言
- [ ] 9.8 运行 `make check-matrix`、`make check-tests`、`make check-report TEST_LOG=<log>`；验证：三条命令全部通过
- [ ] 9.9 `openspec validate add-notification-pipeline --strict` 通过，MODIFIED 场景与主 spec 对齐；验证：命令输出 valid

### 测试矩阵

| 维度 | 状态 | 验证落点 |
|---|---|---|
| 正例 | 覆盖 | 任务 3.1–3.5、5.4、6.1–6.2、9.1–9.2 |
| 反例 | 覆盖 | 任务 2.5、3.5、3.6、6.3、6.6 |
| 并发 | 覆盖 | 任务 2.5、3.5、6.6、9.5 |
| 异常故障 | 覆盖 | 任务 4.3、6.3–6.4、6.6、9.3–9.4 |
| 生命周期 | 覆盖 | 任务 1.3–1.6、6.3、6.6、9.5、9.8 |
| 数据量 | 覆盖 | 任务 1.6、9.6 |
| 安全 | 覆盖 | 任务 4.4、5.4、6.6、8.3、9.7 |

## Workflow follow-up

- 实现完成并通过评审后，按 `openspec-archive-change` 归档，同步主 specs。
- 归档后运行 `openspec validate --specs`，并更新 `docs/test-report.md` 的最终统计。
