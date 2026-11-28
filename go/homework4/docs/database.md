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
     │ deleted_at                      │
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
| role | varchar(20) | NOT NULL DEFAULT 'user' |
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
- `idx_posts_status_created_at (status, created_at DESC)`
- `idx_posts_deleted_at (deleted_at)`
- `idx_posts_title_trgm GIN (title gin_trgm_ops)`（迭代 3）

### comments

| 字段 | 类型 | 约束 |
|---|---|---|
| id | bigserial | PK |
| content | text | NOT NULL |
| user_id | bigint | NOT NULL, FK users(id) |
| post_id | bigint | NOT NULL, FK posts(id), index |
| deleted_at | timestamptz | 软删除 |
| created_at | timestamptz | NOT NULL |

索引：`idx_comments_post_id (post_id)`。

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
| 1 | 基线化；新建 comments + 外键 + 索引 | `000001_baseline`、`000002_comments` |
| 2 | posts 加 status / view_count / deleted_at；建索引；老数据回填 published | `000003_post_lifecycle` |
| 3 | pg_trgm 扩展 + 标题 GIN 索引 | `000004_search_index` |
| 4 | users 加 nickname / avatar_url / role / password_updated_at；回填；lower(email) 唯一索引 | `000005_user_profile` |
| 5 | 新建 tags、post_tags | `000006_tags` |
| 6 | 无结构变更（发布演练） | — |

### 迭代 2 示例

```sql
-- up
ALTER TABLE posts ADD COLUMN status     text   NOT NULL DEFAULT 'draft';
ALTER TABLE posts ADD COLUMN view_count bigint NOT NULL DEFAULT 0;
ALTER TABLE posts ADD COLUMN deleted_at timestamptz;
UPDATE posts SET status='published' WHERE status='draft';   -- 老数据回填
CREATE INDEX idx_posts_status_created_at ON posts (status, created_at DESC);
CREATE INDEX idx_posts_deleted_at        ON posts (deleted_at);
```

down 会删列，属于**有数据丢失的迁移**：生产上一般不回滚，改用"向前修复"。

### 迭代 4 示例

```sql
-- up
ALTER TABLE users ADD COLUMN nickname  varchar(50);
ALTER TABLE users ADD COLUMN avatar_url text;
ALTER TABLE users ADD COLUMN role       varchar(20) NOT NULL DEFAULT 'user';
ALTER TABLE users ADD COLUMN password_updated_at timestamptz;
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
