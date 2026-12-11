# AI 编码闭环

这份文档定义本项目在「代码、文档、测试都由 AI 起草」时，如何保证交付物不是“测试绿了但没人知道对不对”。它不承诺零 bug；它承诺三件事：

1. 问题更容易在合并前被抓到；
2. 失败更便宜（小 diff、可回滚、证据可复跑）；
3. 每条“完成”结论都有证据，而不是一句“已测试”。

适用所有变更。L0 可以只跑机器门禁；L1/L2 必须走完整闭环。相关入口：[testing.md](testing.md) §5.9、[adversarial-checklist.md](adversarial-checklist.md) §3、[bugs.md](bugs.md)。

## 一、六环节

| 环节 | 谁做 | 产出 | 出口条件 |
|---|---|---|---|
| 0 需求 | 人定目标/非目标/验收标准，AI 起草 | proposal + 可测试的 spec delta | 人批准 |
| 1 设计 | AI 出方案 + 风险表（并发/数据量/生命周期/安全/跨层时序） | design + 测试矩阵行 | 人审取舍与不变量 |
| 2 实现 | AI 写代码、测试、文档 | 小批量 diff | 自测通过 |
| 3 机器门禁 | 机器 | 编译/vet/lint/race/迁移/矩阵/报告 | 全绿 |
| 4 独立评审 | fresh-context reviewer + 人 | 指到行的 findings | 无未解决阻塞项 |
| 5 证据与发布 | 机器 + 人 | 证据表、发布记录 | 每条验收标准有证据 |
| 6 回灌 | AI 起草，人确认 | `bugs.md` → 新检查 | 下次闭环生效 |

环节 0 的验收标准必须写成“测试名 / 命令 / 可观察输出”。只写“支持改昵称”不算验收标准；写“`TestUpdateNickname` 覆盖成功、空昵称 400、他人资料 403”才算。ESEM 2026 对 119 个仓库的研究显示，规格本身不降低缺陷率，能降低歧义的是可执行验收。

## 二、四条不可委托的规则

1. **规格由人拥有**，AI 只能起草。验收标准是否可测试，由人批准。
2. **实现者和评审者不能是同一个上下文**。AI 不能批准自己；评审使用 fresh 子代理，不携带实现对话。
3. **“完成”不是测试绿**。完成 = 每条验收标准有可复跑证据 + 高风险项有独立评审记录 + 门禁全绿 + 文档断言可被脚本验证。
4. **逃逸的 bug 必须变成永久检查**。修完不算完；同一 PR 要带一个新测试、门禁、清单项或启动断言。

## 三、人的职责

人只碰三处，其余交给机器和 reviewer：

- **批准验收标准**是否可测试；
- **抽审测试质量**：随机挑 2–3 个关键测试，做“改坏实现必须变红”的验证；
- **审高风险 diff**：`WHERE` 条件、事务边界、列投影、错误映射、迁移与回滚；
- 最终签 merge。

抽审不是把整个 diff 重读一遍。L1 抽测试；L2 必须看关键 hunk，其余按风险抽样。

## 四、风险分档

| 档位 | 范围 | 最少动作 |
|---|---|---|
| L0 | 文档、注释、格式、纯文案 | 机器门禁 |
| L1 | 普通 CRUD、查询、单表校验 | 门禁 + fresh reviewer + 人抽 2–3 个测试 |
| L2 | 鉴权/权限、迁移与回填、事务/并发、缓存一致性、文件与对象存储、部署与关停 | 全流程 + 人审关键 hunk + 运行时探针 |

L2 不能只靠单测。DORA 2025 的结论是 AI 提升吞吐但可能降低交付稳定性；稳定性要在运行时看：关停、超时、连接池、缓存回源、迁移回滚。探针清单见 [adversarial-checklist.md](adversarial-checklist.md) §3。

## 五、独立评审协议

### 输入

Reviewer 只拿三样：

1. spec 的验收标准；
2. diff（或明确的文件范围）；
3. 风险表（并发/数据量/生命周期/安全/跨层时序）。

不给对话历史，不给实现者自评，不让 reviewer 猜“当时为什么这么写”。

### 禁止

- 不改代码、不提交、不碰工作区；
- 不把“测试绿了”当作正确性证据；
- 不提出无法给出触发条件的风格意见；
- 不评审没有 diff 的“设计想法”。

### finding 格式

每条 finding 必须写成：

```text
文件:行号 | 级别（阻塞/建议） | 触发条件 | 错误结果
```

说不出可复现失败场景的，不算 finding。示例：

```text
repository/user.go:88 | 阻塞 | 两个请求同时 BindAvatar 同一用户、不同 fileID | 旧文件的 attached_at 不会被清，files 表留下两个 attached 记录
```

### 审测试三问

1. 把实现改坏，这条断言会不会红？
2. 失败路径（404/403/409/超时/回滚）有没有用例？
3. 并发用例是真并发（goroutine + 同一 start channel）还是顺序跑？

三问有一问答不上来，测试就算草稿，不算证据。SWE-Mutation 等研究表明，AI 生成的测试可以覆盖率很高但判别力很弱；覆盖率只回答“有没有执行到”，不回答“错了会不会红”。

### 评审预算

Sonar 2026 的调查里，38% 的开发者认为审 AI 代码比审同事代码更费劲。为了避免橡皮图章：

- 单次 diff 控制在 **400 行改动以内**（不含生成代码和纯文档）；超过就拆成可独立验证的小批。
- L1 由 reviewer 全量读；人只抽测试。
- L2 由 reviewer 全量读，人必须看 `WHERE`、事务、列投影、错误映射、迁移这五类 hunk。
- 测试断言的修改必须在 PR 里写理由；reviewer 核对“是修测试还是修实现”。

## 六、证据表

每个 change 在 `tasks.md` 或 PR 描述里放一张固定表。没有证据的条目写“未验证 + 原因”，不要写“已测试”。

| 需求/风险 | 证据（测试名或命令） | 最近结果 | 谁验的 |
|---|---|---|---|
| 例：改昵称成功 | `TestUpdateNickname` | 示例：`<日期>` 运行 `<命令>`，输出 `<关键行>` | AI + 人抽审 |
| 例：L2 优雅关停 | `scripts/check-graceful-shutdown.sh` | 示例：`<日期>` 退出码 0，在途请求完成 | 人 |

“最近结果”要能指向一次真实执行：测试名、命令、日期、关键输出。不能只写“通过”。

## 七、回灌

逃逸到合并后的 bug，修完必须回到 [bugs.md](bugs.md) 补一条，并在同一 PR 增加一个永久检查：

- 能写成测试的，加 `*_test.go`；
- 能写成门禁的，加 `scripts/` 或 `Makefile` 检查；
- 只能人工发现的，加进 [adversarial-checklist.md](adversarial-checklist.md) 的清单项。

新检查不通过，PR 不能合。只修 bug 不加检查，视为未完成。

## 八、度量

先人工数，不引入平台。连续几轮没有改善，说明闭环被形式化了，要停下来改流程。

| 指标 | 怎么数 | 用途 |
|---|---|---|
| mutation score | `make mutation PKG=./repository` 的 Killed / (Killed + Lived) | 测试判别力 |
| 逃逸缺陷数 | 合并后发现的 bug 数 | 闭环是否真的拦住问题 |
| 门禁/评审拦截数 | CI 红、reviewer 阻塞 finding 的数量 | 哪一层在起作用 |
| 证据完整率 | 证据表里有测试名/命令的行数 ÷ 总行数 | 是否又在写“已测试” |

覆盖率不作为质量结论。`make check-tests` 里的 70% 只是“有没有测试”的下限；测试好不好，看 mutation 和失败路径用例。

## 九、与现有门禁的关系

闭环不替代现有门禁，而是把门禁串起来：

```bash
make test                 # 真跑，含 -race
make check-matrix ALL=1   # 矩阵行可定位
make check-tests          # 每个包有测试
make check-report TEST_LOG=/tmp/full.log
make mutation PKG=./repository   # 按需抽检，不阻塞日常提交
```

CI 已经覆盖前四项。mutation 目前只在 `workflow_dispatch` 手动触发，非阻塞；稳定后再考虑设为 required。

## 十、试点记录

试点对象：迭代 4 第 3 组（service：个人资料、改密码、角色）。当前状态：**未开始**。试点结束后只写实测数字；跑不了的写“未验证”，不补想象数据。

| 指标 | 实测 | 备注 |
|---|---|---|
| mutation score（`./repository`） | 未开始 | 试点后填 |
| 逃逸缺陷数 | 未开始 | 试点后填 |
| 门禁/评审拦截数 | 未开始 | 试点后填 |
| 证据完整率 | 未开始 | 试点后填 |

### 10.1 种子 bug 实验（2026-12-09）

目的：确认机器门禁、reviewer、mutation 各能抓到哪一层。实验先在 `/tmp` 备份文件，注入后运行目标测试，结束后按 sha256 校验恢复；两个文件都恢复成功。

| 种子 bug | 机器门禁 | mutation | fresh reviewer | 说明 |
|---|---|---|---|---|
| `UpdateFields` 的 `user_id = ?` 改成 `!=` | 抓到 | 不适用 | 未跑 | `TestPostRepositoryUpdateFields` 两个子用例红：作者更新 0 行、非作者更新 1 行。gremlins 变异 Go 运算符，不改 SQL 字符串。 |
| `FindProfileByID` 投影去掉 `created_at`/`updated_at` | 漏掉 → 补断言后抓到 | 不适用 | 抓到 | reviewer 指到 `repository/user.go:150`，并指出 `TestUserRepositoryFindProfileByID` 没有断言时间字段；按建议补断言后，正确实现绿、注入 bug 红、恢复后绿。删除字符串切片元素不是 gremlins 的变异算子。 |

结论：

- 现有测试对“越权更新”有判别力；对“响应字段完整”原本没有断言。已补 `CreatedAt`/`UpdatedAt` 非零断言，机器门禁现在能抓住这个回归。
- reviewer 在没有对话历史、只给规格和 diff 的情况下，给出了 `文件:行号` 和可复现后果，验证了独立评审这一层。
- mutation 不是万能的：它只测被覆盖的 Go 代码，SQL 字符串、字段列表这类缺陷要靠评审和契约测试。
- 种子 bug 2 正是“测试绿但规格没满足”的例子，说明 fresh reviewer 和证据表不能省。

### 10.2 迭代 4.5a 证据表（2026-12-11）

变更：`add-notification-pipeline`（L2：事务、并发消费、Kafka、SMTP、关停）。独立评审与 mutation 抽检尚未跑，先记录已有证据。

| 需求/风险 | 证据（测试名或命令） | 最近结果 | 谁验的 |
|---|---|---|---|
| 注册/登录/改密/审核与投递同事务 | `TestRegisterRegistersWelcomeDelivery`、`TestLoginRegistersAlertDelivery`、`TestChangePasswordRegistersDelivery`、`TestReviewCommentRegistersModerationDelivery` | 2026-12-11 `go test -race ./repository ./service`，全部 PASS | AI |
| 同一 `event_id` 不重复投递、不重复写 outbox | `TestUserRepositoryCreateWithEvent`、`TestCommentRepositoryReviewWithEvent`、`TestReviewCommentConcurrentRegistersOnce` | 同上，PASS | AI |
| 正常发送与状态写回 | `TestWorkerSendsAndMarksSent`、`TestWorkerMarkSentFailureReturnsError` | 2026-12-11 `go test -race ./cmd/mail-worker`，PASS | AI |
| 重复/毒消息不阻塞分区 | `TestWorkerDuplicateMessageIsCommitted`、`TestWorkerMalformedMessageIsCommitted` | 同上，PASS | AI |
| 重试退避与 DLQ | `TestWorkerRetryBackoffSequence`、`TestWorkerExhaustedAttemptsGoesToDLQ`、`TestWorkerPermanentFailureGoesToDLQ` | 同上，PASS | AI |
| 停机宽限不消耗次数 | `TestWorkerShutdownDoesNotConsumeAttempts` | 同上，PASS | AI |
| stale 回收与清理 | `TestNotificationRepositoryRecoverStale`、`TestNotificationRepositoryDeleteTerminalBefore` | `go test -race ./repository`，PASS | AI |
| 隐私：Kafka/日志/模板不含敏感数据 | `TestRenderIgnoresSensitiveExtraData`、`TestWorkerLogsDoNotLeakSensitiveData`、`TestNotificationDeliveryJSONOmitsSensitiveFields` | `go test -race ./pkg/mailer ./cmd/mail-worker ./models`，PASS | AI |
| Mailpit 实收四类邮件 | 手工：注册/登录/改密/审核后看 `http://localhost:8025` | 2026-12-11 PASS：四类主题齐全，共 7 封；Docker Hub 被拒，改用 `go install` 的 Mailpit 二进制 | AI |
| SMTP/Kafka 停机演练 | 手工：停 Mailpit / Kafka 后观察 attempts 与 DLQ | 2026-12-11 PASS：SMTP 停机后 `pending attempts=1` 并按约 1m 重试；Kafka 停机后 outbox 不发布、恢复后补发 | AI |
| 强杀 worker 的 stale 恢复 | 手工：`kill -9` 后等 janitor | 2026-12-11 PASS：`processing locked_at=now()-5m` 被回收，最终 `sent attempts=2` | AI |
| 迁移 000008 down/up | runbook §3.4 空库/有数据演练 | 2026-12-11 已记录耗时与约束抽查 | AI |
| 独立评审 / mutation | fresh reviewer、`make mutation PKG=./repository` | 未跑 | — |

## 十一、不承诺

- 不承诺零 bug、万无一失；
- 不把覆盖率当质量门槛；
- 不引入外部 SaaS 评审平台；
- 不新增“禁止改测试文件”的 hook（会误伤正常写测试）；改用 PR 模板说明 + reviewer 核对。
