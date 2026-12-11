# Tasks

## 1. 前置检查与迁移 000008

- [x] 1.1 确认 `make migrate-version` 为 7，`users`/`comments`/`outbox` 结构齐全，且 000008 尚未被 tags 占用；验证：命令输出 7，`migrations/` 无 000008 文件
- [x] 1.2 更新 `docs/database.md` 的 Schema 演进表：登记 000008 为 `notification_deliveries`，把 tags 占位从 000008 顺延为 000010；验证：文档中三个编号与 `docs/roadmap.md`、`docs/requirements.md` 一致
- [x] 1.3 新增 `migrations/000008_notification_deliveries.up.sql`：建表、status CHECK、`event_id` 唯一约束、claim/locked/user 索引；验证：空库 `up` 到 8 后 `\d notification_deliveries` 显示全部列与索引
- [x] 1.4 新增 `migrations/000008_notification_deliveries.down.sql`：按相反顺序删索引与表；验证：`down 1` 后表不存在、版本回到 7
- [x] 1.5 更新 `migrations/migrate_test.go`：7→8、up/down/up、约束与索引、既有表数据不变；验证：`go test ./migrations` 通过
- [x] 1.6 迁移演练：空库、有数据测试库、1 万用户/10 万投递行；记录耗时与 down 后结果；验证：演练记录写入 `docs/runbook.md` 的 000008 段
- [x] 1.7 更新 `docs/database.md` 的 ER 图、新表说明与 down 数据丢失警告；验证：文档中的列名与迁移文件逐项一致

## 2. 模型、repository 与事件登记

- [x] 2.1 在 `models` 新增 `NotificationDelivery` 与事件类型常量，JSON 不暴露 `recipient_email`/`template_data`；验证：模型测试断言字段与表名
- [x] 2.2 新增 `repository/notification.go`（`Claim`、`MarkSent`、`Fail`、`RecoverStale`、`DeleteTerminalBefore`）与 `repository/notification_event.go`（`createDeliveryWithOutbox` 同事务 + `ON CONFLICT` 去重、四个事件构造函数），以及 `CreateWithEvent`/`IncrementTokenVersionWithEvent`/`ChangePasswordWithEvent`/`ReviewWithEvent`；验证：repository 测试覆盖每个方法
- [x] 2.3 抽出通用 outbox 写入 helper，复用 `insertOutboxAt` 的延迟 `available_at` 语义；验证：转码与通知两条路径的 outbox 行都由同一 helper 生成
- [x] 2.4 定稿事务接入方式（repository `...WithEvent` 方法或 `repository.NotificationEvent` + 同一 `*gorm.DB`），并把选择写回 `design.md`；验证：design.md 决策段不再有「二选一未定」
- [x] 2.5 repository 测试：事务回滚、`event_id` 唯一、重复登记不写 outbox、claim 0 行、mark sent 条件、stale 回收；验证：`go test ./repository -run 'TestNotification|WithEvent'` 通过

## 3. 四类业务事件接入

- [x] 3.1 注册成功在同一事务登记 `register_welcome`；201/八字段/无 token 不变；验证：`TestRegisterRegistersWelcomeDelivery` 通过
- [x] 3.2 登录成功在同一事务登记 `login_alert`，JWT 在提交后签发，401/500 契约不变；验证：`TestLoginRegistersAlertDelivery` 通过，连续登录产生不同 `event_id`
- [x] 3.3 改密成功在同一事务登记 `password_changed:<user_id>:<token_version>`；验证：`TestChangePasswordRegistersDelivery` 通过，`token_version+1` 与旧 token 失效行为不变
- [x] 3.4 审核条件更新命中 1 行时登记 `comment_moderation:<comment_id>:<status>`；验证：`TestReviewCommentRegistersModerationDelivery` 通过，404/409 不产生投递
- [x] 3.5 新增事件测试：注册/登录/改密/审核各登记一条投递、事务回滚不留行、并发审核只登记一次；验证：`TestReviewCommentConcurrentRegistersOnce` 与 `repository/notification_event_test.go` 通过
- [x] 3.6 回归现有注册、登录、改密、审核测试，确认响应字段与错误码零变化；验证：`make test` 通过

## 4. outbox、Kafka topic 与 relay

- [x] 4.1 通知消息 payload 只含 `delivery_id`，`partition_key` 使用 `user_id` 十进制字符串；验证：`TestRelayTickPublishesNotificationMail` 断言 topic/key/value
- [x] 4.2 本地与部署 compose 的 `kafka-init` 新增 `notification.email`（3 分区）与 `notification.email.dlq`（1 分区）；验证：`make kafka-up` 后 `make kafka-topics` 列出两个 topic
- [x] 4.3 验证 relay 发布通知 topic、未来 `available_at` 不发布、Kafka 失败保留未发布行；验证：`TestRelayTickSkipsFutureNotificationRow`、`TestRelayTickRecordsFailureThenRetries` 通过
- [x] 4.4 安全断言：outbox payload 与 DLQ payload 不含邮箱、正文或模板数据；验证：`TestRelayTickPublishesNotificationMail` 断言 value 只有 `delivery_id` 且不含 `@`

## 5. mailer 抽象与模板

- [x] 5.1 新增 `pkg/mailer`：`Mailer` 接口、`Message`、可重试/不可重试错误分类；验证：`TestIsRetryable`、`TestPermanentWrapsAndUnwraps` 通过
- [x] 5.2 SMTP 实现：host/port/auth/TLS 三模式、发送 deadline、Mailpit 无认证可用；验证：`TestSMTPRcpt5xxIsPermanent`、`TestSMTPTimesOutOnSilentServer` 等进行时断言通过
- [x] 5.3 新增 `pkg/mailer/mailertest` fake：记录发出的 `Message`，支持注入发送错误；验证：`TestFakeRecordsSentMessages`、`TestFakeConcurrentSends` 通过
- [x] 5.4 四类模板与主题、确定性 `Message-ID`；审核邮件不含评论正文，模板不含密码/token；验证：`TestRenderRegisterWelcome`、`TestRenderCommentModeration`、`TestRenderIgnoresSensitiveExtraData`、`TestMessageIDForIsDeterministic` 通过
- [x] 5.5 更新 `docs/testing.md` 的 fake mailer 约定；验证：文档中的模板测试名与仓库测试一致

## 6. mail-worker 领取、重试、DLQ、停机

- [x] 6.1 新增 `cmd/mail-worker/main.go`：配置、logger、DB、consumer、mailer、worker pool、SIGTERM；验证：`MAIL_ENABLED=false go run ./cmd/mail-worker` 退出码 0
- [x] 6.2 新增 `cmd/mail-worker/worker.go`：Poll → 解析 `delivery_id` → Claim → Send → MarkSent；重复消息 commit；验证：`TestWorkerSendsAndMarksSent`、`TestWorkerDuplicateMessageIsCommitted` 通过
- [x] 6.3 失败处理：1m/5m/15m 延迟 outbox、耗尽/不可重试写 DLQ、停机取消不消耗 attempts；验证：`TestWorkerRetryBackoffSequence`、`TestWorkerExhaustedAttemptsGoesToDLQ`、`TestWorkerPermanentFailureGoesToDLQ`、`TestWorkerShutdownDoesNotConsumeAttempts` 通过
- [x] 6.4 stale 回收：`processing` 超时回 `pending` 或 `failed`+DLQ；验证：`TestNotificationRepositoryRecoverStale` 覆盖两种分支，janitor 每分钟调用
- [x] 6.5 终端记录清理：按保留期批量删除 `sent`/`failed`；验证：`TestNotificationRepositoryDeleteTerminalBefore` 断言只删过期终态行，janitor 每小时批删
- [x] 6.6 worker 测试：成功、重复、退避序列、耗尽、stale、停机 drain、SMTP 失败、DB 失败、日志脱敏；验证：`go test -race ./cmd/mail-worker ./pkg/mailer` 通过
- [x] 6.7 更新 `docs/testing.md` 的迭代 4.5 worker 测试段；验证：文档列出的用例与仓库一致

## 7. 配置、装配与编排

- [x] 7.1 `config/config.go` 新增 mail/SMTP 字段与默认值，`config/validate.go` 新增校验；验证：`TestLoadMailDefaults`、`TestLoadMailEnvOverride`、`TestLoadMailValidation`、`TestMailRetrySchedule` 通过
- [x] 7.2 `config/config.dev.yaml` 指向 Mailpit，`config.prod.yaml` 留空由环境变量注入；验证：`TestLoadMailDefaults` 断言 dev 默认 `localhost:1025` + `tls none`，prod 由 `SMTP_*` 注入
- [x] 7.3 `.env.example` 与 `docs/environment.md` 新增 mail/SMTP 变量说明；验证：`.env.example` 的 13 个变量与 `config` 的 mapstructure 名逐一对应（`MAIL_*` / `SMTP_*`）
- [x] 7.4 `Dockerfile` 增加 mail-worker 构建产物与运行阶段；验证：`docker build --target mail-worker` 构建成功
- [ ] 7.5 根 `docker-compose.yml` 增加 `mailpit`（1025/8025）与 `mail-worker`；验证：`docker compose config` 通过，`docker build --target mail-worker` 成功；本机 Docker daemon 访问 Docker Hub 被拒（2026-12-11 21:19 重试 `docker pull` 仍 connection refused），Mailpit 镜像未拉到、compose 内收信未验证，改由 9.1–9.3 用宿主机 Mailpit 二进制补验
- [x] 7.6 `deploy/compose.base.yml` 增加 `mail-worker`（`profiles: ["full"]`，不启动 Mailpit），`deploy/runtime.env.example` 增加 SMTP；验证：`docker compose -f deploy/compose.base.yml -f deploy/compose.prod.yml --profile full config -q` 通过
- [x] 7.7 `Makefile` 增加 `mail-worker` 目标，`kafka-up` 覆盖新 topic；验证：`make kafka-topics` 显示四个业务 topic，`mail-worker.mail-worker` 已构建并启动
- [x] 7.8 `docs/runbook.md` 增加 SMTP 故障、DLQ 查看/重放、stale 恢复、000008 回滚；验证：命令与 `Fail`/`RecoverStale`/`DeleteTerminalBefore` 及迁移 000008 行为一致

## 8. 跨链路文档同步

- [x] 8.1 `docs/architecture.md`：组件图、启动/关闭顺序、并发表、目录树、安全风险加入 mail-worker/Mailpit；验证：文档中的服务名与 compose 一致
- [x] 8.2 `docs/api.md`：声明 4.5 无新增 HTTP 接口，邮件为异步内部链路；验证：接口清单无新增行
- [x] 8.3 `docs/errors.md`：声明邮件失败不映射为 API 错误码；验证：错误码总表无新增 code
- [x] 8.4 新增 `docs/mail-flow.md`：事件 → 事务 → outbox → relay → Kafka → worker → SMTP → Mailpit 全链路，仿 `docs/upload-flow.md` 的结构；验证：文档中的配置项与代码锚点可查
- [x] 8.5 `docs/requirements.md`、`docs/roadmap.md`：4.5 拆成 4.5a/4.5b 并更新状态；验证：两处编号与 `docs/database.md` 一致
- [x] 8.6 `README.md`：当前阶段、服务表、目录树、命令、迭代历史加入 mail-worker/Mailpit；验证：README 中的命令可执行
- [x] 8.7 `docs/test-report.md`：新增邮件投递小节，统计块由 `scripts/test-report-stats.sh` 生成；验证：第 17 节已写入，第 2 节统计块由 `/tmp/h4-full-20261211.log` 生成（635 顶层 / 1462 RUN / 0 FAIL / 0 SKIP），`make check-report TEST_LOG=/tmp/h4-full-20261211.log` 通过
- [x] 8.8 更新 `docs/development-loop.md` 的证据表（如本迭代走完整闭环）；验证：每条验收标准有测试名或命令

## 9. 集成验收与对抗性反查

- [x] 9.1 注册后 Mailpit 收到欢迎信；验证：2026-12-11 用 `go install` 的 Mailpit + 宿主机 API/mail-worker + compose db/kafka/relay 演练（Docker Hub 拉不到镜像），主题「欢迎加入博客」，投递 `sent`，Mailpit 共 7 封
- [x] 9.2 四类事件逐一触发并在 Mailpit 收到，事件类型与模板对应；验证：欢迎加入博客 / 新登录提醒 / 密码已修改 / 评论审核结果 四类主题各至少 1 封
- [x] 9.3 SMTP 停机：业务仍成功，worker 按退避重试，恢复后补发；验证：停 Mailpit 后注册 201，投递 `pending attempts=1`、`next_run_at≈+58s`、`last_error=连接 SMTP...`；恢复并快进到点后 `sent attempts=2`
- [x] 9.4 Kafka 停机：业务写入与 outbox 成功，relay 恢复后补发；验证：停 kafka 后注册 201，投递 `pending attempts=0`、outbox 未发布；恢复后 `sent attempts=1`
- [x] 9.5 worker 强杀：`processing` 记录在 stale 后被回收，`attempts` 不被重复消耗；验证：手工插入 `processing attempts=1 locked_at=now()-5m`，janitor 下一轮回收，最终 `sent attempts=2`（不是 3）
- [x] 9.6 数据量：100 万投递行下 `EXPLAIN (ANALYZE, BUFFERS)`；验证：Claim by id 7.8ms 走 `idx_notification_deliveries_claim`；到点 pending 批扫 0.8ms；清理 1000 行 4.0ms；25 万 pending 计数 174ms
- [x] 9.7 安全：日志脱敏、payload 只有 `delivery_id`、模板无敏感信息、SMTP 密码不落日志；验证：worker 日志 grep 邮箱/密码 0 命中；outbox payload 均为 `{"delivery_id": N}`；模板与日志脱敏测试通过
- [x] 9.8 运行 `make check-matrix`、`make check-tests`、`make check-report TEST_LOG=<log>`；验证：`make check-matrix ALL=1` 两个 change 均 7/7；`make check-tests` 30 个包 OK（service 85.3%）；`make check-report TEST_LOG=/tmp/h4-full-20261211.log` 输出 OK
- [x] 9.9 `openspec validate add-notification-pipeline --strict` 通过，MODIFIED 场景与主 spec 对齐；验证：`openspec validate add-notification-pipeline --strict` → valid；`openspec validate --specs` → 10 passed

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
