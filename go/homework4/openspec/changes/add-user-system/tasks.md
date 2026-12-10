# Tasks

## 1. 前置检查与迁移 000007

- [x] 1.1 实施前检查：`make migrate-version` 必须为 6，`posts` 必须已有 `status`、`view_count`、`deleted_at`，`files` 表与 `files.attached_at` 已存在，`pkg/pagination` 与六字段信封已合入。验证：命令输出为 6，`\d posts` 与 `\d files` 显示所需列，`go test ./pkg/pagination` 通过；任一条件不满足则停止本变更。
- [x] 1.2 迁移前检查 `lower(email)` 重复：执行 `SELECT lower(email), count(*) FROM users GROUP BY 1 HAVING count(*) > 1`。验证：结果为空；若有重复，停止迁移并把去重 SQL 写入 `docs/runbook.md`。
- [x] 1.3 新增 `migrations/000007_user_profile.up.sql`：五个 `ADD COLUMN IF NOT EXISTS`（含 `avatar_file_id bigint REFERENCES files(id) ON DELETE SET NULL`）、幂等回填、`nickname` NOT NULL、`role` 默认值与 NOT NULL、按 `conrelid` 判存在的 `users_role_check`、`users_email_lower_uidx` 唯一索引、替换 `idx_users_email`、`idx_comments_pending_created_at_id` 部分索引。验证：空库与有数据测试库 `make migrate-up` 成功，版本为 7，两个索引 `indisvalid=true`，历史行 `nickname=username`、`role=user`。
- [x] 1.4 新增 `migrations/000007_user_profile.down.sql`：按相反顺序删 pending 索引、重建 `idx_users_email`、删 lower(email) 索引、删五列。验证：`down 1` 后版本回到 6，旧唯一索引恢复、新索引与五列消失、`avatar_file_id` 外键消失；up→down→up 结构一致。
- [x] 1.5 更新 `migrations/migrate_test.go`：断言版本 6→7、五列与默认值、role CHECK、`avatar_file_id` 外键、回填、两个索引有效、down/up 可重复。验证：`go test ./migrations` 通过。
- [x] 1.6 10 万用户 + 20 万评论迁移验证：在独立测试库准备数据后执行 `up`。验证：迁移成功、两个索引 `indisvalid=true`，记录耗时；`CREATE INDEX CONCURRENTLY` 期间并发写入不阻塞。
- [x] 1.7 更新 `docs/database.md` 与 `docs/runbook.md`：000007 的 up/down、`avatar_file_id` 外键、role 约束、小写邮箱唯一索引、pending 部分索引、重复邮箱去重、`CONCURRENTLY` 中断恢复、down 删列的数据丢失警告。验证：文档 SQL 与迁移文件逐行一致，按中断恢复步骤可在测试库恢复。

## 2. 模型、公开投影与 repository

- [x] 2.1 `models.User` 增加 `Nickname`、`AvatarFileID`（`json:"-"`）、`AvatarURL`、`Role`（`json:"-"`）、`PasswordUpdatedAt`；增加 `RoleUser`/`RoleAdmin` 常量；`UserPublic` 增加 `Nickname`、`AvatarURL`。验证：`json.Marshal(models.User{...})` 不出现 password、token_version、role、avatar_file_id。
- [x] 2.2 `repository/repository.go` 的 `selectUserPublic` 改为 `id, username, nickname, avatar_url`；更新 `repository/public_columns_test.go`。验证：测试断言公开投影绝不选择 email、password、token_version、role、avatar_file_id。
- [x] 2.3 `repository.UserRepository` 增加 `FindProfileByID`、`FindPasswordByID`、`UpdateNickname`、`BindAvatar`、`ClearAvatar`、`ChangePassword`。验证：集成测试断言资料查询不读 password/token_version/avatar_file_id；`ChangePassword` 在密码不匹配时 `RowsAffected=0`。
- [x] 2.4 实现 `BindAvatar` 的事务：校验文件属于本人且 ready，写 `users.avatar_file_id`/`avatar_url`、新文件 `attached_at`、清旧文件 `attached_at`；任一步失败整体回滚。验证：注入中途错误后用户与两个文件状态都不变。
- [x] 2.5 实现 `ClearAvatar` 的事务：清空 `users.avatar_file_id`/`avatar_url` 与 `files.attached_at`；返回被解绑的文件 id 供 best-effort 清理。验证：无头像时返回空 id 且不报错。
- [x] 2.6 `repository.CommentRepository` 增加 `ListByStatus(ctx, status, limit, offset)` 与 `Review(ctx, id, from, to)`。验证：集成测试断言队列只计/只返 pending 且排除软删评论和软删文章；条件更新对非 pending 返回 0。
- [x] 2.7 `repository.PostRepository` 增加 `UpdateFieldsAsAdmin` 与 `DeleteAsAdmin`，WHERE 只带 `id`，仍受 GORM 软删条件约束。验证：集成测试断言管理员可更新/软删他人草稿与已发布文章，已软删目标影响 0 行。
- [ ] 2.8 新增业务错误 `ErrWrongPassword`、`ErrCommentAlreadyReviewed`、`ErrRoleForbidden`、`ErrAvatarFileInvalid`，并与 handler 状态码映射表对齐。验证：`errors.Is` 单测覆盖每个错误到 400/403/404/409 的映射。
- [x] 2.9 更新 `docs/adversarial-checklist.md` 的数据访问说明：公开投影扩展为四个字段，新增 role/avatar_file_id 排除项。验证：文档与 `public_columns_test.go` 断言一致。

## 3. 个人资料、改密与角色

- [x] 3.1 新增 `service/user.go` 的 `GetProfile` 与 `UpdateProfile`：昵称 trim、1–50 rune、拒绝 NUL/控制字符、只写 nickname；可选 `avatar_file_id` 委托绑定流程。验证：表驱动测试覆盖 1/50/51 rune、空白、控制字符、重复昵称、伪造 role/email。
- [x] 3.2 `service/user.go` 的 `ChangePassword`：校验 6–72 字节、bcrypt 比对旧密码、条件 UPDATE、`token_version+1`、`password_updated_at`。验证：单测覆盖旧密码错、新密码边界；50 轮并发改密测试断言最多一个成功且版本只加一次。
- [x] 3.3 `service/auth.go` 的注册设置 `Nickname=username`、`Role=RoleUser`；登录返回的用户视图包含新字段。验证：service 测试断言新账号昵称、角色、空头像；响应不含 password/token_version/avatar_file_id。
- [x] 3.4 `middleware/auth.go` 查询改为 `Select("token_version", "role")` 并 `ctx.Set("role", ...)`；新增 `middleware.RequireAdmin`。验证：middleware 测试覆盖 user 403、admin 放行、无 role 403、无 token 401、数据库故障 503；提升/降权后旧 token 立即按新 role 判断。
- [x] 3.5 新增 `handlers/user_dto.go` 八字段 `userResponse`、`handlers/user.go` 与 `/users/me` 三个路由；资料更新返回八字段，改密返回 data null 且 `Cache-Control: no-store`。验证：handler 测试断言字段集合、400/401/503 映射（403 当前无触发路径，4.2 头像绑定补）、改密响应头。
- [x] 3.6 更新注册/登录 handler 与 `handlers/auth_dto.go` 为八字段；更新既有字段集合断言。验证：`go test ./handlers ./service` 通过，`grep` 响应示例与新 DTO 一致。已完成：`userResponse` 复用 `ProfileResponse` 八字段，`toUserResponse` 补齐 nickname/avatar_url/role/updated_at；注册与登录测试断言字段集合恰好八个且不含 password。`go build ./...`、`go test ./handlers ./service` 通过。
- [x] 3.7 `router.Handlers` 增加 `User`，`main.go` 装配 `FileRepository → FileService → UserRepository → UserService → UserHandler`。验证：路由测试断言三个资料路由存在；`go build ./...` 与 smoke 注册/登录/资料读取通过。已完成：`internal/app/build.go` 已装配 `NewUserHandler(authSvc)` 并注入 `Handlers.User`；`router/router_test.go` 新增 `stubUser` 与 `TestRouterUserRoutes`，断言 GET/PUT `/api/v1/users/me`、PUT `/api/v1/users/me/password` 挂在 protected 组（无 token 返回 401 而非 404）。`go test ./router` 通过。
- [x] 3.8 更新 `docs/api.md`、`docs/architecture.md`、`docs/errors.md`：资料字段、改密失效规则、role 不入 JWT、403/400 场景。验证：文档字段与 handler 测试输出一致，`grep -rn "role.*claim" docs/` 指向「不加入 claim」的说明。已完成：`docs/api.md` 注册/登录示例改为八字段并新增「当前用户资料」章节（GET/PUT `/users/me`、PUT 密码、昵称 1–50 rune、改密后全 token 失效）；`docs/errors.md` 新增「八、用户资料与改密错误矩阵」并顺延后续章节；`docs/architecture.md` §十 改为已落地的用户体系说明。`grep -rn 'role.*claim' docs/` 命中 `architecture.md` 与 `api.md` 的「不加入 claims」。

## 4. 头像绑定与解绑

- [x] 4.1 `service/user.go` 实现 `BindAvatar`：校验文件属于本人、`purpose=avatar`、`status=ready`、未删除；他人文件按 404，非头像/非 ready 按 400/40001。验证：表驱动测试覆盖本人 ready、他人文件、attachment、pending、rejected、deleted。前置清理（2026-12-10 已完成）：删除文件层重复实现 `FileService.BindAvatar`/`UnbindAvatar`、`FileRepository.AttachAvatar`/`DetachAvatar` 及对应测试，头像绑定统一走 `UserRepository.BindAvatar` 四步事务；测试报告同步移除 TC-UPL-013/039、新增 TC-MW-034。已完成：`UserService`（`NewUserService(users, files, publicBaseURL)`）实现 `BindAvatar`，先只读 `FindByIDAndUser` 选错误码（他人/不存在/已软删 → `repository.ErrNotFound`；非 avatar 或非 ready → `ErrAvatarFileInvalid`），再拼 URL 调事务，最后返回八字段资料。`service/user_avatar_test.go` 的 `TestBindAvatarService` 覆盖成功/幂等/六种非法文件/换头像清旧 `attached_at`；`go test ./service ./handlers ./repository` 通过。
- [x] 4.2 `handlers/user.go` 的 `PUT /users/me` 接受可选 `avatar_file_id`，与昵称更新共用事务；响应仍为八字段。验证：handler 测试覆盖只改昵称、只绑头像、同时更新、非法 id。已完成：DTO 改为 `Nickname *string` / `AvatarFileID *uint`；新增 `UserRepository.UpdateProfile`（锁用户行后，文件三步仅在传 fileID 时执行，昵称和头像同一条 `Updates` 提交，返回旧文件 ID 供 4.5 清理）；`UserService.UpdateProfile` 负责「两个都没传 → 400/40000、昵称复用 `normalizeNickname`、文件复用 `avatarURL` 预查」；handler 错误映射 `ErrAvatarFileInvalid → 400/40001`、`ErrNotFound → 404/40400`；`build.go` 装配 `UserService`。测试：`TestUserHandlerUpdateProfileBindAvatar`、`...NicknameAndAvatar`、`...AvatarInvalid`（他人/attachment/pending/不存在，且昵称回滚）、`...EmptyBody`；`TestUserRepositoryUpdateProfile`（只改昵称/只换头像/同时改/文件非法回滚昵称/用户不存在）。
- [ ] 4.3 实现 `DELETE /users/me/avatar`：`ClearAvatar` 事务提交后 best-effort 删除文件记录与对象；无头像幂等 200；未登录 401。验证：handler/service 测试覆盖有/无头像、对象删除失败仍 200、重复删除。
- [ ] 4.4 实现绑定与解绑的并发和竞态测试：两个请求绑定不同文件、绑定与文件删除同时到达。验证：最终只有一个文件 `attached_at` 非空；删除接口在绑定成功后返回 409。
- [ ] 4.5 实现旧头像清理：替换头像后旧文件 `attached_at` 清空并 best-effort 删除；失败只 warn，不影响响应。验证：fake 删除失败时响应仍 200，日志含 warn 与 file_id。
- [ ] 4.6 更新 `docs/api.md` 的头像绑定/解绑章节、`docs/architecture.md` 与 `docs/runbook.md`：`avatar_file_id` 获取方式、绑定事务、`attached_at`、删除保护、旧对象清理。验证：按文档完成一次 presign→complete→绑定→解绑，文件删除保护行为可复现。

## 5. 管理员与文章管理

- [ ] 5.1 `service/post.go` 的 `Update`/`Delete` 增加 `isAdmin`：admin 跳过作者判断，仍先判 404；普通用户的 403/404 语义不变。验证：service 测试覆盖作者、普通非作者已发布 403、普通非作者草稿 404、admin 他人已发布与草稿成功、已软删 404。
- [ ] 5.2 `handlers/post.go` 从上下文读取 role 并传 `isAdmin`；`router.New` 增加 `admin := protected.Group("/admin", middleware.RequireAdmin())`，评论审核路由挂在该组。验证：路由测试断言 `/api/v1/admin/comments/pending` 对 user 403、admin 进入 handler。
- [ ] 5.3 文章 DTO 拆为详情 11 字段与列表摘要 10 字段，增加 nickname/avatar_url；创建/更新/发布/作者入口复用详情 DTO。验证：handler 测试断言字段集合恰好为 11/10、列表不含 content、无 email/role/avatar_file_id/deleted_at。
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
- [ ] 6.7 更新 `docs/api.md`、`docs/errors.md`、`docs/testing.md`：审核队列、状态机、409/40900、user 403 优先于 404、测试隔离方式。验证：文档示例与 handler 测试一致，`grep -rn "40900" docs/` 包含注册、审核与文件绑定三处正确说明。

## 7. 公开投影与缓存一致性

- [ ] 7.1 修改迭代 3 详情缓存快照：不存 nickname/avatar_url；命中时把 view_count 与作者 nickname/avatar_url 合并为一条 `posts JOIN users` 实时查询。验证：service 测试用 fake cache 断言快照字段、命中查询参数与合并结果；缓存损坏仍按 miss 处理。
- [ ] 7.2 资料更新后一致性：用户改昵称/头像后，文章详情（缓存命中）、文章列表、热门的作者字段立即为新值；评论列表同样为新值。验证：集成测试先请求详情写缓存，再改资料，再请求并断言新值；缓存删除失败时记录 warn 且不返回 5xx。
- [ ] 7.3 更新 `docs/architecture.md` 与 `docs/api.md` 的缓存说明：详情快照不存可变作者字段、命中时合并、TTL 兜底。验证：文档描述与 `pkg/cache`/service 实现一致，不出现「昵称头像随快照缓存」的旧描述。

## 8. 配置、装配与全局文档

- [ ] 8.1 `main.go` 装配顺序：db → file repository/service → user repository → user service（注入 file repository）→ handler → router；文件服务未启用时资料接口正常、头像绑定返回 503。验证：启用/关闭文件服务各启动一次，日志清晰，绑定接口分别 200/503。
- [ ] 8.2 优雅关闭回归：改密、资料更新、头像绑定进行中 `kill -TERM`。验证：在途请求完成，退出码 0，无 panic、无 goroutine 泄漏（goleak 或 pprof 对比）。
- [ ] 8.3 更新 `README.md`、`docs/roadmap.md`、`docs/requirements.md`：迭代 4 状态、接口清单、头像上传归 `add-file-upload`、敏感词过滤留待后续、首个 admin 运维 SQL、非目标。验证：README 接口列表包含 `/users/me`、头像绑定与 `/admin/comments`；roadmap 与 tasks 完成度一致。
- [ ] 8.4 更新 `docs/testing.md` 的迭代 4 用例与环境变量：文件 fake、头像绑定/解绑、改密/审核并发、迁移大数据准备。验证：按文档步骤可复现资料、头像绑定、审核、迁移用例。

## 9. 集成验收与对抗性反查

- [ ] 9.1 权限矩阵：普通用户调 admin 队列/审核/非法 id、改删他人文章；管理员改删他人草稿；伪造 role/status/user_id；改密后旧 token。验证：状态码与契约一致，越权 403、草稿探测 404、旧 token 401，响应与日志无凭据。
- [ ] 9.2 审核状态机并发：20 goroutine × 50 轮审核同一评论；并发 approve/reject 混合。验证：每轮只有一个 200，其余 409；终态不变；无 500、无 DATA RACE。
- [ ] 9.3 头像绑定对抗：他人文件、attachment、pending/rejected/deleted、伪造 avatar_file_id、重复绑定、解绑后删除、文件服务不可用、绑定事务失败。验证：400/404/409/503 与契约一致；不写半条数据；`attached_at` 只有一个文件非空；响应不含 endpoint/凭据。
- [ ] 9.4 迁移生命周期：空库全量 up、有数据 up、重复邮箱失败、`CONCURRENTLY` 中断后按 runbook 恢复、down/up。验证：版本 6↔7 正确，索引 `indisvalid=true`，down 后结构与数据符合文档。
- [ ] 9.5 数据量：10 万用户 + 20 万 pending 评论，对审核队列跑 `EXPLAIN (ANALYZE, BUFFERS)`。验证：命中 `idx_comments_pending_created_at_id`，分页不超 size，无 N+1，记录耗时与响应字节。
- [ ] 9.6 依赖故障：文件仓库不可用、数据库连接失败、bcrypt 极端输入。验证：分别返回 503/500/400，不返回 5xx 中的内部细节，恢复后功能可用。
- [ ] 9.7 观测：固定 `X-Request-ID` 请求 403、409、头像绑定 503、改密成功。验证：响应头、响应体、访问日志、错误日志的 `request_id` 一致；日志不含密码、token、文件凭据或请求体。
- [ ] 9.8 不适用项说明：分布式锁、MQ、跨实例会话/缓存、多机房、敏感词策略。验证：在 `docs/test-report.md` 写明不适用原因与留待迭代，不伪造 probe 结果。
- [ ] 9.9 更新 `docs/test-report.md` 新增迭代 4 一节，写入 9.1–9.8 的真实输出、命令与已知边界。验证：报告中的命令与数字可复现，`git status` 只包含预期文件。

### 测试矩阵

| 维度 | 状态 | 验证方式 / 不适用原因 |
|---|---|---|
| 正例 | 覆盖 | 3.1–3.6、4.1–4.3、6.1–6.4、9.1：资料读取/更新、只改昵称/只换头像/同时改、头像绑定/替换/解绑、改密、审核合法路径 |
| 反例 | 覆盖 | 3.1、4.1–4.3、9.3：空昵称、空请求体、绑定他人文件、attachment/pending/rejected/deleted 文件、旧密码错、非法审核状态 |
| 并发 | 覆盖 | 2.4、4.4、6.5、9.2：20 goroutine × 50 轮审核同一评论、并发 approve/reject、两个请求同时绑定不同头像、绑定与删除竞争 |
| 异常故障 | 覆盖 | 2.4、4.5、9.6：绑定事务中途失败、文件服务不可用、数据库连接失败、bcrypt 极端输入、旧头像清理失败 |
| 生命周期 | 覆盖 | 1.1–1.5、4.3、4.5、9.4：改密后旧 token、绑定/解绑后 `attached_at`、迁移 6↔7 中断恢复、SIGTERM |
| 数据量 | 覆盖 | 1.6、9.5：10 万用户 + 20 万 pending 评论 `EXPLAIN`，审核队列命中部分索引、分页不超 size |
| 安全 | 覆盖 | 3.4、5.4、9.1、9.3、9.7：权限矩阵、伪造 role/status/user_id/avatar_file_id、改密后旧 token、IDOR 头像文件、日志凭据 |

## Workflow follow-up

- 代码与测试评审通过后运行 `openspec validate add-user-system --strict`，归档并同步 `user-profile`、`comment-moderation`、`user-auth`、`posts`、`comments`、`user-data-access`、`production-baseline` 七个主 spec。
- 归档前确认迭代 2/3 与 `add-file-upload` 已归档，`posts`/`comments` 的 MODIFIED 场景没有丢失，迁移编号为 000007。
- 归档后同步 README 的迭代状态与规格列表。
- 按用户要求提交、推送并开 PR。
