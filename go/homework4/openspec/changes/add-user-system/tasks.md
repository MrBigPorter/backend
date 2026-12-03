# Tasks

## 1. 前置检查与迁移 000006

- [ ] 1.1 实施前检查：`make migrate-version` 必须为 5，`posts` 必须已有 `status`、`view_count`、`deleted_at`，`pkg/pagination` 与六字段信封已合入。验证：命令输出为 5，`\d posts` 显示三列，`go test ./pkg/pagination` 通过；任一条件不满足则停止本变更。
- [ ] 1.2 迁移前检查 `lower(email)` 重复：执行 `SELECT lower(email), count(*) FROM users GROUP BY 1 HAVING count(*) > 1`。验证：结果为空；若有重复，停止迁移并把去重 SQL 写入 `docs/runbook.md`。
- [ ] 1.3 新增 `migrations/000006_user_profile.up.sql`：五个 `ADD COLUMN IF NOT EXISTS`、幂等回填、`nickname` NOT NULL、`role` 默认值与 NOT NULL、按 `conrelid` 判存在的 `users_role_check`、`users_email_lower_uidx` 唯一索引、替换 `idx_users_email`、`idx_comments_pending_created_at_id` 部分索引。验证：空库与有数据测试库 `make migrate-up` 成功，版本为 6，两个索引 `indisvalid=true`，历史行 `nickname=username`、`role=user`。
- [ ] 1.4 新增 `migrations/000006_user_profile.down.sql`：按相反顺序删 pending 索引、重建 `idx_users_email`、删 lower(email) 索引、删五列。验证：`down 1` 后版本回到 5，旧唯一索引恢复、新索引与五列消失；up→down→up 结构一致。
- [ ] 1.5 更新 `migrations/migrate_test.go`：断言版本 5→6、五列与默认值、role CHECK、回填、两个索引有效、down/up 可重复。验证：`go test ./migrations` 通过。
- [ ] 1.6 10 万用户 + 20 万评论迁移验证：在独立测试库准备数据后执行 `up`。验证：迁移成功、两个索引 `indisvalid=true`，记录耗时；`CREATE INDEX CONCURRENTLY` 期间并发写入不阻塞。
- [ ] 1.7 更新 `docs/database.md` 与 `docs/runbook.md`：000006 的 up/down、role 约束、小写邮箱唯一索引、pending 部分索引、重复邮箱去重、`CONCURRENTLY` 中断恢复、down 删列的数据丢失警告。验证：文档 SQL 与迁移文件逐行一致，按中断恢复步骤可在测试库恢复。

## 2. 模型、公开投影与 repository

- [ ] 2.1 `models.User` 增加 `Nickname`、`AvatarKey`（`json:"-"`）、`AvatarURL`、`Role`（`json:"-"`）、`PasswordUpdatedAt`；增加 `RoleUser`/`RoleAdmin` 常量；`UserPublic` 增加 `Nickname`、`AvatarURL`。验证：`json.Marshal(models.User{...})` 不出现 password、token_version、role、avatar_key。
- [ ] 2.2 `repository/repository.go` 的 `selectUserPublic` 改为 `id, username, nickname, avatar_url`；更新 `repository/public_columns_test.go`。验证：测试断言公开投影绝不选择 email、password、token_version、role、avatar_key。
- [ ] 2.3 `repository.UserRepository` 增加 `FindProfileByID`、`FindPasswordByID`、`UpdateNickname`、`UpdateAvatar`、`ClearAvatar`、`ChangePassword`。验证：集成测试断言资料查询不读 password/token_version/avatar_key；`ChangePassword` 在密码不匹配时 `RowsAffected=0`。
- [ ] 2.4 `repository.CommentRepository` 增加 `ListByStatus(ctx, status, limit, offset)` 与 `Review(ctx, id, from, to)`。验证：集成测试断言队列只计/只返 pending 且排除软删评论和软删文章；条件更新对非 pending 返回 0。
- [ ] 2.5 `repository.PostRepository` 增加 `UpdateFieldsAsAdmin` 与 `DeleteAsAdmin`，WHERE 只带 `id`，仍受 GORM 软删条件约束。验证：集成测试断言管理员可更新/软删他人草稿与已发布文章，已软删目标影响 0 行。
- [ ] 2.6 新增业务错误 `ErrWrongPassword`、`ErrCommentAlreadyReviewed`、`ErrRoleForbidden`、`ErrStorageUnavailable`，并与 handler 状态码映射表对齐。验证：`errors.Is` 单测覆盖每个错误到 400/403/409/503 的映射。
- [ ] 2.7 更新 `docs/adversarial-checklist.md` 的数据访问说明：公开投影扩展为四个字段，新增 role/avatar_key 排除项。验证：文档与 `public_columns_test.go` 断言一致。

## 3. 个人资料、改密与角色

- [ ] 3.1 新增 `service/user.go` 的 `GetProfile` 与 `UpdateProfile`：昵称 trim、1–50 rune、拒绝 NUL/控制字符、只写 nickname。验证：表驱动测试覆盖 1/50/51 rune、空白、控制字符、重复昵称、伪造 role/email。
- [ ] 3.2 `service/user.go` 的 `ChangePassword`：校验 6–72 字节、bcrypt 比对旧密码、条件 UPDATE、`token_version+1`、`password_updated_at`。验证：单测覆盖旧密码错、新密码边界；50 轮并发改密测试断言最多一个成功且版本只加一次。
- [ ] 3.3 `service/auth.go` 的注册设置 `Nickname=username`、`Role=RoleUser`；登录返回的用户视图包含新字段。验证：service 测试断言新账号昵称、角色、空头像；响应不含 password/token_version/avatar_key。
- [ ] 3.4 `middleware/auth.go` 查询改为 `Select("token_version", "role")` 并 `ctx.Set("role", ...)`；新增 `middleware.RequireAdmin`。验证：middleware 测试覆盖 user 403、admin 放行、无 role 403、无 token 401、数据库故障 503；提升/降权后旧 token 立即按新 role 判断。
- [ ] 3.5 新增 `handlers/user_dto.go` 八字段 `userResponse`、`handlers/user.go` 与 `/users/me` 三个路由；资料更新返回八字段，改密返回 data null 且 `Cache-Control: no-store`。验证：handler 测试断言字段集合、400/401/403/503 映射、改密响应头。
- [ ] 3.6 更新注册/登录 handler 与 `handlers/auth_dto.go` 为八字段；更新既有字段集合断言。验证：`go test ./handlers ./service` 通过，`grep` 响应示例与新 DTO 一致。
- [ ] 3.7 `router.Handlers` 增加 `User`，`main.go` 装配 `UserRepository → UserService → UserHandler`。验证：路由测试断言三个资料路由存在；`go build ./...` 与 smoke 注册/登录/资料读取通过。
- [ ] 3.8 更新 `docs/api.md`、`docs/architecture.md`、`docs/errors.md`：资料字段、改密失效规则、role 不入 JWT、403/400 场景。验证：文档字段与 handler 测试输出一致，`grep -rn "role.*claim" docs/` 指向「不加入 claim」的说明。

## 4. 头像上传与 S3/MinIO

- [ ] 4.1 新增 `pkg/storage`：`Store` 接口、`S3` 实现（自定义 endpoint、path-style、静态凭据）、`Disabled` 实现、`ErrStorageUnavailable`。验证：fake 与单元测试覆盖 Put/Delete/PublicURL 和 Disabled 错误；编译不依赖真实 S3。
- [ ] 4.2 `config/config.go` 增加 `S3_ENDPOINT`、`S3_REGION`、`S3_BUCKET`、`S3_ACCESS_KEY`、`S3_SECRET_KEY`、`S3_USE_PATH_STYLE`、`S3_PUBLIC_BASE_URL`、`AVATAR_MAX_BYTES`。验证：配置测试覆盖默认值、部分配置注入 Disabled、`AVATAR_MAX_BYTES<=0` 启动失败、prod 缺 S3 的明确错误。
- [ ] 4.3 `service/user.go` 实现头像上传校验：文件 ≤512 KiB、`http.DetectContentType` 只允许 JPEG/PNG、`image.DecodeConfig` 尺寸 ≤4096×4096、忽略原始文件名、随机 key `avatars/{userID}/{hex}.{ext}`。验证：表驱动测试覆盖超限、SVG、伪装 MIME、超大尺寸、路径穿越文件名、空文件；校验失败不写存储与数据库。
- [ ] 4.4 新增 multipart handler `PUT /users/me/avatar`：`MaxBytesReader`、解析 `avatar`、调用 service、返回八字段资料；数据库失败时 best-effort 删除新对象。验证：handler 测试用 fake store 覆盖成功、400、503、500 与清理调用；20 goroutine 并发上传无 500，数据库指向的对象存在。
- [ ] 4.5 新增 `DELETE /users/me/avatar`：清空两列、best-effort 删除对象、无头像幂等 200。验证：handler 测试覆盖有/无头像、对象删除失败仍 200、未登录 401。
- [ ] 4.6 `docker-compose.yml` 增加 MinIO 与初始化桶（public-read），`.env.example` 增加 S3/头像配置。验证：`docker compose config` 通过；`docker compose up -d minio` 后手测上传、访问 `avatar_url`、删除。
- [ ] 4.7 更新 `docs/api.md` 的头像上传/删除章节、`docs/environment.md` 与 `docs/runbook.md`：multipart 字段、大小/类型/尺寸限制、开发/生产 S3 差异、桶策略、凭据注入、头像 503、孤儿对象按 `avatars/` 前缀对账清理。验证：按文档在 MinIO 环境完成一次上传/删除，清理步骤可复现。

## 5. 管理员与文章管理

- [ ] 5.1 `service/post.go` 的 `Update`/`Delete` 增加 `isAdmin`：admin 跳过作者判断，仍先判 404；普通用户的 403/404 语义不变。验证：service 测试覆盖作者、普通非作者已发布 403、普通非作者草稿 404、admin 他人已发布与草稿成功、已软删 404。
- [ ] 5.2 `handlers/post.go` 从上下文读取 role 并传 `isAdmin`；`router.New` 增加 `admin := protected.Group("/admin", middleware.RequireAdmin())`，评论审核路由挂在该组。验证：路由测试断言 `/api/v1/admin/comments/pending` 对 user 403、admin 进入 handler。
- [ ] 5.3 文章 DTO 拆为详情 11 字段与列表摘要 10 字段，增加 nickname/avatar_url；创建/更新/发布/作者入口复用详情 DTO。验证：handler 测试断言字段集合恰好为 11/10、列表不含 content、无 email/role/avatar_key/deleted_at。
- [ ] 5.4 权限对抗：用户调用 admin 接口、用户改删他人已发布文章、用户改删他人草稿、请求体伪造 role/user_id、管理员改删他人草稿。验证：分别返回 403/403/404/忽略伪造字段/200；50 轮并发管理员更新不丢字段，`-race` 通过。
- [ ] 5.5 管理员写后失效：`isAdmin` 更新/删除成功后调用迭代 3 的缓存失效逻辑。验证：先读公开详情写缓存，再由管理员更新/删除，随后公开详情立即读到新值或 404。
- [ ] 5.6 更新 `docs/api.md` 与 `docs/errors.md`：admin 文章管理范围、不包含发布他人草稿、403/404 顺序、字段变更。验证：文档示例与 handler 测试一致。

## 6. 评论审核

- [ ] 6.1 `service/comment.go` 创建改为 `Status: pending`；公开列表仍只查 approved。验证：service 测试断言创建后公开列表不含、数据库中为 pending；管理员队列含。
- [ ] 6.2 `handlers/comment_dto.go` 扩为九字段（status、nickname、avatar_url）；创建响应显示 pending，公开列表 status 恒为 approved。验证：handler 测试断言字段集合、创建 201 pending、公开列表 approved、无 deleted_at/内部字段。
- [ ] 6.3 新增待审核队列 handler `GET /admin/comments/pending`：复用迭代 3 分页与六字段信封，只列 pending、未软删、文章未软删，按 `created_at ASC, id ASC`。验证：handler/repository 测试覆盖分页、空队列、非法 page、排除 deleted 与已删文章、user 403、未登录 401。
- [ ] 6.4 新增审核 handler `PATCH /admin/comments/:id/status`：只接受 approved/rejected，调用条件更新；不存在/已删 404，终态 409，非法值 400。验证：handler 测试覆盖 approve/reject、重复审核、approved→rejected、非法 id/status、user 403、user 探测不存在评论仍 403。
- [ ] 6.5 审核并发：20 goroutine 同时审核同一条 pending 评论，循环 50 轮。验证：每轮恰好一个 200，其余 409/40900；无 500、`-race` 通过；数据库状态只变一次。
- [ ] 6.6 审核生命周期：作者先软删评论再审核；文章先软删后队列与审核。验证：审核返回 404，队列排除该评论，不出现 500。
- [ ] 6.7 更新 `docs/api.md`、`docs/errors.md`、`docs/testing.md`：审核队列、状态机、409/40900、user 403 优先于 404、测试隔离方式。验证：文档示例与 handler 测试一致，`grep -rn "40900" docs/` 包含注册与审核两处正确说明。

## 7. 公开投影与缓存一致性

- [ ] 7.1 修改迭代 3 详情缓存快照：不存 nickname/avatar_url；命中时把 view_count 与作者 nickname/avatar_url 合并为一条 `posts JOIN users` 实时查询。验证：service 测试用 fake cache 断言快照字段、命中查询参数与合并结果；缓存损坏仍按 miss 处理。
- [ ] 7.2 资料更新后一致性：用户改昵称/头像后，文章详情（缓存命中）、文章列表、热门的作者字段立即为新值；评论列表同样为新值。验证：集成测试先请求详情写缓存，再改资料，再请求并断言新值；缓存删除失败时记录 warn 且不返回 5xx。
- [ ] 7.3 更新 `docs/architecture.md` 与 `docs/api.md` 的缓存说明：详情快照不存可变作者字段、命中时合并、TTL 兜底。验证：文档描述与 `pkg/cache`/service 实现一致，不出现「昵称头像随快照缓存」的旧描述。

## 8. 配置、装配与全局文档

- [ ] 8.1 `main.go` 装配顺序：db → storage（可选）→ repository → service（注入 storage）→ handler → router；S3 未配置时注入 Disabled，启动不失败。验证：有/无 S3 配置各启动一次，日志清晰，头像接口分别 200/503。
- [ ] 8.2 优雅关闭回归：改密、资料更新、头像上传进行中 `kill -TERM`。验证：在途请求完成，退出码 0，无 panic、无 goroutine 泄漏（goleak 或 pprof 对比）。
- [ ] 8.3 更新 `README.md`、`docs/roadmap.md`、`docs/requirements.md`：迭代 4 状态、接口清单、敏感词过滤留待后续、首个 admin 运维 SQL、非目标。验证：README 接口列表包含 `/users/me`、头像与 `/admin/comments`；roadmap 与 tasks 完成度一致。
- [ ] 8.4 更新 `docs/testing.md` 的迭代 4 用例与环境变量：S3 fake、MinIO 手测、改密/审核并发、迁移大数据准备。验证：按文档步骤可复现资料、头像、审核、迁移用例。

## 9. 集成验收与对抗性反查

### 测试矩阵

> 每行对应 `specs/*/spec.md` 的 Scenario 或具体测试；第三列写测试名、命令或 tasks 编号。

| 维度 | 状态 | 验证方式 / 不适用原因 |
|---|---|---|
| 正例 | 覆盖 | 资料、头像、改密、审核合法路径；tasks 9.1、9.7 |
| 反例 | 覆盖 | 空昵称、头像 513 KiB/SVG/伪装/超大、旧密码错；tasks 9.3 |
| 并发 | 覆盖 | 20 goroutine × 50 轮审核同一评论、并发 approve/reject；tasks 9.2 |
| 异常故障 | 覆盖 | S3 不可用、DB 连接失败、bcrypt 极端输入；tasks 9.6 |
| 生命周期 | 覆盖 | 改密/上传中 SIGTERM、迁移 5↔6 中断恢复；tasks 8.2、9.4 |
| 数据量 | 覆盖 | 10 万用户 + 20 万 pending 评论 `EXPLAIN`；tasks 9.5 |
| 安全 | 覆盖 | 权限矩阵、伪造 role/status、改密后旧 token、日志凭据；tasks 9.1、9.9 |

- [ ] 9.1 权限矩阵：普通用户调 admin 队列/审核/非法 id、改删他人文章；管理员改删他人草稿；伪造 role/status/user_id；改密后旧 token。验证：状态码与契约一致，越权 403、草稿探测 404、旧 token 401，响应与日志无凭据。
- [ ] 9.2 审核状态机并发：20 goroutine × 50 轮审核同一评论；并发 approve/reject 混合。验证：每轮只有一个 200，其余 409；终态不变；无 500、无 DATA RACE。
- [ ] 9.3 头像对抗：513 KiB、SVG、伪装 PNG、4097×4097、路径穿越文件名、重复上传、S3 停止/超时、数据库更新失败。验证：400/500/503 与契约一致；不写半条数据；对象清理被调用；响应不含 endpoint/凭据。
- [ ] 9.4 迁移生命周期：空库全量 up、有数据 up、重复邮箱失败、`CONCURRENTLY` 中断后按 runbook 恢复、down/up。验证：版本 5↔6 正确，索引 `indisvalid=true`，down 后结构与数据符合文档。
- [ ] 9.5 数据量：10 万用户 + 20 万 pending 评论，对审核队列跑 `EXPLAIN (ANALYZE, BUFFERS)`。验证：命中 `idx_comments_pending_created_at_id`，分页不超 size，无 N+1，记录耗时与响应字节。
- [ ] 9.6 依赖故障：S3 不可用、数据库连接失败、bcrypt 极端输入。验证：分别返回 503/500/400，不返回 5xx 中的内部细节，恢复后功能可用。
- [ ] 9.7 观测：固定 `X-Request-ID` 请求 403、409、头像 503、改密成功。验证：响应头、响应体、访问日志、错误日志的 `request_id` 一致；日志不含密码、token、S3 凭据或请求体。
- [ ] 9.8 不适用项说明：分布式锁、MQ、跨实例会话/缓存、多机房、敏感词策略。验证：在 `docs/test-report.md` 写明不适用原因与留待迭代，不伪造 probe 结果。
- [ ] 9.9 更新 `docs/test-report.md` 新增迭代 4 一节，写入 9.1–9.8 的真实输出、命令与已知边界。验证：报告中的命令与数字可复现，`git status` 只包含预期文件。

## Workflow follow-up

- 代码与测试评审通过后运行 `openspec validate add-user-system --strict`，归档并同步 `user-profile`、`comment-moderation`、`user-auth`、`posts`、`comments`、`user-data-access` 六个主 spec。
- 归档前再次确认迭代 2/3 已归档，`posts`/`comments` 的 MODIFIED 场景没有丢失。
- 归档后同步 README 的迭代状态与规格列表。
- 按用户要求提交、推送并开 PR。
