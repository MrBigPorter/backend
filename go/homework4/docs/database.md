# 数据库设计

数据库：PostgreSQL 18。开发环境由 Docker Compose 提供，宿主机端口 `5433`。

## 一、ER 图

```
┌──────────────┐  1:N   ┌──────────────────┐
│    users      │───────►│      posts        │
│ id            │        │ id                │
│ username  UQ  │        │ title / content   │
│ password bcrypt│       │ user_id    FK idx │
│ email     UQ* │        │ status / view_count│
│ token_version │        │ deleted_at        │
│ nickname      │        └────────┬─────────┘
│ avatar_file_id│                 │ 1:N
│ role          │                 │ 1:N
└──────┬────────┘                 │
       │ 1:N                      ▼
       │                 ┌────────────────────────────────┐
       ├────────────────►│           comments              │
       │                 │ id / content                    │
       │                 │ user_id FK / post_id FK idx     │
       │                 │ status / deleted_at / updated_at│
       │                 └────────────────────────────────┘
       │ 1:N
       ▼
  ┌──────────────────────┐      1:1      ┌──────────────────────┐
  │        files          │──────────────►│   video_transcodes    │
  │ id / user_id FK       │               │ file_id FK UNIQUE     │
  │ purpose / status      │               │ status / attempts     │
  │ incoming/final key    │               └──────────────────────┘
  │ size / attached_at    │
  └──────────────────────┘

  users.avatar_file_id ──FK──► files(id) ON DELETE SET NULL

  outbox：通用事务性发件箱（topic / partition_key / payload / published_at）
  notification_deliveries ──FK──► users(id) ON DELETE CASCADE（每用户 N 条邮件投递）
  email_verification_tokens ──FK──► users(id) ON DELETE CASCADE（每用户最多一条未使用 token）
  posts N:M tags  ──►  post_tags (post_id, tag_id)
```

`UQ*`：最终通过 `lower(email)` 唯一索引保证大小写不敏感唯一。

## 二、最终表结构

### users

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigserial | PK |
| username | varchar(50) | NOT NULL, UNIQUE |
| password | varchar(60) | NOT NULL（bcrypt） |
| email | varchar(255) | NOT NULL |
| token_version | bigint | NOT NULL DEFAULT 0（单端登录版本） |
| nickname | varchar(50) | NOT NULL（000007 回填后收紧） |
| avatar_url | text | 可空，公开头像 URL |
| avatar_file_id | bigint | 可空，FK files(id) ON DELETE SET NULL |
| role | varchar(20) | NOT NULL DEFAULT 'user'，CHECK 只允许 user/admin |
| password_updated_at | timestamptz | 可空 |
| email_verified_at | timestamptz | 可空；000009 把存量用户回填为 now()，空值表示邮箱未验证 |
| created_at / updated_at | timestamptz | NOT NULL |

索引：`users_email_lower_uidx UNIQUE (lower(email))`、`idx_users_username UNIQUE (username)`。

`avatar_file_id` 是头像绑定的权威字段，`avatar_url` 是公开投影的读优化；绑定/解绑时在同一事务更新 `files.attached_at`。文件被物理删除时外键置空，正常路径只逻辑删除。

`token_version` 是单端登录的版本号：每次**成功**登录原子 +1 并写入 JWT 的 `ver` claim；鉴权时与库中当前值比对，旧 token 立即失效。数据库不存 token 本身。失败登录不改变该值；迭代 4 改密码成功后也必须 +1。

### posts

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigserial | PK |
| title | varchar(200) | NOT NULL |
| content | text | NOT NULL |
| user_id | bigint | NOT NULL, FK users(id), index |
| status | text | NOT NULL DEFAULT 'draft'（draft/published） |
| view_count | bigint | NOT NULL DEFAULT 0 |
| deleted_at | timestamptz | 软删除，index |
| created_at / updated_at | timestamptz | NOT NULL |

索引：
- `idx_posts_user_id (user_id)`
- `idx_posts_created_at_id (created_at DESC, id DESC)`（列表排序）
- `idx_posts_status_created_at (status, created_at DESC)`
- `idx_posts_deleted_at (deleted_at)`
- `idx_posts_title_trgm GIN (title gin_trgm_ops) WHERE status='published' AND deleted_at IS NULL`（迭代 3，标题搜索）
- `idx_posts_hot (view_count DESC, id DESC) WHERE status='published' AND deleted_at IS NULL`（迭代 3，热门）

### comments

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigserial | PK |
| content | text | NOT NULL；trim 后 1–1000 字符（CHECK `char_length`） |
| user_id | bigint | NOT NULL, FK users(id) |
| post_id | bigint | NOT NULL, FK posts(id) ON DELETE CASCADE |
| status | varchar(20) | NOT NULL DEFAULT 'pending'；CHECK 只能是 pending/approved/rejected |
| deleted_at | timestamptz | 软删除，index |
| created_at / updated_at | timestamptz | NOT NULL DEFAULT now() |

索引：
- `idx_comments_post_id (post_id)`
- `idx_comments_user_id (user_id)`
- `idx_comments_status (status)`
- `idx_comments_deleted_at (deleted_at)`
- `idx_comments_post_status_created_id (post_id, status, created_at ASC, id ASC) WHERE deleted_at IS NULL`（迭代 3，评论分页）

阶段 1 没有审核流程：service 创建时直接写 `approved`，公开列表只返回 `approved AND deleted_at IS NULL`。数据库默认值仍是 `pending`，为后续人工审核保留安全默认。`post_id` 使用 `ON DELETE CASCADE`，因为迭代 2 之前文章仍是硬删除；文章的 `DELETE` 不能因存在评论而失败。

### files（迭代 3.5 / 000006）

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigint identity | PK |
| user_id | bigint | NOT NULL, FK users(id) ON DELETE CASCADE |
| purpose | varchar(20) | NOT NULL，CHECK avatar/attachment |
| status | varchar(20) | NOT NULL DEFAULT 'pending'，CHECK pending/ready/rejected/deleted |
| incoming_key | text | NOT NULL, UNIQUE，暂存对象 key |
| final_bucket | varchar(63) | NOT NULL |
| final_key | text | NOT NULL, UNIQUE |
| original_name | varchar(255) | NOT NULL，仅展示 |
| content_type | varchar(127) | NOT NULL |
| size_bytes | bigint | NOT NULL > 0，complete 后用实际值覆盖 |
| width / height | integer | 可空，仅图片 |
| etag / error_code | text / varchar(40) | 可空 |
| expires_at | timestamptz | 可空，仅 pending 有意义 |
| attached_at | timestamptz | 可空，「使用中」标记 |
| completed_at | timestamptz | 可空 |
| created_at / updated_at | timestamptz | NOT NULL DEFAULT now() |
| deleted_at | timestamptz | 逻辑删除 |

索引：`idx_files_user_status_created (user_id, status, created_at DESC, id DESC)`、`idx_files_user_purpose_status`、`idx_files_pending_expires WHERE status='pending'`、`idx_files_attached WHERE attached_at IS NOT NULL`。

状态机只有 `pending → ready | rejected`，删除进入 `deleted`，没有 `processing`。`attached_at` 由迭代 4 的头像绑定写入，删除接口据此拒删；`incoming_key <> final_key` 是 CHECK 约束，防止直接把暂存 key 定稿。

### video_transcodes（迭代 3.5 / 000006）

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigint identity | PK |
| file_id | bigint | NOT NULL, UNIQUE, FK files(id) ON DELETE CASCADE |
| status | varchar(20) | NOT NULL DEFAULT 'queued'，CHECK queued/processing/ready/failed |
| attempts / max_attempts | integer | NOT NULL DEFAULT 0 / 3，`0 ≤ attempts ≤ max_attempts` |
| next_run_at | timestamptz | NOT NULL DEFAULT now()，退避后到期 |
| locked_at / worker_id | timestamptz / text | 可空，processing 时写入 |
| hls_prefix / playlist_key | text | 可空 |
| duration_ms / width / height / output_bytes | bigint/integer | 可空 |
| error_code | varchar(40) | 可空 |

索引：`idx_video_transcodes_status_updated (status, updated_at)`、`idx_video_transcodes_locked WHERE status='processing'`。

`file_id` 唯一保证同一文件只有一行任务；表是任务状态与结果，不是队列。worker 用条件 UPDATE `WHERE status='queued' AND attempts < max_attempts AND next_run_at <= now()` 领取。

### outbox（迭代 3.5 / 000006）

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigint identity | PK |
| topic | text | NOT NULL |
| partition_key | text | NOT NULL，如 file_id / user_id |
| payload | jsonb | NOT NULL，只放业务键 |
| available_at | timestamptz | NOT NULL DEFAULT now() |
| published_at | timestamptz | 可空，relay 发布成功后写入 |
| attempts | integer | NOT NULL DEFAULT 0 |
| last_error | text | 可空 |
| created_at | timestamptz | NOT NULL DEFAULT now() |

索引：`idx_outbox_pending (available_at, id) WHERE published_at IS NULL`。

通用事务性发件箱：业务事务只写 outbox，relay 用 `FOR UPDATE SKIP LOCKED` 批量发布 Kafka；转码、迭代 4.5 邮件、后续领域事件共用，按 `topic` 分流。发布后最多重复、不丢消息，消费端按业务键幂等。

### notification_deliveries（迭代 4.5a / 000008）

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigserial | PK，即 Kafka 消息里的 `delivery_id` |
| event_id | text | NOT NULL, UNIQUE（去重键） |
| event_type | varchar(40) | NOT NULL（不设 CHECK，4.5b 会新增事件类型） |
| user_id | bigint | NOT NULL, FK users(id) ON DELETE CASCADE |
| recipient_email | varchar(255) | NOT NULL，事件发生时的邮箱快照 |
| template_data | jsonb | NOT NULL DEFAULT `'{}'`，只放渲染所需的最小字段 |
| status | varchar(20) | NOT NULL DEFAULT `pending`，CHECK 四个值 |
| attempts | integer | NOT NULL DEFAULT 0，领取时 +1 |
| max_attempts | integer | NOT NULL DEFAULT 4（首次 + 三次重试） |
| next_run_at | timestamptz | NOT NULL DEFAULT now()，下次可领取时间 |
| locked_at | timestamptz | 可空，领取时间 |
| worker_id | text | 可空，领取者 |
| last_error | text | 可空，最近失败原因 |
| sent_at | timestamptz | 可空，发送成功时间 |
| created_at | timestamptz | NOT NULL DEFAULT now() |
| updated_at | timestamptz | NOT NULL DEFAULT now() |

索引：

- `notification_deliveries_event_id_key UNIQUE (event_id)`：同事件重复登记直接 `ON CONFLICT DO NOTHING`。
- `idx_notification_deliveries_claim (next_run_at, id) WHERE status='pending'`：worker 领取。
- `idx_notification_deliveries_stale (locked_at) WHERE status='processing'`：崩溃回收。
- `idx_notification_deliveries_user (user_id, created_at DESC, id DESC)`：按用户排查。

状态机：`pending → processing → sent | failed`。`event_type` 当前为 `register_verify` / `login_alert` / `password_changed` / `comment_moderation`（迭代 4.5b 起注册事件由 `register_welcome` 切换为 `register_verify`）。`event_id` 约定见迭代 4.5a 的 `design.md`。

**down 有损**：`000008` 的 down 直接 `DROP TABLE notification_deliveries`，所有待发与历史投递记录丢失；用户、文章、评论不受影响。

### email_verification_tokens（迭代 4.5b / 000009）

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigserial | PK |
| user_id | bigint | NOT NULL, FK users(id) ON DELETE CASCADE |
| token_hash | char(64) | NOT NULL, UNIQUE（SHA-256 十六进制） |
| expires_at | timestamptz | NOT NULL，签发 + 24h |
| used_at | timestamptz | 可空，非空表示已使用 |
| created_at | timestamptz | NOT NULL DEFAULT now()，同时用于重发冷却 |

索引：

- `email_verification_tokens_token_hash_key UNIQUE (token_hash)`：按哈希定位 token，同时防止重复。
- `email_verification_tokens_user_unused_uidx UNIQUE (user_id) WHERE used_at IS NULL`：每用户最多一条未使用 token；生成新 token 时先 `UPDATE ... SET used_at=now()`，并发插入由该索引仲裁。
- `email_verification_tokens_expires_at_idx (expires_at)`：供后续清理任务使用。
- `email_verification_tokens_user_created_idx (user_id, created_at DESC)`：重发冷却取最近一条 token 的签发时间；没有它 10 万行时冷却查询会全表扫描。

明文 token 只出现在邮件链接里，数据库只存 SHA-256 哈希。验证接口用条件 UPDATE `WHERE token_hash=? AND used_at IS NULL AND expires_at > now()` 消费 token，并在同一事务内写 `users.email_verified_at`；重复、过期或未知哈希都返回同一种 400。

**down 有损**：`000009` 的 down 先删 token 表、再删 `users.email_verified_at`，验证状态与所有未使用 token 丢失；回滚后用户回到「未验证」语义，需要重新发信（存量用户升级前均已回填为已验证）。

### 迭代 1 基线说明

`000001_baseline` 镜像的是**当前 AutoMigrate 实际建出的表**，不是上文的最终态：

- `users`/`posts` 的 `created_at`、`updated_at` 为**可空**时间列；`docs` 最终态写的 `NOT NULL` 留到后续迁移收紧
- `users` 唯一性由 `idx_users_username`、`idx_users_email` 唯一索引保证；`posts.user_id` 索引为 `idx_posts_user_id`，外键为 `fk_posts_user`
- 列表查询按 `created_at DESC, id DESC` 排序，迭代 1 由 `000003_posts_created_at_id` 补上 `idx_posts_created_at_id (created_at DESC, id DESC)`；`created_at` 仍可空不影响建索引
- up 使用 `IF NOT EXISTS`，已有开发库可原地接管；迁移前后需用 `\d` 或 `information_schema` 核对，防止漂移被掩盖

### tags / post_tags

```sql
CREATE TABLE tags (
  id   bigserial PRIMARY KEY,
  name varchar(30) NOT NULL UNIQUE
);

CREATE TABLE post_tags (
  post_id bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  tag_id  bigint NOT NULL REFERENCES tags(id)  ON DELETE CASCADE,
  PRIMARY KEY (post_id, tag_id)
);
CREATE INDEX idx_post_tags_tag_id ON post_tags (tag_id);
```

以上结构已由迭代 5 的 `000010_tags` 落地（2026-12-14，change `add-tags`，开发库已到版本 10）：`up` 只新增两张表与索引，不改既有表；`down` 先 `DROP TABLE post_tags`（索引随表删除）再 `DROP TABLE tags`，属有损回退——标签与文章标签关联全部丢失，`posts` 数据保留，执行前需备份。模型侧由 `models.Tag` 与 `Post.Tags []Tag gorm:"many2many:post_tags;"` 映射。

## 三、Schema 演进

| 迭代 | 变更 | 迁移文件 |
|---|---|---|
| 0 | AutoMigrate 建 users、posts | 无（技术债） |
| 0（登录） | users 加 `token_version`；迭代 1 并入基线 | 无（AutoMigrate） |
| 1 | 基线化（golang-migrate 库方式：`cmd/migrate` + Makefile）；新建 comments + 外键 + 索引；posts 补列表排序索引 | `000001_baseline`、`000002_comments`、`000003_posts_created_at_id` |
| 2 | posts 加 status / view_count / deleted_at；建索引；老数据回填 published | `000004_post_lifecycle` |
| 3 | pg_trgm 扩展 + 标题 GIN、热门、评论分页三个部分索引 | `000005_query_indexes` |
| 3.5 | 新建 files、video_transcodes、outbox 三表与索引；对象存储不随迁移删除 | `000006_files` |
| 4 | users 加 nickname / avatar_url / avatar_file_id / role / password_updated_at；回填；role CHECK；lower(email) 唯一索引；评论待审索引 | `000007_user_profile` |
| 4.5a | 新建 notification_deliveries（事件唯一键、claim/locked/user 索引） | `000008_notification_deliveries` |
| 4.5b | users 加 email_verified_at（存量回填 now()）；新建 email_verification_tokens 与未使用 token 部分唯一索引 | `000009_email_verification` |
| 5 | 新建 tags、post_tags（已实现） | `000010_tags` |
| 6 | 无结构变更（发布演练） | — |

### 迭代 2：文章生命周期（000004）

up 与 `migrations/000004_post_lifecycle.up.sql` 逐行一致：

```sql
-- 1. 先加列：status 可空、不设默认值；另外两列可直接带默认值
ALTER TABLE posts ADD COLUMN IF NOT EXISTS status text;
ALTER TABLE posts ADD COLUMN IF NOT EXISTS view_count bigint NOT NULL DEFAULT 0;
ALTER TABLE posts ADD COLUMN IF NOT EXISTS deleted_at timestamptz;

-- 2. 回填存量：迁移前写入的文章都视为已发布
UPDATE posts SET status = 'published' WHERE status IS NULL;

-- 3. 之后的 INSERT 默认 draft，再收紧 NOT NULL
ALTER TABLE posts ALTER COLUMN status SET DEFAULT 'draft';
ALTER TABLE posts ALTER COLUMN status SET NOT NULL;

-- 4. 状态枚举
ALTER TABLE posts ADD CONSTRAINT posts_status_check
  CHECK (status IN ('draft','published'));

-- 5. 三个部分索引：软删行不进公开查询索引
CREATE INDEX IF NOT EXISTS idx_posts_status_created_at_id
  ON posts (status, created_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_posts_user_id_created_at_id
  ON posts (user_id, created_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_posts_deleted_at
  ON posts (deleted_at) WHERE deleted_at IS NOT NULL;
```

**顺序陷阱**：不要写成一步 `ADD COLUMN status text NOT NULL DEFAULT 'draft'`。PostgreSQL 会把存量行也填成 `draft`，随后再 `UPDATE ... WHERE status='draft'` 会把新旧文章全部改成 `published`。正确顺序是：

1. 加**可空、无默认值**的列；
2. `UPDATE` 明确回填存量行；
3. `SET DEFAULT`（只影响未来 `INSERT`，不改已有行）；
4. `SET NOT NULL`（校验全表，前面漏回填会在这里失败，而不是静默写坏数据）。

大表上 `UPDATE` 与 `SET NOT NULL` 都会长时间持锁并全表扫描，生产要按 [runbook.md](runbook.md) 低峰或分批执行。

down 与 `migrations/000004_post_lifecycle.down.sql` 一致，属于**有损迁移**：

```sql
-- 先把软删除的文章物理删除；这一步不可恢复
DELETE FROM posts WHERE deleted_at IS NOT NULL;

DROP INDEX IF EXISTS idx_posts_status_created_at_id;
DROP INDEX IF EXISTS idx_posts_user_id_created_at_id;
DROP INDEX IF EXISTS idx_posts_deleted_at;

ALTER TABLE posts DROP CONSTRAINT IF EXISTS posts_status_check;

ALTER TABLE posts DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE posts DROP COLUMN IF EXISTS view_count;
ALTER TABLE posts DROP COLUMN IF EXISTS status;
```

down 会同时丢掉 `status`、`view_count` 和软删除标记，软删行也不能恢复。生产上一般不回滚，改用「向前修复」（新写一个迁移）。

### 迭代 3：查询索引（000005）

up 与 `migrations/000005_query_indexes.up.sql` 逐行一致：

```sql
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;

CREATE INDEX CONCURRENTLY idx_posts_title_trgm
  ON posts USING gin (title public.gin_trgm_ops)
  WHERE status = 'published' AND deleted_at IS NULL;

CREATE INDEX CONCURRENTLY idx_posts_hot
  ON posts (view_count DESC, id DESC)
  WHERE status = 'published' AND deleted_at IS NULL;

CREATE INDEX CONCURRENTLY idx_comments_post_status_created_id
  ON comments (post_id, status, created_at ASC, id ASC)
  WHERE deleted_at IS NULL;
```

**`pg_trgm` 与 schema**：扩展把字符串切成连续 3 字符的 trigram，GIN 索引记录「片段 → 行」，所以 `title ILIKE '%关键词%'` 也能先走索引；普通 B-tree 遇到前导 `%` 只能全表扫描。opclass 写成 `public.gin_trgm_ops`，是因为扩展装进 `public`——扩展装到其他 schema 时必须改为对应 schema 的限定名。`CREATE EXTENSION` 需要超级用户或该扩展被标记为 trusted；托管数据库通常预装，若已存在则 `IF NOT EXISTS` 直接跳过。

**三个部分索引的 `WHERE`**：`WHERE` 决定「哪些行进索引」，不是建索引的前提条件；建索引时扫全表、只抄符合条件的行，之后由写入自动维护。查询必须带上同样的条件，优化器才敢用；条件对上也不保证一定用，仍会比较成本。

- `idx_posts_title_trgm`：只收已发布且未删除的文章，草稿和软删文章不进目录。
- `idx_posts_hot`：目录内部按 `view_count DESC, id DESC` 排好，`ORDER BY ... LIMIT` 可顺序读前 N 条，不需要额外排序；没有 `LIMIT` 时优化器可能仍选全表扫描。
- `idx_comments_post_status_created_id`：等值过滤列在前（`post_id`、`status`），排序列在后（`created_at`、`id`）。`status` 必须是索引列而不是放进 `WHERE`，因为查询要在 `pending/approved/rejected` 中选一个；`deleted_at IS NULL` 对所有查询固定，放进 `WHERE` 收窄目录即可。

**`CONCURRENTLY` 不能进事务**：`CREATE INDEX CONCURRENTLY` 不能在事务块内执行，否则报错。`migrations/embed.go` 已开启 `MultiStatementEnabled`，一个文件里的多条语句逐条执行、不包事务；否则整份迁移会被驱动放进事务而直接失败。代价是迁移不再原子：中途失败时，前面已建好的索引会留下，失败的索引会以 `indisvalid=false` 残留，恢复步骤见 [runbook.md](runbook.md) 3.2。

down 与 `migrations/000005_query_indexes.down.sql` 逐行一致：

```sql
DROP INDEX IF EXISTS idx_posts_title_trgm;
DROP INDEX IF EXISTS idx_posts_hot;
DROP INDEX IF EXISTS idx_comments_post_status_created_id;
```

down 只删三个索引，**保留 `pg_trgm` 扩展**：可能有其他查询依赖它，且删除扩展需要更高权限。注意 down 用的是普通 `DROP INDEX`（会短暂持 `ACCESS EXCLUSIVE` 锁）；大表上手工清理坏索引时应使用 `DROP INDEX CONCURRENTLY`。

### 迭代 3.5：文件上传（000006）

up 建三张表；完整 DDL 见 `openspec/changes/archive/2026-12-08-add-file-upload/design.md` 与 `migrations/000006_files.up.sql`。要点：

```sql
CREATE TABLE files (...);              -- 统一暂存 + 定稿、状态机、attached_at
CREATE TABLE video_transcodes (...);  -- file_id UNIQUE，任务状态
CREATE TABLE outbox (...);            -- 事务性发件箱
```

down 顺序先 `outbox`、`video_transcodes`，再 `files`。**对象存储不随迁移删除**：R2 中的 `incoming/`、`files/`、`avatars/`、`hls/` 对象由桶生命周期规则与 runbook 清理，down 后应用回滚到版本 5，上传接口消失。

- `files` 不加 `processing`：完成、删除都由单条条件 UPDATE 抢占，避免多状态竞争。
- `video_transcodes.file_id` 唯一：complete 幂等只建一行。
- `outbox` 是通用表，后续 `add-notification-pipeline` 复用，不新开表。

### 迭代 4 示例（000007）

```sql
-- up
ALTER TABLE users ADD COLUMN IF NOT EXISTS nickname varchar(50);
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_file_id bigint
  REFERENCES files(id) ON DELETE SET NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_url text;
ALTER TABLE users ADD COLUMN IF NOT EXISTS role varchar(20);
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_updated_at timestamptz;

UPDATE users SET nickname = username WHERE nickname IS NULL;   -- 回填
UPDATE users SET role = 'user' WHERE role IS NULL;

ALTER TABLE users ALTER COLUMN nickname SET NOT NULL;
ALTER TABLE users ALTER COLUMN role SET DEFAULT 'user';
ALTER TABLE users ALTER COLUMN role SET NOT NULL;

-- 先删再加，迁移中断后重跑不会报 already exists
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check
  CHECK (role IN ('user', 'admin'));

-- 先查 lower(email) 重复再建
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS users_email_lower_uidx
  ON users (lower(email));
DROP INDEX IF EXISTS idx_users_email;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comments_pending_created_at_id
  ON comments (created_at, id)
  WHERE status = 'pending' AND deleted_at IS NULL;
```

**不能用 `DO $$ ... $$` 守卫约束**：`MultiStatementEnabled` 的拆分器按 `;` 朴素切割，会把 PL/pgSQL 块从内部分号切断。需要可重跑时用 `DROP CONSTRAINT IF EXISTS` + `ADD CONSTRAINT` 两条语句。

`avatar_file_id` 依赖 `000006` 的 `files` 表，因此 `add-file-upload` 必须先上线。down 依次删待审索引、重建 `idx_users_email`、删 lower(email) 索引、删五列；删列会丢昵称/头像/角色。若库里已有仅大小写不同的重复邮箱，down 重建 `idx_users_email` 会失败，先按 [runbook.md](runbook.md) 3.3 去重。

### 迭代 4.5a：通知投递（000008）

```sql
-- up
CREATE TABLE notification_deliveries (
  id              bigserial PRIMARY KEY,
  event_id        text NOT NULL UNIQUE,
  event_type      varchar(40) NOT NULL,
  user_id         bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  recipient_email varchar(255) NOT NULL,
  template_data   jsonb NOT NULL DEFAULT '{}',
  status          varchar(20) NOT NULL DEFAULT 'pending',
  attempts        integer NOT NULL DEFAULT 0,
  max_attempts    integer NOT NULL DEFAULT 4,
  next_run_at     timestamptz NOT NULL DEFAULT now(),
  locked_at       timestamptz,
  worker_id       text,
  last_error      text,
  sent_at         timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT notification_deliveries_status_check
    CHECK (status IN ('pending', 'processing', 'sent', 'failed'))
);

CREATE INDEX idx_notification_deliveries_claim
  ON notification_deliveries (next_run_at, id) WHERE status = 'pending';
CREATE INDEX idx_notification_deliveries_stale
  ON notification_deliveries (locked_at) WHERE status = 'processing';
CREATE INDEX idx_notification_deliveries_user
  ON notification_deliveries (user_id, created_at DESC, id DESC);
```

- 只新建一张表，**不改** `users`/`posts`/`comments`/`outbox`，旧代码可在版本 8 上继续运行。
- `event_type` 不设 CHECK：事件类型随迭代演进（4.5b 已把 `register_welcome` 换成 `register_verify`），加枚举会逼出额外迁移。
- down 先删三个索引再删表；投递记录全部丢失，属于有损回退。

## 四、迁移规范

1. 文件名：`<6位版本号>_<动词>_<对象>.up.sql` / `.down.sql`，团队用时间戳避免冲突
2. 每个 up 必须有对应 down；删列/删表的 down 要注明数据丢失
3. 迁移必须向后兼容：先迁移、后发布代码；旧代码能在新 schema 上运行
4. 数据迁移与结构迁移尽量分开；脚本可重复执行（幂等）
5. 大表 UPDATE 分批；大表建索引用 `CREATE INDEX CONCURRENTLY`（注意不能在事务内）
6. 失败进入 dirty 状态：定位失败语句，`migrate force <version>` 恢复后再修
7. 生产回滚优先"向前修复"（新写一个迁移），而不是 down
8. 改动已有表（如给 `users` 加列）前先备份，并验证备份可读；具体命令与恢复演练见 [runbook.md](runbook.md) 3.1

本地命令统一走 Makefile（内部调用 `go run ./cmd/migrate`，SQL 通过 `//go:embed` 打包）：

```bash
make migrate-up        # 升到最新版本
make migrate-version   # 查看当前版本与 dirty 状态
make migrate-down      # 回退一个版本（只允许对测试库）
make migrate-force V=1 # dirty 状态下强制标记版本
```

测试库验证 up/down/up 时用环境变量覆盖 DSN，对 `TEST_DATABASE_URL` 执行 `DATABASE_URL="$TEST_DATABASE_URL" go run ./cmd/migrate down 1`，再 `up`。

## 五、迁移演练清单

| # | 问题 | 迭代 | 正确做法 |
|---|---|---|---|
| 1 | AutoMigrate 无法版本化/回滚 | 1 | 转 golang-migrate，先打基线 |
| 2 | 加 NOT NULL 列不带默认值失败 | 2 | 带 DEFAULT，或 nullable→回填→设 NOT NULL |
| 3 | 老数据缺新字段 | 2/4 | 同次迁移 UPDATE 回填；大表分批 |
| 4 | down 删列丢数据 | 2 | 生产只 up；回滚用向前修复 |
| 5 | 大表建索引锁表 | 3 | `CREATE INDEX CONCURRENTLY` |
| 6 | 唯一索引遇重复数据 | 4 | 先查重/去重 |
| 7 | 重命名列导致旧代码崩 | 4 | 四步：加新列→双写→回填→切读→删旧列 |
| 8 | 旧 token/旧客户端缺新字段 | 4 | 中间件兜底默认值 |
| 9 | 迁移失败 dirty | 2–6 | `migrate force` 恢复 |
| 10 | 代码先发、迁移后跑 | 6 | 先迁移（兼容旧代码）再发代码 |
| 11 | 多人迁移版本号冲突 | 5 | 时间戳命名 + 合并前检查 |
| 12 | 数据/结构迁移耦合 | 2 | 拆分、幂等 |
