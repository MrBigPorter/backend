# Tasks

> 产品代码由用户编写；本清单按依赖顺序拆分，每项都写明完成判据。实施前 `make migrate-version` 必须为 9。

## 1. 数据库迁移与模型

- [x] 1.1 新增 `migrations/000010_tags.up.sql`：创建 `tags`、`post_tags`、唯一约束、复合主键与 `post_tags(tag_id)` 索引；down 先删索引与 `post_tags` 再删 `tags`。判据：`make migrate-up` 后 `make migrate-version` 为 10，`make migrate-down 1` 回到 9 且可再次 `up`
- [x] 1.2 迁移测试覆盖 up → down 1 → up、复合主键重复插入失败、`ON DELETE CASCADE` 与 down 有损行为。判据：`TestTagsMigrationUpDownUp`、`TestPostTagsCompositePrimaryKey`、`TestPostTagsCascadeOnPostDelete` 通过
- [x] 1.3 新增 `models.Tag`，并给 `models.Post` 增加 `Tags []Tag gorm:"many2many:post_tags;"`。判据：`go build ./...` 通过，模型测试确认关联表名与字段映射
- [x] 1.4 同步 `docs/database.md`：确认 `tags`/`post_tags` 结构、索引与 down 有损说明，演进表第 5 行标记为已实现。判据：文档中的 SQL 与迁移文件逐字一致

## 2. 标签仓库与文章事务写入

- [x] 2.1 新增 `repository/tag.go`：批量 upsert（`INSERT ... ON CONFLICT (name) DO UPDATE ... RETURNING`）、按标签统计已发布文章数。判据：`TestTagUpsertCreatesAndReuses`、`TestTagListCountsOnlyPublished` 通过
- [x] 2.2 在 `PostRepository` 增加 `CreateWithTags`、`UpdateFieldsWithTags` 与 admin 变体：文章、标签、`post_tags` 同一事务；替换时先删后按 `tag_id` 升序插入。判据：`TestCreatePostWithTagsAtomic`、`TestUpdatePostTagsTriState`、`TestUpdatePostWithTagsRollbackOnFailure` 通过
- [x] 2.3 读路径增加 `Preload("Tags")`：`FindByID`、`FindPublishedByID`、`ListPublished`、`ListByAuthor`、`ListHot`。判据：`TestPostReadPreloadsTagsWithoutNPlusOne` 断言每页只增加固定条数的标签查询
- [x] 2.4 `PostListOptions` 增加 `Tag`，`applyFilters` 用 `JOIN post_tags JOIN tags` 精确筛选，count 与列表共用条件。判据：`TestListPostsFilteredByTag`、`TestListPostsTagAndSearchCombined`、`TestListPostsTagTotalMatchesItems` 通过
- [x] 2.5 同步 `docs/architecture.md` 的数据模型与依赖说明，并在 `docs/testing.md` 补充「列表 Preload 避免 N+1」「并发 upsert 同名标签」两条口径。判据：文档评审通过，内容与实现一致

## 3. Service 校验、编排与缓存

- [x] 3.1 实现标签归一化与校验：首尾空白、Unicode 小写、连续空白折叠、1–30 rune、拒绝 NUL/控制字符、去重保序、最多 5 个。判据：`TestNormalizeTagNames` 表驱动覆盖全部边界
- [x] 3.2 文章创建与更新接入标签：创建传 `tags`，更新用 `*[]string` 三态（nil 不改、`[]` 清空、非空替换），service 不直接持有 `*gorm.DB`。判据：`TestCreatePostWithTags`、`TestUpdatePostTagsNilEmptyReplace` 通过
- [x] 3.3 列表与详情接入标签：`tag` 参数校验后传给 repository，服务层返回带 `tags` 的视图。判据：`TestListPostsInvalidTagParam`、`TestGetPostDetailWithTags` 通过
- [x] 3.4 新增标签列表 service：调用 repository 统计结果并保证稳定排序。判据：`TestListTagsOrderByCountThenName`、`TestListTagsEmptyReturnsEmptySlice` 通过
- [x] 3.5 `postSnapshot` 增加 `Tags []string`，缓存写入与命中都包含标签；更新标签后走现有 `invalidatePostCache`。判据：`TestPostDetailCacheIncludesTags`、`TestPostDetailCacheInvalidatedAfterTagUpdate` 通过

## 4. HTTP 接口与 DTO

- [x] 4.1 `createPostRequest`/`updatePostRequest` 增加 `Tags` 字段，`postResponse`/`postSummaryResponse` 增加 `Tags []string`，空集合输出 `[]`。判据：`TestPostDTOIncludesTags`、`TestPostDTOEmptyTagsSerializesAsArray` 通过
- [x] 4.2 文章 handler 接入标签：创建、更新、列表 `?tag=`、详情与热门返回 `tags`，错误码复用 `40000`/`40001`。判据：`TestCreatePostHTTPWithTags`、`TestUpdatePostHTTPTagsTriState`、`TestListPostsHTTPTagFilter` 通过
- [x] 4.3 新增 `handlers/tag.go` 与 `TagHandler` 接口，注册公开 `GET /api/v1/tags`，在 `internal/app/build.go` 装配并复用 public 组限流。判据：`TestGetTagsHTTP`、路由注入测试通过，未登录可访问
- [x] 4.4 更新 `docs/api.md`：文章请求/响应 `tags` 字段、`?tag=` 参数、`GET /api/v1/tags` 章节；更新 README 的迭代能力清单。判据：按文档中的 curl 示例请求，实际响应与文档一致

## 5. 集成与对抗性验证

- [x] 5.1 集成测试覆盖完整链路：创建带标签 → 列表/详情/热门返回 `tags` → `?tag=` 筛选 → 更新替换/清空 → 软删除后计数与筛选变化。判据：`TestTagsEndToEnd` 通过
- [x] 5.2 并发测试：同名标签并发创建只产生一行、并发替换同一文章标签无 500/无部分写入、创建文章与建标签并发保持一致。判据：`TestConcurrentTagUpsertSameName`、`TestConcurrentTagReplace`（≥50 轮）通过
- [x] 5.3 异常故障测试：标签写入失败回滚文章、文章更新失败回滚标签、数据库断连返回 500 且无部分状态。判据：`TestCreatePostTagsRollbackOnFailure`、`TestUpdateTagsRollbackOnPostFailure` 通过
- [x] 5.4 数据量测试：构造 10 万篇文章与 `post_tags`，对 `?tag=` 执行 `EXPLAIN (ANALYZE, BUFFERS)`，确认使用 `idx_post_tags_tag_id` 且响应时间在可接受范围；列表查询条数不随页大小线性增长。判据：`TestTagFilterQueryPlanUsesIndex`（`-tags=perf`）与 `TestListPostsQueryCountBounded` 通过
- [x] 5.5 安全与可见性：草稿/软删除文章不进入标签筛选与计数、响应不含 `tag_id`/`post_id`、非法标签参数不查库、公开接口忽略无效 token。判据：`TestTagFilterExcludesDraftsAndDeleted`、`TestTagResponseNoInternalFields`、`TestTagFilterInvalidParamNoQuery` 通过
- [x] 5.6 运行 smoke 与全量测试，更新 `docs/test-report.md` 的标签章节与统计（数字只来自 `scripts/test-report-stats.sh <log>`），勾选 `docs/requirements.md`、`docs/roadmap.md` 的迭代 5 状态。判据：`make check-report TEST_LOG=<log>` 通过

## 6. 门禁与归档准备

- [x] 6.1 运行 `gofmt`、`go vet ./...`、`make check-matrix ALL=1`、`TEST_DATABASE_URL=postgres://blog:blog@localhost:5433/blog_test?sslmode=disable make check-tests`。判据：全部命令退出码为 0
- [x] 6.2 运行 `openspec validate add-tags --strict` 与 `openspec validate --specs`。判据：均输出 valid，既有 12 个主 spec 不回归

## 集成验收与对抗性反查

### 测试矩阵

| 维度 | 状态 | 验证落点 |
|---|---|---|
| 正例 | 覆盖 | 任务 1.2、2.1–2.4、3.2–3.4、4.1–4.3、5.1 |
| 反例 | 覆盖 | 任务 3.1、3.3、4.2、5.5 |
| 并发 | 覆盖 | 任务 2.2、5.2 |
| 异常故障 | 覆盖 | 任务 2.2、5.3 |
| 生命周期 | 覆盖 | 任务 1.2、2.2、5.1、5.5 |
| 数据量 | 覆盖 | 任务 2.3、5.4 |
| 安全 | 覆盖 | 任务 3.1、4.3、5.5、6.2 |

## Workflow follow-up

- 实现完成并通过评审后，按 `openspec-archive-change` 归档，同步 `tags`、`posts`、`production-baseline` 三个主 spec。
- 归档后重新运行 `openspec validate --specs`，更新 `docs/test-report.md` 最终统计。
