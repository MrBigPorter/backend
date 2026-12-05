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
│ role          │                 │ 1:N
└──────┬────────┘                 │ 1:N
       │ 1:N                      │
       ▼                          ▼
     ┌────────────────────────────────┐
     │           comments              │
     │ id / content                    │
     │ user_id FK / post_id FK idx     │
     │ status / deleted_at / updated_at│
     └────────────────────────────────┘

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
| nickname | varchar(50) | 可空 |
| avatar_url | text | 可空 |
| avatar_key | text | 可空，S3 对象键（JSON 不序列化） |
| role | varchar(20) | NOT NULL DEFAULT 'user'，CHECK 只允许 user/admin |
| password_updated_at | timestamptz | 可空 |
| created_at / updated_at | timestamptz | NOT NULL |

索引：`users_email_lower_uidx UNIQUE (lower(email))`。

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

## 三、Schema 演进

| 迭代 | 变更 | 迁移文件 |
|---|---|---|
| 0 | AutoMigrate 建 users、posts | 无（技术债） |
| 0（登录） | users 加 `token_version`；迭代 1 并入基线 | 无（AutoMigrate） |
| 1 | 基线化（golang-migrate 库方式：`cmd/migrate` + Makefile）；新建 comments + 外键 + 索引；posts 补列表排序索引 | `000001_baseline`、`000002_comments`、`000003_posts_created_at_id` |
| 2 | posts 加 status / view_count / deleted_at；建索引；老数据回填 published | `000004_post_lifecycle` |
| 3 | pg_trgm 扩展 + 标题 GIN、热门、评论分页三个部分索引 | `000005_query_indexes` |
| 4 | users 加 nickname / avatar_url / avatar_key / role / password_updated_at；回填；role CHECK；lower(email) 唯一索引 | `000006_user_profile` |
| 5 | 新建 tags、post_tags | `000007_tags` |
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

### 迭代 4 示例

```sql
-- up
ALTER TABLE users ADD COLUMN nickname   varchar(50);
ALTER TABLE users ADD COLUMN avatar_url text;
ALTER TABLE users ADD COLUMN avatar_key text;
ALTER TABLE users ADD COLUMN role       varchar(20) NOT NULL DEFAULT 'user';
ALTER TABLE users ADD COLUMN password_updated_at timestamptz;
ALTER TABLE users ADD CONSTRAINT users_role_check
  CHECK (role IN ('user', 'admin'));
UPDATE users SET nickname = username WHERE nickname IS NULL;   -- 回填
-- 先查重再建索引
CREATE UNIQUE INDEX users_email_lower_uidx ON users (lower(email));
DROP INDEX IF EXISTS idx_users_email;
```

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
