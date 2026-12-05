# Proposal

## Why

迭代 2 之后，公开列表仍然全量返回：1000 篇文章约 2.2 MB，`limit` 参数不生效；没有标题搜索、没有热门排序；公开接口没有限流；文章详情每次都查库，热点文章给数据库带来重复读压力。`docs/roadmap.md` 把这些问题统一排在迭代 3「规模与查询」。

**硬前置**：本变更依赖迭代 2 的 `000004_post_lifecycle`（`posts.status`、`view_count`、`deleted_at`）。迭代 2 代码尚未实施、迁移版本仍为 3，因此本变更只产出规划文档；实施必须等迭代 2 归档、`make migrate-version` 为 4 之后开始。

## What Changes

- 文章与评论列表改为 offset 分页：`page`/`size`，默认 1/10，上限 100，越界归一化；返回 `items/page/size/total/total_pages/has_next`。
- **BREAKING**：列表、搜索、热门的 `data` 由裸数组改为分页信封，且列表项不再包含 `content`（八字段）；详情仍为九字段。
- 新增标题搜索：`GET /api/v1/posts?q=`，`pg_trgm` + `ILIKE`，只搜标题，`%`/`_`/`\` 按字面量转义。
- 新增热门文章：`GET /api/v1/posts/hot?limit=`，按 `view_count DESC, id DESC` 取 Top N，只含已发布未删除文章。
- 评论列表支持 `page`/`size`，与文章共用分页信封。
- 新增 Redis 文章详情缓存：cache-aside、60s TTL + 抖动、负缓存、写后删除、Redis 故障降级直查 DB。
- 新增进程内布隆过滤器（练习项、单实例）：详情访问前预判已发布 ID，降低随机 ID 穿透；启动全量载入，发布或以 `published` 创建后加入，加载失败降级为不过滤。
- 新增公开接口与登录/注册的按 IP 限流：`x/time/rate` 令牌桶，超限 429 / `code=42900` + `Retry-After`。
- 新增迁移 `000005_query_indexes`：`pg_trgm` 扩展、标题 GIN 索引、热门索引、评论分页复合索引，均用 `CREATE INDEX CONCURRENTLY`。
- 依赖新增 `github.com/redis/go-redis/v9` 与 `golang.org/x/time/rate`；`docker-compose.yml` 增加 Redis 服务。

## Capabilities

### New Capabilities

（无）

### Modified Capabilities

- `posts`: 新增分页与列表摘要、标题搜索、热门文章；修改公开读取参数与响应契约（列表八字段、详情九字段）。
- `comments`: 评论公开列表增加 `page`/`size` 与分页信封。
- `production-baseline`: 新增查询索引与并发迁移、文章详情缓存、公开详情存在性过滤、公开接口限流；修改统一错误出口，增加 429/42900 与 `Retry-After`。

## Impact

- API：`GET /posts`、`GET /posts/:id/comments` 响应结构 **BREAKING**；新增 `GET /posts/hot`；`GET /posts?q=` 生效。
- 数据库：新增迁移 `000005_query_indexes`；需要 `pg_trgm` 扩展权限；大表建索引使用 `CONCURRENTLY`，依赖迁移 runner 的多语句拆分模式。
- 代码：`repository/post.go`、`repository/comment.go`、`service/post.go`、`service/comment.go`、`handlers/post.go`、`handlers/comment.go`、`handlers/*_dto.go`、`router/router.go`、`main.go`、`config/config.go`、`docker-compose.yml`；新增 `pkg/pagination`、`pkg/cache`、`pkg/bloom`、`middleware/ratelimit.go`、`handlers/page_dto.go`，`repository` 增加 `ListPublishedIDs`。
- 测试：现有列表测试与 smoke 的裸数组断言需改为分页信封；新增分页、搜索、缓存、限流与 10 万数据 EXPLAIN 用例。
- 依赖：`go-redis/v9`、`x/time/rate`、`bits-and-blooms/bloom/v3`；本地与 CI 需要 Redis（缓存测试可注入 fake，不强依赖容器）。
- 前置：迭代 2 的迁移 000004 与生命周期代码必须先落地。
