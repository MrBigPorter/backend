# Design

## Context

动机见 `proposal.md`；行为契约见七份 delta spec。影响本设计的现状：

- 迭代 2 的 `000004_post_lifecycle`、迭代 3 的 `000005_query_indexes` 与 `add-file-upload` 的文件表迁移必须先落地。文件迁移已提供 `files`、`video_transcodes`、`outbox` 与 `files.attached_at`；本设计以版本 6 为前提，实施时 `make migrate-version` 必须为 6。
- `users` 目前只有 `id`、`username`、`email`、`password`、`token_version` 与时间戳；`models.User` 没有昵称、头像、角色；`middleware.RequireAuth` 只查询 `token_version`；没有 `/admin` 路由组。
- `comments.status` 的数据库默认值已是 `pending`，但 `service/comment.go` 创建时硬编码 `approved`；公开列表只查 `approved`。
- `repository/repository.go` 的 `selectUserPublic` 只选 `id, username`；`UserPublic` 是文章/评论作者投影。
- 头像字节、校验、公开桶、`files` 记录与删除保护由 `add-file-upload` 提供；本 change 只消费 `avatar_file_id`，不新增存储抽象。
- `migrations/embed.go:33-35` 使用 `MultiStatementEnabled: true`，语句逐条执行、不包显式事务，`CREATE INDEX CONCURRENTLY` 可用。

## Goals / Non-Goals

**Goals:**

- 用户能维护昵称、绑定/解绑头像与修改密码；改密后所有旧 token 立即失效。
- 角色由数据库权威决定，管理员权限变更无需重新登录；普通用户无法通过 404/403 差异探测审核目标。
- 评论审核是不可逆的 pending → approved/rejected 状态机，终态在并发下不可被改写。
- 头像绑定与文件 `attached_at` 在同一事务，删除保护不留竞态窗口。
- 迁移在已有数据的库上可执行、可回退，失败可恢复。

**Non-Goals:**

- 头像上传、multipart、服务端压缩/裁剪、对象存储配置；这些属于 `add-file-upload`。
- 敏感词过滤、自动审核、审核备注/审计流水、举报与申诉。
- 角色管理接口、管理员发布他人草稿、管理员删除评论（本轮只审核）。
- 邮箱修改、用户注销、找回密码、邮箱验证。
- 跨实例会话、分布式锁、MQ、多机房一致性。

## Decisions

### 1. 角色以数据库为唯一事实源，JWT 不新增 role

`RequireAuth` 本来就要查询 `token_version`，改为同时 `Select("token_version", "role")`，校验版本后把 `role` 写入上下文。`RequireAdmin` 只读上下文，不自己查库；上下文没有 role 时按非管理员返回 403。

- 备选把 role 放进 JWT：省一次列读取，但降权后旧 token 仍带 admin，必须等 token 过期或再引入版本号，权限边界变复杂。
- 备选只在管理员路由查 role：普通接口与管理员接口的权限来源不一致，容易出现漏判。
- 代价是每次鉴权多读一列；该查询已有主键命中，成本可忽略。
- 首个管理员由运维 SQL `UPDATE users SET role='admin' WHERE username='...'` 设置，不提供 HTTP 授权接口，避免自提权。

### 2. 昵称 NOT NULL，头像存 `avatar_file_id` + `avatar_url`

`nickname` 先加可空列，回填 `username` 后 `SET NOT NULL`；注册时 `Nickname = username`，之后只允许用户自己修改。`avatar_file_id` 指向 `files(id)`，是绑定与删除保护的权威字段；`avatar_url` 保存对外 URL，作为公开投影与响应的读优化。

- 备选昵称可空：响应需要回退到 username，序列化与查询都要分支，且 `nickname` 的语义变成「可选显示名」，与产品期望不符。
- 备选只存 `avatar_url`：删除/替换头像时无法可靠定位 `files` 行，也无法写 `attached_at`。
- 备选只存 `avatar_file_id`、响应时拼 URL：换公开域名后历史 URL 会变，且文章/评论投影需要访问存储配置；存 URL 更稳定。
- 昵称不唯一；重复昵称是产品允许的展示行为，不作为账号标识。

### 3. 改密用条件更新 + token_version 自增

流程：按 user_id 只读 `password` 哈希 → bcrypt 比对旧密码 → 生成新哈希 → 一条 `UPDATE users SET password=?, token_version=token_version+1, password_updated_at=now() WHERE id=? AND password=? RETURNING token_version`。`RowsAffected=0` 视为旧密码错误。

- 条件 `password=?` 解决并发：两个请求都读到旧哈希时，只有一个能匹配并写入；另一个影响 0 行，返回 400。
- 改密成功后不签发新 token，当前 token 也因版本失效；这是已确认的行为，避免「改完密码仍保持登录」。
- 备选先查再 `Save`：并发下会互相覆盖，且整行写回容易丢字段，否决。
- 密码哈希只在登录与改密两个路径读取；鉴权只读 `token_version`/`role`。

### 4. 评论审核：pending 队列 + 条件 UPDATE 终态

新评论一律 `pending`；公开列表仍只查 `approved`。审核接口 `PATCH /admin/comments/:id/status` 只接受 `approved`/`rejected`，用 `WHERE id=? AND status='pending' AND deleted_at IS NULL` 更新；影响 0 行时重读：不存在/已删 → 404，其他状态 → 409。

- 备选用 `SELECT ... FOR UPDATE` 再更新：需要显式事务与行锁，条件 UPDATE 一条语句即可达到同样的并发语义。
- 备选允许 approved → rejected：终态可反复改写，审核记录失去意义，且并发下难以判断哪次生效；本轮规定终态不可变。
- 备选审核时写审计表：需要新表与新查询，本轮留待有合规需求时做；日志记录操作者 user_id 与目标 id，不记录评论正文。
- 评论响应增加 `status`，让作者看到自己的 pending；公开列表的 status 恒为 approved。原主 spec 的 `不暴露审核状态` 场景在本 delta 中被有意重新定义为「不暴露他人的 pending/rejected」，这是唯一被替换的旧场景，其余场景全部保留。
- 队列只列 pending、未软删除且文章未软删除的评论；排序 `created_at ASC, id ASC`，分页复用迭代 3 的六字段信封与 `pkg/pagination`。

### 5. 头像绑定消费 `files`，不再实现上传

绑定入口是 `PUT /api/v1/users/me` 的 `avatar_file_id`：

1. 按 `id + user_id` 读文件，要求 `purpose=avatar`、`status=ready`、`deleted_at IS NULL`；不满足按 404 或 400/40001 返回。
2. 同一事务：写 `users.avatar_file_id`、`users.avatar_url`；把新文件 `files.attached_at=now()`；把旧文件的 `attached_at` 置 NULL。
3. 事务提交后 best-effort 删除旧头像文件记录与对象；失败只 warn，由 `add-file-upload` 的 runbook 与生命周期兜底。

- **为什么用事务**：如果先写 `users` 再写 `attached_at`，中间窗口内删除接口可能把刚绑定的文件删掉；反过来先写 `attached_at` 再写 `users`，绑定失败又会留下「使用中但无人引用」的文件。
- **为什么 `attached_at` 仍保留**：`add-file-upload` 的删除接口在本 change 之前只认 `attached_at`；即使本 change 落地后，它仍是单表可判的「使用中」标记，避免删除判定依赖 `users` 表。
- **解绑**：`DELETE /users/me/avatar` 在同一事务清空 `users.avatar_file_id`、`avatar_url` 与 `files.attached_at`，提交后 best-effort 删除文件记录与对象；无头像幂等 200。
- 备选在 handler 直接操作 `files` 表：业务规则散落，事务边界难保证，否决。
- 头像上传校验、2 MiB 上限、公开桶与 `avatars/{userID}/{fileID}` key 全部由 `add-file-upload` 负责，本 change 不重复。

### 6. 管理员管理文章用显式 repository 方法

`PostService.Update/Delete` 增加 `isAdmin` 参数；handler 从上下文读取 role。repository 增加 `UpdateFieldsAsAdmin`/`DeleteAsAdmin`，WHERE 只带 `id`（软删由 `deleted_at` 条件保证），不复用带 `user_id` 的方法，也不用 `userID=0` 之类的哨兵值。

- 备选把 userID 设为可空：调用方容易把「未传」误当成 admin，权限语义模糊。
- 管理员可改删任意未软删除文章，包括他人草稿；仍遵守 404（不存在/已删）规则。管理员不获得发布他人草稿的权限，发布仍属作者动作。
- 普通用户的 403/404 语义保持迭代 2：已发布非作者 403，草稿非作者 404，避免泄露草稿存在。
- 管理员更新/删除 MUST 复用迭代 3 的写后失效逻辑：成功更新或删除后删除该文章的公开详情与负缓存 key；handler 只决定 `isAdmin`，缓存失效仍留在 service 层。

### 7. 迁移 000007：资料列、头像外键、角色约束、两个索引

```sql
ALTER TABLE users ADD COLUMN IF NOT EXISTS nickname varchar(50);
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_file_id bigint
  REFERENCES files(id) ON DELETE SET NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_url text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS role varchar(20);
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_updated_at timestamptz;

UPDATE users SET nickname = username WHERE nickname IS NULL;
UPDATE users SET role = 'user' WHERE role IS NULL;

ALTER TABLE users ALTER COLUMN nickname SET NOT NULL;
ALTER TABLE users ALTER COLUMN role SET DEFAULT 'user';
ALTER TABLE users ALTER COLUMN role SET NOT NULL;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conname = 'users_role_check'
      AND conrelid = 'users'::regclass
  ) THEN
    ALTER TABLE users ADD CONSTRAINT users_role_check
      CHECK (role IN ('user', 'admin'));
  END IF;
END $$;

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS users_email_lower_uidx
  ON users (lower(email));
DROP INDEX IF EXISTS idx_users_email;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comments_pending_created_at_id
  ON comments (created_at ASC, id ASC)
  WHERE status = 'pending' AND deleted_at IS NULL;
```

- 迁移前先查 `lower(email)` 重复；有重复则停止，按 runbook 去重后再执行。`idx_users_email` 是普通唯一索引（`000001_baseline.up.sql:15`），不是约束，可以 `DROP INDEX` 后用表达式唯一索引替代；`idx_users_username` 保留。
- `avatar_file_id` 外键要求文件表迁移已执行；`ON DELETE SET NULL` 保证文件被物理删除时用户不阻塞，但正常删除走逻辑 `deleted`，绑定保护由 `attached_at` 负责。
- `comments_status_check` 已允许三种状态，本迁移不改状态约束。
- 列使用 `IF NOT EXISTS`、回填幂等、约束用 DO 块判存在，失败可直接重跑；`CREATE INDEX CONCURRENTLY` 中断会留下 `indisvalid=false`，恢复步骤为 `DROP INDEX CONCURRENTLY` → `migrate force 6` → 重新 `up`。
- down 顺序：删 pending 索引 → 重建 `idx_users_email` → 删 lower(email) 索引 → 删五列（`avatar_file_id` 随列删除，外键自动消失）。删列会丢昵称/头像/角色/改密时间，runbook 明示只在测试库或确认可丢时执行。
- 更新 `migrations/migrate_test.go`：版本 6→7、列/默认值/CHECK/外键、回填、两个索引 `indisvalid=true`、up→down→up。

### 8. 响应契约扩展与 BREAKING 管理

- 文章详情类 11 字段：`id`、`title`、`content`、`user_id`、`username`、`nickname`、`avatar_url`、`status`、`view_count`、`created_at`、`updated_at`；列表/搜索/热门摘要 10 字段（去 `content`）。
- 评论 9 字段：`id`、`post_id`、`user_id`、`username`、`nickname`、`avatar_url`、`content`、`status`、`created_at`。
- 用户自助资料 8 字段：`id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at`。
- 公开作者投影仍不读 email/password/token_version/role/avatar_file_id；`/users/me` 是唯一允许返回 role 的响应。
- 迭代 3 的文章详情缓存快照 MUST NOT 存 `nickname` 与 `avatar_url`：命中时把迭代 3 已有的 `view_count` 查询扩展为一条 `SELECT p.view_count, u.nickname, u.avatar_url FROM posts p JOIN users u ...` 的实时查询，再与快照合并。这样昵称/头像更新无需扫描该用户所有文章的缓存，也不会返回旧资料；未命中时直接使用数据库实时值。
- BREAKING 用文档标注，并先改测试 helper 的字段集合断言，再改实现；`docs/api.md` 给出旧/新字段对照。

### 9. 错误码与响应

| 场景 | 状态 | code |
|---|---|---|
| 参数/昵称/密码校验失败、绑定非 ready 文件 | 400 | 40000/40001 |
| 未登录/旧 token | 401 | 40100 |
| 普通用户访问 admin、非作者改删已发布文章 | 403 | 40300 |
| 资源不存在/已软删/绑定他人文件 | 404 | 40400 |
| 重复审核终态、注册重复、删除已绑定文件 | 409 | 40900 |
| 数据库内部错误 | 500 | 50000 |
| 鉴权数据库或文件存储不可用 | 503 | 50301 |

409/40900 从「预留」转为审核与文件绑定使用；403/40300 增加 admin 场景。错误响应仍走统一出口，含 `request_id`，不泄露 SQL、endpoint 或凭据。

### 10. 配置、装配与归档顺序

本 change 不新增存储配置；头像相关配置（R2、TTL、2 MiB 上限、公开桶域名）由 `add-file-upload` 提供。本 change 新增的用户配置只有资料与审核相关常量（昵称长度、分页默认值），不引入新的必填环境变量。

装配顺序：db → file repository/service（来自 `add-file-upload`）→ user repository → user service（注入 file repository）→ handler → router。关闭顺序沿用迭代 2/3：HTTP Shutdown → 日志 drain → counter Flush → limiter Close → cache Close → sqlDB.Close。

归档按 2 → 3 → 3.5（`add-file-upload`）→ 4。迭代 4 的 MODIFIED 块必须保留主 spec 与迭代 2/3 delta 的全部原场景名；唯一有意替换的是 `comments` 的 `不暴露审核状态`，在上一节说明。归档后重新运行 `openspec validate` 并同步主 spec。

## Risks / Trade-offs

- **BREAKING 响应字段** → 客户端与测试断言失败。文档标 BREAKING，先更新测试 helper 与 smoke，再改实现。
- **每次鉴权多读 role** → 每条受保护请求多一列；主键查询，成本可忽略。降权立即生效是收益。
- **头像绑定依赖 `add-file-upload`** → 文件服务不可用时绑定返回 503；注册、登录、文章、评论不受影响。本 change 不重复实现上传。
- **绑定与删除竞态** → 绑定事务写 `users` 与 `files.attached_at`；删除接口检查 `attached_at`，中间不出现可删窗口。旧头像对象删除失败只留下孤儿，由桶生命周期兜底。
- **文件被物理删除时外键 SET NULL** → `users.avatar_file_id` 变空但 `avatar_url` 可能残留；正常路径走逻辑删除，物理删除只在运维清理时发生，runbook 要求同时清 `avatar_url`。
- **邮箱小写唯一索引失败** → 历史大小写重复邮箱会让 `CONCURRENTLY` 索引失败并留下 invalid 索引；迁移前检查，runbook 给出去重 SQL。
- **迁移 down 丢资料** → 删列不可逆；runbook 明示备份与适用环境，测试覆盖结构回退。
- **终态不可变** → 误操作审核为 rejected 后无法改回；本轮接受，后续如需纠错应增加独立审计/撤销功能，而不是放开状态机。
- **管理员权限过大** → admin 可改删任意文章；无角色管理接口，首个 admin 由运维 SQL 设置；日志记录操作者。
- **昵称展示风险** → 允许重复、允许中文；校验长度与控制字符，不做敏感词过滤（非目标）。
- **归档场景丢失** → MODIFIED 必须复制完整场景；`openspec validate --strict` 与归档前 diff 双重检查。

## Migration Plan

1. 确认迭代 2/3 与 `add-file-upload` 已上线，`make migrate-version` 为 6；备份测试库。
2. 检查 `lower(email)` 重复；在空库与有数据的测试库执行 `up`，确认版本 7、两个索引 `indisvalid=true`、`avatar_file_id` 外键存在、回填正确。
3. 部署应用：先确认 `files` 表与文件服务可用；运维 SQL 设置首个 admin。
4. 回归：注册默认昵称、资料更新、头像绑定/解绑、删除已绑定文件 409、改密后旧 token 401、admin 审核与文章管理、普通用户 403、评论 pending 不公开。
5. 回滚：先 `down 1`，再回滚应用；若索引创建中断，先按 runbook 清理 invalid 索引。down 删列会丢资料，执行前确认。
