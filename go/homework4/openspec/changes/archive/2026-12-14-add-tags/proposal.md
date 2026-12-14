# Proposal

## Why

文章目前只能靠标题搜索和发布时间浏览，无法按主题归类和聚合。读者想连续看「Go」「并发」这类同主题文章时没有入口，作者也无法给自己的文章做主题标记。迭代 5 引入标签系统，补齐「按主题发现文章」这一基础能力。

同时这是练习 GORM many2many 的迭代：标签与文章是多对多关系，需要关联表、复合主键与唯一约束，正好覆盖 `docs/roadmap.md` 为迭代 5 指定的学习目标。

## What Changes

- 新增 `tags` 与 `post_tags` 两张表：`tags.name` 唯一，`post_tags(post_id, tag_id)` 复合主键，两个外键均 `ON DELETE CASCADE`，并为 `post_tags.tag_id` 建索引。
- 新增迁移 `000010_tags`；down 先删 `post_tags` 再删 `tags`，属有损回退。
- 创建与更新文章可选传 `tags: ["go", "并发"]`：服务端归一化后按名字自动新建或复用标签，调用方无需预建标签。
- 更新语义：`tags` 缺失或 `null` 表示不改；`[]` 表示清空；非空数组表示整体替换。每篇最多 5 个标签。
- `GET /api/v1/posts` 新增 `tag` 查询参数，按标签精确筛选，可与 `q`、分页组合；筛选后的 `total` 使用同一条件。
- 新增公开只读接口 `GET /api/v1/tags`，返回标签名与已发布文章数，供筛选入口使用。
- 文章详情、列表摘要、搜索与热门的响应增加 `tags` 字段；空集合返回 `[]` 而不是 `null`。
- 标签随文章创建与更新在同一事务内写入；文章软删除后其标签不再计入公开文章数，关联行随物理删除级联清理。

## Capabilities

### New Capabilities

- `tags`: 标签的创建与复用、命名归一化、每篇数量上限、标签列表、按标签筛选、标签与文章的响应契约、生命周期与事务一致性。

### Modified Capabilities

- `posts`: 文章创建/局部更新接受标签；文章分页列表、热门、公开读取与响应契约增加 `tags` 与 `tag` 筛选；文章输入校验增加标签规则。
- `production-baseline`: 新增迁移 `000010_tags`（up/down、外键、复合主键、索引）；文章详情缓存的快照包含标签，写后失效仍覆盖标签变更。

## Impact

- 代码：`models`、`repository/post.go`、新增 `repository/tag.go`、`service/post.go`、新增 `service/tag.go`、`handlers/post.go`、`handlers/post_dto.go`、新增 `handlers/tag.go`、`router/router.go`、`internal/app/build.go`。
- 数据库：迁移 `000010_tags`；硬前置是版本 9（`000009_email_verification`）已落地，实施第一步 `make migrate-version` 必须为 9。
- 接口：`POST/PUT /api/v1/posts` 请求体与响应增加 `tags`；`GET /api/v1/posts?tag=`；新增 `GET /api/v1/tags`。
- 依赖：复用现有 `pkg/pagination`、`pkg/response`、详情缓存与错误码体系；不新增外部服务、不新增错误码。
- 文档：`docs/api.md`、`database.md`、`architecture.md`、`testing.md`、`requirements.md`、`roadmap.md`、README、`test-report.md`。
- 非目标：多标签 AND/OR 筛选、标签云与分页、标签重命名/合并/删除接口、无文章标签的自动清理、标签审核或同义词、全文检索。
