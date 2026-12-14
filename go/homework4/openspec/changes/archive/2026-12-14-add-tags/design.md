# Design

## Context

- 现有文章链路是 handler → service → repository；写接口为 `POST /api/v1/posts`、`PUT /api/v1/posts/:id`，公开列表 `GET /api/v1/posts` 复用 `pkg/pagination` 六字段信封，详情有进程外缓存（`postSnapshot` + `invalidatePostCache`）。
- `models.Post` 目前没有关联表；`repository/post.go` 的 `PostRepository` 接口按方法暴露能力，事务逻辑留在 repository 内。
- 表结构在 `docs/database.md` 已占位，迁移版本当前为 9（`000009_email_verification`），本 change 顺延为 `000010_tags`。
- 约束：产品代码由用户编写；文档与规格使用简体中文；不新增错误码；公开接口沿用现有 IP 限流。

## Goals / Non-Goals

**Goals:**

- 标签与文章多对多，按名字自动创建/复用，写入与文章写入同事务。
- 单标签精确筛选，与 `q`、分页、可见性规则组合。
- 文章详情、列表、搜索、热门稳定返回 `tags`，缓存命中与写后失效都覆盖标签。
- 迁移可重复升降级，down 的有损行为明确。

**Non-Goals:**

- 多标签 AND/OR、标签云、分页标签列表。
- 标签重命名、合并、删除接口与无文章标签清理。
- 标签权限模型（标签是公开归类数据，无所有者）。
- 全文检索或标签与搜索的相关性排序。

## Decisions

### 1. 两张表 + 复合主键，不把标签存成文章上的数组列

`tags(id, name UNIQUE)` 与 `post_tags(post_id, tag_id)`，`post_tags` 复合主键防重复，两个外键 `ON DELETE CASCADE`，另建 `idx_post_tags_tag_id`。

- 备选：`posts.tags text[]` + GIN 索引。写入更简单，但违背本迭代练 many2many 的目标，标签重命名/统计也难做。
- 备选：标签表上直接存 `post_id` 外键（一对多）。无法复用标签，排除。

### 2. 标签按名字 upsert，用一条 `INSERT ... ON CONFLICT DO UPDATE ... RETURNING`

归一化后批量 upsert：

```sql
INSERT INTO tags (name) VALUES (?), (?)
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING id, name;
```

- 备选：先 `SELECT` 再 `INSERT` 缺失项。并发下两个请求同时建同名标签会撞唯一约束，需要重试或吞错误；`ON CONFLICT` 一条语句解决，且 `DO UPDATE` 保证已存在行也出现在 `RETURNING` 中。
- 单篇最多 5 个标签，批量语句最多 5 行，不拆批。
- 规范化在同一事务前完成；同一请求内先去重，避免 `ON CONFLICT` 同语句内重复键。

### 3. 事务边界放在 PostRepository

新增 `CreateWithTags`、`UpdateFieldsWithTags`（含 admin 变体）：repository 开事务，写文章、upsert 标签、替换 `post_tags` 全在同一事务；service 只做校验与编排，不持 `*gorm.DB`。

- 备选：service 持 `*gorm.DB` 开事务。会让 service 依赖 GORM，破坏现有分层。
- 备选：GORM `Association("Tags").Replace(...)`。内部按「查→删→插」执行，难控制 SQL 与并发顺序，且测试不易断言实际语句；显式 SQL 更可控。

### 4. 更新语义用三态指针

请求 DTO 用 `Tags *[]string`（JSON `null`/缺失 → `nil`；`[]` → 指向空切片；非空 → 指向数组）：

- `nil`：不修改标签；
- 空切片：删除该文章全部 `post_tags`；
- 非空：整体替换。

替换顺序固定为：`DELETE FROM post_tags WHERE post_id = ?` → 按 `tag_id` 升序批量 `INSERT`。固定顺序降低并发替换同一文章时的死锁概率；两个并发更新为 last-write-wins，与现有「不同字段不互相覆盖」不冲突（它们写的是同一字段）。

### 5. 读路径用 Preload，列表避免 N+1

`models.Post` 增加 `Tags []Tag gorm:"many2many:post_tags;"`；`FindByID`、`FindPublishedByID`、`ListPublished`、`ListByAuthor`、`ListHot` 统一 `Preload("Tags")`。GORM 对一页文章只发一条 `IN (...)` 查询。

- 备选：先查文章再单独批量查 `post_tags` + `tags` 手动拼装。可行但重复 GORM 已提供的能力；Preload 的 SQL 在测试中可直接断言条数。
- 标签名在 DTO 层按名称升序排序，保证缓存与直查输出一致。

### 6. 筛选用 JOIN，count 与列表共用同一条件

`PostListOptions` 增加 `Tag string`；`applyFilters` 在非空时加：

```sql
JOIN post_tags pt ON pt.post_id = posts.id
JOIN tags t ON t.id = pt.tag_id
WHERE t.name = ?
```

复合主键保证每篇文章对同一标签最多一行，不会重复计数。`Count` 与 `Find` 都走同一个 `applyFilters` 闭包，`total` 与 `items` 天然一致。

- 备选：`WHERE posts.id IN (SELECT post_id FROM post_tags JOIN tags ...)`。语义相同，但 JOIN 更容易让规划器选择 `idx_post_tags_tag_id`，10 万级数据下更稳。

### 7. 标签列表单独查询，只统计公开文章

`GET /api/v1/tags`：

```sql
SELECT t.name, count(p.id) AS post_count
FROM tags t
LEFT JOIN post_tags pt ON pt.tag_id = t.id
LEFT JOIN posts p ON p.id = pt.post_id
  AND p.status = 'published' AND p.deleted_at IS NULL
GROUP BY t.id, t.name
ORDER BY post_count DESC, t.name ASC;
```

- 用 `LEFT JOIN` 让 `post_count=0` 的标签也出现；排序稳定。
- 不分页：标签总量是可控的受控词表；若后续膨胀再单独开 change 加分页。
- 备选：`count(*) FILTER (...)` 子查询。可读性差，且同样需要扫 `post_tags`。

### 8. 缓存快照包含标签名

`postSnapshot` 增加 `Tags []string`，详情缓存命中时直接填充；`newPostSnapshot` 从预加载结果取名字并排序。Update/Delete/Publish 已调用 `invalidatePostCache`，标签变更走同一失效路径，不新增缓存键或失效逻辑。

- 备选：缓存只存文章主体，标签每次直查。会多一次数据库往返，且缓存命中与直查的字段集合不一致，排除。

### 9. 校验与错误码复用

- 归一化：`strings.TrimSpace` → `strings.ToLower`（Unicode）→ 连续空白折叠；按 rune 计 1–30；拒绝 NUL 与控制字符；去重保序。
- 非法标签名 → 400/`40000`；超过 5 个 → 400/`40001`；`tag` 查询参数非法 → 400/`40000`。
- 不新增错误码，客户端可按现有码表处理。

### 10. 迁移 000010

up 建 `tags`、`post_tags`、唯一约束、复合主键与 `post_tags(tag_id)` 索引；down 先删索引、`post_tags`，再删 `tags`。不修改既有表，因此可在有数据的库上直接执行，不阻塞写入。

## Risks / Trade-offs

- [软删除文章保留 `post_tags` 行] → 公开计数与筛选都带 `status='published' AND deleted_at IS NULL`，残留行不影响正确性；物理删除时外键级联清理。
- [标签表只增不删] → 接受受控词表膨胀；标签列表接口不分页的风险由「标签数量受每篇 5 个与人工输入约束」缓解，真膨胀时再开 change。
- [并发替换同一文章标签为 last-write-wins] → 与单字段更新语义一致；固定 `tag_id` 排序插入降低死锁概率，测试覆盖并发替换无 500、无部分写入。
- [批量 upsert 同语句内重复键] → 归一化阶段先去重；测试覆盖 `["Go","go"]`。
- [Preload 增加列表查询次数] → 每页固定多一条 `IN` 查询，不随条数增长；数据量测试断言查询条数不随页大小线性增长。
- [缓存与数据库标签短暂不一致] → 写成功后立即失效，与现有标题/内容更新同一路径；测试覆盖「更新标签后详情立即可见」。
- [down 迁移有损] → `000010` down 删除标签数据；runbook 注明先备份 `tags`/`post_tags` 再回退。

## Migration Plan

1. 确认 `make migrate-version` 为 9；不满足则先完成 `000009` 的前置迭代。
2. 部署新二进制前执行 `make migrate-up` 到 10；迁移只新增表，可与旧版本应用共存（旧版本不读写新表）。
3. 应用发布后验证：创建带标签文章、`?tag=` 筛选、`GET /tags`、详情缓存命中与写后失效。
4. 回滚：先回滚应用，再执行 `make migrate-down 1`；回退会丢失全部标签与关联数据，恢复需重新打标签。

## Open Questions

无。多标签筛选、标签治理与标签分页均为明确的非目标，留待独立 change。
