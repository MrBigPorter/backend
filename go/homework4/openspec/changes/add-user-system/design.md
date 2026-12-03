# Design

## Context

动机见 `proposal.md`；行为契约见六份 delta spec。影响本设计的现状：

- 迭代 2 的 `000004_post_lifecycle` 与迭代 3 的 `000005_query_indexes` 只有规划，尚未落地。当前 `posts` 没有 `status`、`view_count`、`deleted_at`，也没有分页/搜索/限流/缓存。本设计以两者完成后的结构为前提，实施时 `make migrate-version` 必须为 5。
- `users` 目前只有 `id`、`username`、`email`、`password`、`token_version` 与时间戳；`models.User` 没有昵称、头像、角色；`middleware.RequireAuth` 只查询 `token_version`；没有 `/admin` 路由组。
- `comments.status` 的数据库默认值已是 `pending`，但 `service/comment.go` 创建时硬编码 `approved`；公开列表只查 `approved`。
- `repository/repository.go` 的 `selectUserPublic` 只选 `id, username`；`UserPublic` 是文章/评论作者投影。
- `migrations/embed.go:33-35` 使用 `MultiStatementEnabled: true`，语句逐条执行、不包显式事务，`CREATE INDEX CONCURRENTLY` 可用。
- 测试按包使用独立 schema；S3 不能在 CI 中成为硬依赖，需要可注入的存储接口与 fake。

## Goals / Non-Goals

**Goals:**

- 用户能维护昵称、头像与密码；改密后所有旧 token 立即失效。
- 角色由数据库权威决定，管理员权限变更无需重新登录；普通用户无法通过 404/403 差异探测审核目标。
- 评论审核是不可逆的 pending → approved/rejected 状态机，终态在并发下不可被改写。
- 头像上传有明确的类型、大小、尺寸与文件名边界，存储故障不影响其他功能。
- 迁移在已有数据的库上可执行、可回退，失败可恢复。

**Non-Goals:**

- 敏感词过滤、自动审核、审核备注/审计流水、举报与申诉。
- 角色管理接口、管理员发布他人草稿、管理员删除评论（本轮只审核）。
- 头像裁剪、压缩、EXIF 清理、CDN、多尺寸。
- 邮箱修改、用户注销、找回密码、邮箱验证。
- 跨实例会话、分布式锁、MQ、多机房一致性。

## Decisions

### 1. 角色以数据库为唯一事实源，JWT 不新增 role

`RequireAuth` 本来就要查询 `token_version`，改为同时 `Select("token_version", "role")`，校验版本后把 `role` 写入上下文。`RequireAdmin` 只读上下文，不自己查库；上下文没有 role 时按非管理员返回 403。

- 备选把 role 放进 JWT：省一次列读取，但降权后旧 token 仍带 admin，必须等 token 过期或再引入版本号，权限边界变复杂。
- 备选只在管理员路由查 role：普通接口与管理员接口的权限来源不一致，容易出现漏判。
- 代价是每次鉴权多读一列；该查询已有主键命中，成本可忽略。
- 首个管理员由运维 SQL `UPDATE users SET role='admin' WHERE username='...'` 设置，不提供 HTTP 授权接口，避免自提权。

### 2. 昵称 NOT NULL，头像同时存 key 与 URL

`nickname` 先加可空列，回填 `username` 后 `SET NOT NULL`；注册时 `Nickname = username`，之后只允许用户自己修改。`avatar_key` 保存对象 key 用于删除旧对象，`avatar_url` 保存对外 URL；两者不要求一致推导，因为生产可能使用 CDN 域名。

- 备选昵称可空：响应需要回退到 username，序列化与查询都要分支，且 `nickname` 的语义变成「可选显示名」，与产品期望不符。
- 备选只存 key、响应时拼 URL：换 bucket/CDN 后历史 URL 会变，且 handler 需要访问存储配置；存 URL 更稳定。
- 备选只存 URL：删除/替换头像时无法可靠定位对象，会产生永久孤儿文件。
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

### 5. 头像存储抽象为 `pkg/storage.Store`

接口只包含 `Put(ctx, key, contentType, reader, size)`、`Delete(ctx, key)`、`PublicURL(key)`。`S3` 实现用 AWS SDK v2，支持自定义 endpoint 与 path-style，兼容 MinIO；`Disabled` 实现返回 `ErrStorageUnavailable`。S3 未配置时头像接口 503，其他功能正常；生产可要求必填。

- 备选本地磁盘：多实例不共享，容器重启丢文件，已确认否决。
- 备选在 handler 直接调 AWS SDK：测试必须打真实 S3，业务层也无法替换，否决。
- 上传校验顺序：`MaxBytesReader` → multipart 解析 → 文件大小 → `DetectContentType`（读前 512 字节）→ `image.DecodeConfig` 尺寸。只允许 JPEG/PNG，拒绝 SVG 与伪装 MIME。
- key 为 `avatars/{userID}/{16 字节随机 hex}.{jpg|png}`，不使用原始文件名，避免路径穿越与覆盖。
- 上传新对象成功后更新数据库；数据库失败则 best-effort 删除新对象。旧对象删除失败只 warn，孤儿文件由 runbook 的清理任务处理。
- 并发上传可能产生孤儿对象（两个请求都读到旧 key，最后只有一个成为当前头像），但不会出现数据库指向不存在对象的常规路径；清理任务按 key 前缀与数据库引用对账。

### 6. 管理员管理文章用显式 repository 方法

`PostService.Update/Delete` 增加 `isAdmin` 参数；handler 从上下文读取 role。repository 增加 `UpdateFieldsAsAdmin`/`DeleteAsAdmin`，WHERE 只带 `id`（软删由 `deleted_at` 条件保证），不复用带 `user_id` 的方法，也不用 `userID=0` 之类的哨兵值。

- 备选把 userID 设为可空：调用方容易把「未传」误当成 admin，权限语义模糊。
- 管理员可改删任意未软删除文章，包括他人草稿；仍遵守 404（不存在/已删）规则。管理员不获得发布他人草稿的权限，发布仍属作者动作。
- 普通用户的 403/404 语义保持迭代 2：已发布非作者 403，草稿非作者 404，避免泄露草稿存在。
- 管理员更新/删除 MUST 复用迭代 3 的写后失效逻辑：成功更新或删除后删除该文章的公开详情与负缓存 key；handler 只决定 `isAdmin`，缓存失效仍留在 service 层。

### 7. 迁移 000006：资料列、角色约束、两个索引

```sql
ALTER TABLE users ADD COLUMN IF NOT EXISTS nickname varchar(50);
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_key text;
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
- `comments_status_check` 已允许三种状态，本迁移不改状态约束。
- 列使用 `IF NOT EXISTS`、回填幂等、约束用 DO 块判存在，失败可直接重跑；`CREATE INDEX CONCURRENTLY` 中断会留下 `indisvalid=false`，恢复步骤为 `DROP INDEX CONCURRENTLY` → `migrate force 5` → 重新 `up`。
- down 顺序：删 pending 索引 → 重建 `idx_users_email` → 删 lower(email) 索引 → 删五列。删列会丢昵称/头像/角色/改密时间，runbook 明示只在测试库或确认可丢时执行。
- 更新 `migrations/migrate_test.go`：版本 5→6、列/默认值/CHECK、回填、两个索引 `indisvalid=true`、up→down→up。

### 8. 响应契约扩展与 BREAKING 管理

- 文章详情类 11 字段：`id`、`title`、`content`、`user_id`、`username`、`nickname`、`avatar_url`、`status`、`view_count`、`created_at`、`updated_at`；列表/搜索/热门摘要 10 字段（去 `content`）。
- 评论 9 字段：`id`、`post_id`、`user_id`、`username`、`nickname`、`avatar_url`、`content`、`status`、`created_at`。
- 用户自助资料 8 字段：`id`、`username`、`email`、`nickname`、`avatar_url`、`role`、`created_at`、`updated_at`。
- 公开作者投影仍不读 email/password/token_version/role/avatar_key；`/users/me` 是唯一允许返回 role 的响应。
- 迭代 3 的文章详情缓存快照 MUST NOT 存 `nickname` 与 `avatar_url`：命中时把迭代 3 已有的 `view_count` 查询扩展为一条 `SELECT p.view_count, u.nickname, u.avatar_url FROM posts p JOIN users u ...` 的实时查询，再与快照合并。这样昵称/头像更新无需扫描该用户所有文章的缓存，也不会返回旧资料；未命中时直接使用数据库实时值。
- BREAKING 用文档标注，并先改测试 helper 的字段集合断言，再改实现；`docs/api.md` 给出旧/新字段对照。

### 9. 错误码与响应

| 场景 | 状态 | code |
|---|---|---|
| 参数/昵称/密码/图片校验失败 | 400 | 40000 |
| 未登录/旧 token | 401 | 40100 |
| 普通用户访问 admin、非作者改删已发布文章 | 403 | 40300 |
| 资源不存在/已软删 | 404 | 40400 |
| 重复审核终态、注册重复 | 409 | 40900 |
| 数据库/存储内部错误 | 500 | 50000 |
| 鉴权数据库或 S3 不可用 | 503 | 50301 |

409/40900 从「预留」转为审核使用；403/40300 增加 admin 场景。错误响应仍走统一出口，含 `request_id`，不泄露 SQL、endpoint 或凭据。

### 10. 配置、装配与归档顺序

新增配置：`S3_ENDPOINT`、`S3_REGION`、`S3_BUCKET`、`S3_ACCESS_KEY`、`S3_SECRET_KEY`、`S3_USE_PATH_STYLE`、`S3_PUBLIC_BASE_URL`、`AVATAR_MAX_BYTES`（默认 524288）。S3 配置不完整时注入 `storage.Disabled`，头像接口 503；`CONFIG_ENV=prod` 可要求 S3 必填。

装配顺序：db → storage（可选）→ repository → service（注入 storage）→ handler → router。关闭顺序沿用迭代 2/3：HTTP Shutdown → 日志 drain → counter Flush → limiter Close → cache Close → sqlDB.Close；storage 无后台 goroutine，不需要 Close。

归档按 2 → 3 → 4。迭代 4 的 MODIFIED 块必须保留主 spec 与迭代 2/3 delta 的全部原场景名；唯一有意替换的是 `comments` 的 `不暴露审核状态`，在上一节说明。归档后重新运行 `openspec validate` 并同步主 spec。

## Risks / Trade-offs

- **BREAKING 响应字段** → 客户端与测试断言失败。文档标 BREAKING，先更新测试 helper 与 smoke，再改实现。
- **每次鉴权多读 role** → 每条受保护请求多一列；主键查询，成本可忽略。降权立即生效是收益。
- **S3 成为外部依赖** → 本地/CI 用 `Disabled`/fake；MinIO compose 提供手测环境；头像接口故障不影响注册登录与文章。
- **头像孤儿对象** → 并发上传或删除失败产生孤儿；只记录 warn，runbook 提供按 `avatars/` 前缀与数据库对账的清理步骤。
- **邮箱小写唯一索引失败** → 历史大小写重复邮箱会让 `CONCURRENTLY` 索引失败并留下 invalid 索引；迁移前检查，runbook 给出去重 SQL。
- **迁移 down 丢资料** → 删列不可逆；runbook 明示备份与适用环境，测试覆盖结构回退。
- **终态不可变** → 误操作审核为 rejected 后无法改回；本轮接受，后续如需纠错应增加独立审计/撤销功能，而不是放开状态机。
- **管理员权限过大** → admin 可改删任意文章；无角色管理接口，首个 admin 由运维 SQL 设置；日志记录操作者。
- **昵称展示风险** → 允许重复、允许中文；校验长度与控制字符，不做敏感词过滤（非目标）。
- **归档场景丢失** → MODIFIED 必须复制完整场景；`openspec validate --strict` 与归档前 diff 双重检查。

## Migration Plan

1. 确认迭代 2/3 已上线，`make migrate-version` 为 5；备份测试库。
2. 检查 `lower(email)` 重复；在空库与有数据的测试库执行 `up`，确认版本 6、两个索引 `indisvalid=true`、回填正确。
3. 部署应用：S3 未配置时头像接口 503，其余功能正常；运维 SQL 设置首个 admin。
4. 回归：注册默认昵称、资料更新、改密后旧 token 401、admin 审核与文章管理、普通用户 403、评论 pending 不公开。
5. 回滚：先 `down 1`，再回滚应用；若索引创建中断，先按 runbook 清理 invalid 索引。down 删列会丢资料，执行前确认。
