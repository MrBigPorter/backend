# Tasks

## 1. 前置检查与迁移 000005

- [x] 1.1 实施前检查：`make migrate-version` 必须为 4，`posts` 必须已有 `status`、`view_count`、`deleted_at`，迭代 2 的发布/软删代码已合入。验证：命令输出为 4，`\d posts` 显示三列；任一条件不满足则停止本变更，不继续后续任务。
- [x] 1.2 新增 `migrations/000005_query_indexes.up.sql`：`CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public`，以及标题 GIN、热门、评论三个 `CREATE INDEX CONCURRENTLY` 部分索引，opclass 写 `public.gin_trgm_ops`。验证：空库 `make migrate-up` 成功，`\d posts`、`\d comments` 显示三个索引；`SELECT indisvalid FROM pg_index WHERE indexrelid='idx_posts_title_trgm'::regclass` 为 true。
- [x] 1.3 新增 `migrations/000005_query_indexes.down.sql`：用 `DROP INDEX IF EXISTS` 删除三个索引，不删除 `pg_trgm` 扩展。验证：`down 1` 后三个索引消失、扩展仍在、版本回到 4，数据行数不变。
- [x] 1.4 更新 `migrations/migrate_test.go`：断言版本 4→5、三个索引存在且 `indisvalid=true`、down 后索引消失而扩展保留、up→down→up 结构一致。验证：`go test ./migrations` 通过。
- [x] 1.5 10 万行迁移验证：在独立测试库生成 10 万篇已发布文章与 20 万条评论后执行 `up`。验证：迁移成功、三个索引 `indisvalid=true`，记录迁移耗时；记录 `CREATE INDEX CONCURRENTLY` 期间并发写入不阻塞的观察结果。实测（`blog_mig005`，100000 文章 + 200000 评论）：迁移 0.76s，三索引 valid（3.0 MB / 3.1 MB / 11 MB），并发写入探针 300 次全部成功、无 FAIL。
- [x] 1.6 更新 `docs/database.md`：000005 的 up/down、部分索引过滤条件、`CONCURRENTLY` 不能进事务、`pg_trgm` 权限与 schema 要求。验证：文档 SQL 与迁移文件逐行一致（脚本比对 up/down 语句归一化后完全一致）。
- [x] 1.7 更新 `docs/runbook.md`：索引创建中途失败留下 `indisvalid=false` 时的恢复步骤（`DROP INDEX CONCURRENTLY` → `migrate force 4` → 重新 `up`）。验证：在测试库用 `pg_cancel_backend` 中断一次 `CREATE INDEX CONCURRENTLY`，按文档恢复成功。实测（`blog_mig005`）：单独索引用 `pg_cancel_backend` 中断得到 `indisvalid=f`；迁移用 100ms 语句超时注入失败，得到 `5|dirty=true` + 坏索引，按 runbook 3.2 恢复为 `5|dirty=false` 且三索引 valid、数据行数不变。

## 2. 分页基础设施

- [x] 2.1 新增 `pkg/pagination`：`Params{Page,Size,Offset,Limit}`、`Normalize(page,size)`、`Page[T]{Items,Total,Page,Size}`。验证：表驱动单测覆盖默认 1/10、`page=0`、`page>1000000`、`size=0`、`size>100`，以及 `total_pages`/`has_next` 计算。
- [x] 2.2 `pkg/pagination` 的解析函数拒绝非整数与 64 位溢出。验证：`page=abc`、`size=1.5`、`size=99999999999999999999` 均返回错误；合法值返回归一化结果。
- [x] 2.3 新增 `handlers/page_dto.go`：六字段 `pageResponse[T]`、`parsePage`、空切片保证 `[]` 的构造函数。验证：单测断言 JSON 字段集合恰好为 `items,page,size,total,total_pages,has_next`，`total=0` 时 `total_pages=0`、`has_next=false`。（`TestNewPageResponseJSON` 两个用例 PASS，空结果 `items` 为 `[]`。）
- [x] 2.4 handler 的非法分页参数统一映射 400/40000。验证：handler 测试断言 `page=abc`、`size=1.5` 返回 400 且 repository 未被调用。（`TestPublicListInvalidParamsWithoutDB`：先关闭连接池，`page=abc`、`size=1.5`、超长 `q` 仍返回 400/40000，证明未查库。）
- [x] 2.5 更新 `docs/api.md` 的分页参数与信封说明，参数名统一为 `page`/`size`。验证：`grep -rn "page_size" docs/` 无结果；示例 JSON 与 DTO 字段一致（六个字段与 `pageResponse` tag 一一对应）。

## 3. 文章列表与标题搜索

- [x] 3.1 `repository/post.go` 新增 `ListPublished(ctx, opts{Query,Limit,Offset}) ([]Post, int64, error)`：同一过滤条件执行 count 与分页，`Preload("User", selectUserPublic)` 只取公开用户字段。验证：集成测试插入 draft/published/软删数据，只返回 published；断言 `total` 与过滤条件一致。（`TestPostRepositoryListPublished` / `Paged` / `Search` 全 PASS，覆盖分页窗口、越界、total 过滤、搜索字面量与注入。）
- [x] 3.2 实现标题搜索：Go 侧转义 `\`、`%`、`_` 后再包 `%...%`，SQL 用 `title ILIKE ? ESCAPE '\'` 参数化查询，只搜标题。验证：单测断言转义结果；集成测试中 `100%`、`a_b`、`\` 均按字面量匹配，SQL 注入串不扩大结果集。（`TestEscapeLikePattern` 7/7 PASS；集成字面量匹配随 3.1 接线验证。）
- [x] 3.3 搜索词校验：trim 后为空不过滤；1–200 rune 可搜索；超过 200、非法 UTF-8、含 NUL 返回 400/40000。验证：表驱动测试覆盖 `""`、空白、200/201 rune、`\x00`、非法 UTF-8。（`TestValidateSearchQuery` 8/8 PASS；错误均包装 `ErrInvalidInput`，handler 映射 400/40000 随 3.6 接线验证。）
- [x] 3.4 `service/post.go` 的公开列表接入分页与搜索，返回 `pagination.Page[Post]`；页越界返回空 `items` 与真实 `total`。验证：service 测试覆盖首页、末页、越界页、空结果。（`TestListPagedAndSearch` 8/8 + `TestListPosts` PASS。）
- [x] 3.5 `handlers/post_dto.go` 拆出列表摘要 DTO（八字段，无 `content`）与详情 DTO（九字段）。验证：handler 测试断言列表 `items` 恰好八个字段、详情恰好九个字段，列表不含 `content`。（`TestPublicListEnvelopeAndPaging/列表项恰好八字段且不含_content`、`TestPublicDetailNineFields` PASS。）
- [x] 3.6 `handlers/post.go` 的列表响应用 `pageResponse` 包装，保持路由 `GET /api/v1/posts` 不变，`q` 与 `page`/`size` 组合生效。验证：handler 测试断言状态码、信封、顺序（`created_at DESC, id DESC`）与 `q` 过滤。（`TestPublicListEnvelopeAndPaging`、`TestPublicListSearch`、`TestPublicListInvalidParamsWithoutDB` PASS；`go test ./handlers -run 'TestPublicList|TestPublicDetailNineFields|TestListPosts'` 绿。）
- [x] 3.7 更新现有列表相关测试与 smoke：裸数组断言改为 `items`，空列表断言改为 `items: []`。验证：`go test ./handlers ./service ./repository` 与 smoke 全绿。（`TestListPostHandler` 改读信封；smoke `fetchList` 同时接受信封与裸数组；`go test ./handlers ./service ./repository` 全绿，`go vet -tags smoke ./smoke` 通过。）
- [x] 3.8 更新 `docs/api.md` 的列表/搜索章节：BREAKING 标注、参数、八字段摘要、示例请求与响应。验证：文档示例可直接对照 handler 测试输出。（公开列表章节改为六字段信封 + `q` 参数说明，示例与 `TestPublicListEnvelopeAndPaging` 输出一致；「分页（迭代 3）」表格补 `q` 行。）
- [x] 3.9 `repository/post.go` 的 `ListByAuthor` 改为分页签名 `(ctx, userID uint, limit, offset int) ([]models.Post, int64, error)`：同一 `user_id` 过滤条件执行 count 与分页，排除软删，排序 `created_at DESC, id DESC`。验证：集成测试断言本人 draft/published 分页正确、他人与软删不计入、`total` 正确、空结果 `[]`；context 取消与连接池关闭仍不被误判为 `ErrNotFound`。（`TestPostRepositoryListByAuthor` 新增「分页窗口与 total」子测试；`go test ./repository` 全绿。）
- [x] 3.10 `service/post.go` 的 `ListMine` 接入分页并返回 `pagination.Page[Post]`；页越界返回空 `items` 与真实 `total`。验证：service 测试覆盖首页、末页、越界页、空结果。（`TestListMinePaged` 覆盖首页/末页/越界/空结果，`TestListMine` 改读 `Items`/`Total`；`go test ./service` 全绿。）
- [x] 3.11 `handlers/post.go` 的 `ListMine` 改用 `pageResponse` 并复用 `parsePage`；列表项改为八字段摘要（含 `status`、不含 `content`）。验证：handler 测试断言六字段信封、八字段集合、`page=abc`/`size=1.5` 返回 400 且不查询数据库、未登录 401 优先。（`TestListMineHandler`、`TestListMineHandlerInvalidParams`（posts 查询计数不变）、`TestListMineHandlerRequiresAuth`、`TestPostHandlerAuthDBUnavailable` PASS。）
- [x] 3.12 更新作者列表相关测试与 smoke：裸数组断言改为 `items`，空列表断言改为 `items: []`。验证：`go test ./handlers ./service ./repository` 与 smoke 全绿。（`TestListMineHandler` 改读信封；smoke `fetchList` 兼容两种形状；`go test ./handlers ./service ./repository` 全绿，起本地服务后 `SMOKE_BASE_URL=http://127.0.0.1:18080 go test -tags smoke ./smoke` PASS。）
- [x] 3.13 更新 `docs/api.md` 作者列表章节：分页参数、六字段信封、八字段摘要，并标注相对迭代 2 的响应结构变化。验证：文档示例与 handler 测试输出一致。（作者列表章节改为六字段信封 + BREAKING 说明，示例与 `TestListMineHandler` 输出一致；路由表标注「迭代 3 起分页」。）

## 4. 热门文章

- [x] 4.1 `repository/post.go` 新增 `ListHot(ctx, limit) ([]Post, error)`：`WHERE status='published' AND deleted_at IS NULL ORDER BY view_count DESC, id DESC LIMIT ?`，`Preload` 公开用户字段。验证：集成测试断言排序、同计数按 id 倒序、草稿与软删不出现。（`TestPostRepositoryListHot` / `TestPostRepositoryListHotEmpty` PASS，覆盖排序、id 倒序、limit 截断、空结果、摘要无 content。）
- [x] 4.2 `handlers/post.go` 新增 `Hot`：解析 `limit`（默认 10、上限 50、非法 400/40000、越界归一化），响应 `{items,limit}`。验证：handler 测试覆盖默认、上限、`limit=abc`、空结果 `items: []`。（`TestHotPostsHandler` / `TestHotPostsHandlerInvalidLimit` / `TestHotPostsHandlerEmpty` PASS；曾因 `hotResponse` tag 误写 `json:"item"` 导致解不出 items，已修正。）
- [x] 4.3 `router/router.go` 注册 `GET /api/v1/posts/hot`，放在 `GET /posts/:id` 之前并确认无路由冲突。验证：路由测试断言 `/posts/hot` 命中 Hot handler，`/posts/123` 仍命中 Detail。（`TestHotPostsHandler/路由不与详情冲突` PASS：`/posts/hot` 200、`/posts/123` 404/40400；路由登记在 `handlers/post.go` 的 `PostRoutes`。）
- [x] 4.4 更新 `docs/api.md` 热门章节与 `docs/roadmap.md` 的热门说明（近似排名、刷新滞后）。验证：文档示例与 handler 测试一致，写明 `view_count` 为近似值。（`docs/api.md` 新增「热门文章（迭代 3，公开）」与接口清单行；`docs/roadmap.md` 新增「热门文章（迭代 3）」，已核对 `FlushAllViews` 停机排空行为。）

## 5. 评论分页

- [x] 5.1 `repository/comment.go` 新增 `ListApprovedByPost(ctx, postID, limit, offset) ([]Comment, int64, error)`：同一过滤条件执行 count 与分页，排序 `created_at ASC, id ASC`。验证：集成测试构造 approved/pending/rejected/软删评论，只计与只返回 approved 且未删除。（`TestCommentRepositoryListApprovedByPost` PASS：total=2、第一/二页与越界页、软删与其它文章不计；另改 `TestCommentRepositoryContextCanceled` / `...DatabaseUnavailable` 为新签名。）
- [x] 5.2 `service/comment.go` 先 `FindPublishedByID` 判断文章可见性，再做分页；草稿、软删、不存在均返回 `ErrPostNotFound`。验证：service 测试覆盖三类文章与空评论。（`TestListCommentsByPost` / `TestListCommentsPaged` / `TestListCommentsEmpty` / `TestListCommentsPostNotFound` PASS，total 与越界页均断言。）
- [x] 5.3 `handlers/comment.go` 的列表改用 `pageResponse[commentResponse]`，保持评论 DTO 六字段不变。验证：handler 测试断言外层六字段、`items` 每项六字段、文章 404 优先于分页。（`TestListCommentsHandler` / `TestListCommentsHandlerPaged` / `TestListCommentsHandlerInvalidParams` / `TestListCommentsHandlerPostNotFound` PASS；非法分页用 `countCommentQueries` 证明不查 comments 表。）
- [x] 5.4 更新现有评论列表测试与 `docs/api.md` 评论章节。验证：`go test ./handlers ./service ./repository` 全绿；文档参数名统一为 `page`/`size`。（三包 PASS；`docs/api.md` 评论章节改为迭代 3 六字段信封并标注 BREAKING；`smoke/smoke_test.go` 同步解信封，`go vet -tags smoke ./smoke` 通过。）

## 6. Redis 文章详情缓存

> 先裸缓存、再复现问题、最后逐项修复；复现方法与修前/修后指标见 `docs/bugs.md` 的「2026-12-05 缓存五坑」。

- [x] 6.1 引入 `github.com/redis/go-redis/v9`，新增 `pkg/cache`：`Store` 接口、`ErrMiss`、`Noop`、key 构造函数（`blog:v1:post:detail:{id}`、`blog:v1:post:miss:{id}`）。验证：单测断言 `Noop.Get` 返回 `ErrMiss`，写入与删除不报错；key 前缀与拼接符合约定。（`go test ./pkg/cache` PASS：`TestNoop`、`TestPostKeys`；`go.mod` 已加 go-redis v9.24.1。）
- [x] 6.2 实现 `cache.Redis`：短超时（50ms 量级）、`MaxRetries=-1`（`0` 会落回默认 3 次重试）、`DialerRetries=1`（默认拨号 5 次）、连接池上限、`Ping`。验证：单测用可注入的 fake/本地 Redis 覆盖 Get/Set/Del 与超时错误映射；无 Redis 时构造失败不影响编译。（`pkg/cache/redis_test.go::TestRedisUnavailable` PASS：Ping/Get/Set/Del 均返回连接错误、不误判 `ErrMiss`，修复重试后 0.00s；本地 6380 `redis-cli ping` = PONG；一次性 smoke 验证 Ping/Set/Get/Del 成功路径与删后 `ErrMiss`。）
- [x] 6.3 `config/config.go` 新增 `RedisAddr`、`RedisPassword`、`RedisDB`、`CacheTTLSeconds`，空 `REDIS_ADDR` 注入 `Noop`。验证：默认值与环境变量覆盖测试通过；`CACHE_TTL_SECONDS<=0` 启动失败。（`TestLoadCacheDefaults` / `TestLoadCacheEnvOverride` PASS；校验用例「缓存 TTL 为 0」「Redis DB 为负数」通过；`config.dev.yaml` 指向 `localhost:6380`。）
- [x] 6.4 `docker-compose.yml` 增加 `redis:7-alpine`、`redis_data` 卷与 healthcheck；`.env.example` 增加 Redis 配置。验证：`docker compose config` 通过，`docker compose up -d redis` 后 `redis-cli ping` 返回 `PONG`。（`docker compose config -q` 通过；容器 `blog-redis` 在宿主 6380，`redis-cli -p 6380 ping` = PONG；`.env.example` 已加注释版 `REDIS_ADDR`/`REDIS_PASSWORD`/`REDIS_DB`/`CACHE_TTL_SECONDS`。）
- [x] 6.5 `service/post.go` 的公开详情接入 cache-aside：miss 查库并写 8 字段快照，404 写 miss key；命中仍 `counter.Inc`，并查询一次 `view_count` 后返回「DB 值 + Pending」。验证：service 测试断言首次 miss、二次 hit、命中后 `view_count` 递增且不回退；快照不含 `deleted_at`、`token_version`。（`go test ./service` PASS：`TestPostCacheMissThenHit`（快照恰好 8 字段、无 view_count/deleted_at/token_version；二次 hit 标题为旧值、ViewCount=DB 7+Pending 2=9、hit 不回写）；`TestCacheCorruptJSONFallsBackToDatabase`（坏 JSON 回库重写）；`TestCachePenetration`（200 次不存在 id 请求 → DB posts 查询 1 次，负缓存 10s 生效）；`TestCacheHitDeletedPostReturnsNotFound`。）
- [x] 6.6 写后失效：`Update`、`Publish`、`Delete` 成功后删除 detail 与 miss key；`Create` 不失效；`view_count` flush 不失效。验证：集成测试先读缓存，再执行写操作，随后公开详情立即读到新状态或 404。（`go test ./service` PASS：`TestCacheStaleAfterUpdate`（先读缓存再改标题，第二次读=新标题）、`TestCacheMissKeyBlocksPublish`（草稿 404 写负缓存 → Publish → 立刻可读）、`TestCacheHitDeletedPostReturnsNotFound`；`invalidatePostCache` 同时删 `PostDetailKey`/`PostMissKey`，Publish 的幂等与并发已发布分支也清。`Create` 与 `FlushViews` 不调用失效。）
- [x] 6.7 故障降级：缓存 Get/Set/Del 返回错误或超时，公开详情仍从数据库返回 200/404，不返回 5xx；日志记录 warn 且不含缓存内容。验证：fake store 注入错误测试；停掉 Redis 容器后请求仍成功。（`go test ./service` PASS：`TestCacheErrorDegradesToDatabase`、`TestCacheErrorNotFoundStillNotFound`（缓存报错时不存在仍 404）、`TestCacheDelErrorDoesNotFailUpdate`、`TestCacheWarnHasNoContent`（warn 含 `post_id`、不含标题正文）、`TestCacheDownDegradesToDatabase`（真实客户端连死端口，40ms 内回库）。真实容器：`docker stop blog-redis` 后连续 3 次 `GET /api/v1/posts/1` 均 200（约 3ms）；`docker start` 后 GET 200 且 detail key 重新写入；PUT 改标题后 key `exists=0`，GET 读到新标题并重写 key、TTL 61（抖动生效）。）
- [x] 6.8 作者入口不读写缓存：`/users/me/posts/:id` 不调用 cache。验证：fake store 记录调用次数，作者入口请求后为 0。（`TestGetMineBypassesCache` PASS：`GetMine` 后 gets/sets/dels 全为 0。）
- [x] 6.9 更新 `docs/architecture.md`、`docs/environment.md`：缓存只覆盖公开详情、TTL/抖动/负缓存、失效规则、降级行为与新配置项。验证：文档描述与 `pkg/cache`、service 实现一致。（`architecture.md` 新增 §4.1，写清布隆 → 详情 → 负缓存 → singleflight → 查库链路、60–75s / 10s TTL、Update/Delete/Publish 失效表、`Noop` 降级；并发表把缓存击穿/随机 ID 穿透标为迭代 3 已完成。`environment.md` 补 `redis_addr`、`redis_password`、`redis_db`、`cache_ttl_seconds` 与四条降级说明。核对发现 `cache_ttl_seconds` 目前只做启动校验、未参与 TTL 计算，文档已如实写明，并在 8.3 留了收口项。）
- [x] 6.10 并发首访合并：`Get` 的 miss 路径用 `singleflight.Do` 按 `post_id` 合并，缓存命中路径不包；等待者共享赢家结果，每个调用方拿结构体副本后再 `applyViewCount`（避免共享指针被改写）。验证：`TestCachePenetrationConcurrentSameID`（修前 50 并发 → DB 50 次，修后 1 次），`TestCacheConcurrentReadsAndUpdate` 继续 `-race` 通过。修前基线与 demo 对照见 `docs/test-report.md` §16。不同 ID 穿透无法用缓存解决（`TestCachePenetrationManyDistinctIDs` 1000→1000），边界与限流建议记入 `docs/bugs.md` 2026-12-05 条目。（`go build ./...` PASS；`TestCachePenetrationConcurrentSameID` 连 `blog_test` `-race` PASS，实测 50 请求 → DB 1 次；全量 `./service -race` PASS（24.8s）；结果写入 `docs/test-report.md` §16.3。）
- [x] 6.11 布隆过滤器（练习项，单实例范围）：新增 `pkg/bloom` 包装 `github.com/bits-and-blooms/bloom/v3`，提供线程安全的 `New(n uint, p float64)`、`Add(id uint)`、`Test(id uint) bool`；`repository` 增加 `ListPublishedIDs(ctx) ([]uint, error)`；`PostService` 增加 `PostFilter` 接口与 `WithFilter`，`Get` 在缓存之前先 `Test`，false 直接 `ErrPostNotFound`；`Create`（published）与 `Publish` 成功后 `Add`；`build` 启动时全量加载，加载失败只 warn 并降级为无过滤器。删除不删位（残留只会多查一次库），多实例一致性与定期重建写入文档。验证：`pkg/bloom` 的 `TestBloomNoFalseNegative`、`TestBloomFalsePositiveRate`、`TestBloomConcurrent`；service 的 `TestGetFilterRejectsMissingID`、`TestGetFilterStalePositiveFallsThrough`、`TestPublishAddsToFilter`、`TestCreatePublishedAddsToFilter`，全部 `-race` 通过。行为规格见 `specs/production-baseline/spec.md` 的「公开详情存在性过滤」，取舍与边界见 `design.md` §11。（`go build ./...` PASS；`pkg/bloom` 4 个用例 `-race` PASS，误判 99/10000 = 0.99%；service 6 个 filter 用例连 `blog_test` `-race` PASS，其中 `TestCachePenetrationManyDistinctIDsWithFilter` 用 1000 个不同 ID 对比出「无布隆查库 1000 次 → 有布隆 0 次」，已写入 `docs/test-report.md` §17；全量 service 仅 6.10 的 `TestCachePenetrationConcurrentSameID` 仍红，属预期。）

## 7. 公开接口限流

- [x] 7.1 引入 `golang.org/x/time/rate`，新增 `middleware/ratelimit.go`：按 `ClientIP()` 的 limiter map、`Reserve()` 判定、`Retry-After` 向上取整且最小 1、空闲回收 ticker、线程安全 `Close()`。验证：单测覆盖 burst+1、不同 IP 互不影响、`Retry-After >= 1`、重复 `Close()` 不 panic。（`TestRateLimiterBurstPlusOne`、`TestRateLimiterDifferentIPsIndependent`、`TestRateLimiterCloseTwice`、`TestRateLimiterCleanupRemovesIdle`、`TestRateLimiterConcurrentAllow`，`go test ./middleware -run TestRateLimiter -race` 全 PASS。）
- [x] 7.2 `config/config.go` 新增 `RateLimitEnabled`、`RateLimitRPS`、`RateLimitBurst`、`RateLimitIdleSeconds`，非法值（rps<=0、burst<=0、idle<=0）启动失败。验证：默认值与覆盖测试通过。（默认开启、rps=5、burst=10、idle=300s；`TestLoadRateLimitDefaults`、`TestLoadRateLimitEnvOverride` 及三条非法值用例 PASS；`go test ./config` 全绿。）
- [x] 7.3 `pkg/response` 新增 429/42900 响应，写响应前设置 `Retry-After`。验证：单测断言状态码、code、message、头与 `request_id`。（`response.TooManyRequests(c, msg, retryAfter)` 先设头再 `write`，`retryAfter<1` 兜底 1；`TestTooManyRequestsWrites429`、`TestTooManyRequestsClampsRetryAfter` PASS；中间件改用该函数并 `ctx.Abort()`，`TestRateLimiterBurstPlusOne` 仍 PASS。）
- [x] 7.4 `router/router.go` 只对公开读接口、`POST /login`、`POST /register` 挂限流；`OPTIONS` 与 `GET /healthz` 直接放行；受保护写接口不挂。验证：路由/handler 测试断言公开接口超限 429、受保护写接口高频仍非 429、healthz 与 OPTIONS 不限流。（新增 `router.WithRateLimiter`；`AuthRoutes` 改挂限流组，公开读与登录/注册共用同一组；中间件对 `OPTIONS` 直接 `Next`；`TestRouterRateLimitOnlyPublic` PASS：公开读/注册第二个请求 429，受保护写连续 5 次 401、OPTIONS 与 healthz 均无 429。）
- [x] 7.5 限流关闭开关生效。验证：`RATE_LIMIT_ENABLED=false` 时高频请求不返回 429；测试默认不注入 limiter，避免共享 IP 干扰。（`internal/app` 按 `cfg.RateLimitEnabled` 决定是否 `NewRateLimiter` 并传 `WithRateLimiter`，关闭时 `deps.rateLimiter=nil` 且停机不 Close；`TestBuildRateLimitEnabled`（第二个请求 429）与 `TestBuildRateLimitDisabled`（连续 5 次非 429）PASS；其余路由测试不传 limiter。）
- [x] 7.6 更新 smoke：以 `RATE_LIMIT_ENABLED=false` 启动，或把 burst 调大，确保既有用例稳定。验证：`go test -tags smoke ./smoke` 全绿。（采用更稳的做法：`smoke` 客户端在收到 429 时读 `Retry-After` 等待后重发，最多 5 次，因此默认限流开启也能跑；`smoke/doc.go`、`docs/api.md`、`docs/testing.md` 同步说明。实测：`blog_test`（version=5）起服务于 18080，`RATE_LIMIT_ENABLED=true`（默认 rps=5/burst=10），`SMOKE_BASE_URL=http://127.0.0.1:18080 go test -tags smoke -count=1 -v ./smoke` → `TestSmoke` PASS（3.75s），12 个子用例全 PASS，3 次限流自动重试后成功，`TestHealthzDatabaseDown` 按约定 SKIP。）
- [x] 7.7 更新 `docs/errors.md`（429/42900 与 `Retry-After`）、`docs/runbook.md`（反向代理下 `ClientIP` 与 trusted proxies 配置、NAT 误伤说明）、`docs/environment.md`（四个限流配置）。验证：文档字段与实现一致，`grep -rn "42900" docs/` 有且仅有正确位置。（`errors.md` 把 42900 标为「已实现（迭代 3）」、message 改为实际文案，新增 §2.1 含响应示例、`Retry-After` 语义与判定口径；`runbook.md` 新增 §1.8，写清默认 `SetTrustedProxies(nil)`、反代网段配置示例、NAT 共享公网 IP 的误伤与调参、429 排障与 IP 回收；`environment.md` 增加四个 yaml 项、校验规则、环境变量覆盖与行为说明；顺带把 `architecture.md` 中间件表的 RateLimit 从「未挂载/规划中」改为实际挂载范围。`grep -rn "42900" docs/` 仅命中 errors.md（总表 + 示例）与 environment/architecture 的引用，均为正确位置；`git diff --check` 通过。）

## 8. 配置、装配与文档收口

- [x] 8.1 `main.go` 装配顺序：db → redis（Ping 失败 warn）→ cache → limiter → repository → service → handler → router。验证：启动日志顺序正确；Redis 不可用时服务仍启动，公开详情可用。（`internal/app/build.go` 把限流器创建从 service 之后前移到 `d.cacheStore = cacheStore` 之后，只依赖配置；`routerOpts` 处改为 `if d.rateLimiter != nil` 追加 `WithRateLimiter`。实测 `REDIS_ADDR=localhost:1 RATE_LIMIT_ENABLED=false` 启动：日志出现 `Redis 连接失败，详情缓存已禁用` 后继续注册路由，`/healthz` 200、`GET /api/v1/posts?page=1&size=1` 200；`go build ./...`、`go vet ./internal/app`、`TestBuildRateLimitEnabled/Disabled` 与 `TestDepsClose*` 均 PASS。）
- [x] 8.2 关闭顺序：HTTP `Shutdown` → 日志 drain → counter `FlushAll` → limiter `Close` → cache `Close` → `sqlDB.Close()`。验证：在途慢请求中 `kill -TERM`，请求完成、退出码 0；重复 `Close()` 不 panic。（`build.go` 把队列排空抽成 `drainLogs`，`sync.Once` 保证只排一次，`close` 调用它；`app.go` 在 FlushAll 的 defer 之后注册 `defer d.drainLogs(appLog)`，LIFO 得到 Shutdown → drain → FlushAll → 停丢弃上报 → limiter → cache → sqlDB。新增 `TestDepsCloseTwiceNoPanic`（先 `drainLogs` 再连续两次 `close`）PASS；`go test ./internal/app` 全绿，含 `TestServeWaitsForInFlightRequest`（Handler 阻塞中收到退出信号，请求仍返回 200）；实跑二进制：`/healthz` 200 → `kill -TERM` → 日志「收到退出信号，开始优雅关闭」→「server 已退出」，`wait` 退出码 0。）
- [x] 8.3 更新 dev/prod yaml、`.env.example`、`docs/environment.md` 的全部新配置项与默认值。验证：启动时打印/文档中的默认值与 config 单测一致；`go vet ./...` 无未使用字段。收口 6.9 发现的问题：`cache_ttl_seconds` 目前只校验未使用，二选一——接入 `PostService` 作为详情 TTL 基数（保留 0–15s 抖动），或从配置/文档中移除，避免死配置。（选择接入：`PostService` 加 `cacheTTL` 字段与 `WithCacheTTL`（`<=0` 忽略），默认 60s，`detailTTL()` 改为方法返回 `cacheTTL + 0–15s`；`build.go` 链式注入 `cfg.CacheTTLSeconds`。dev/prod yaml 补 `redis_password`、`redis_db`、`rate_limit_*`，`.env.example` 补 `RATE_LIMIT_*`，`environment.md`/`architecture.md` 的 TTL 口径改为「配置基数 + 0–15s」。验证：`go build ./...`、`go vet ./...`、`go test ./config ./service ./internal/app` 全 PASS（新增 `TestWithCacheTTL` 覆盖 5s 基础值与 `<=0` 忽略）；`CACHE_TTL_SECONDS=5` 实跑创建文章后 `GET /posts/1` 200，Redis `TTL blog:v1:post:detail:1` = 13（落在 5–20s）；`git diff --check` 通过。）
- [x] 8.4 更新 `docs/testing.md`：迭代 3 用例、Redis 可选依赖、限流测试隔离方式、10 万数据准备脚本。验证：按文档步骤可复现分页、搜索、缓存、限流用例。（`testing.md` 迭代 3 扩为正例/反例/并发/异常故障/生命周期/数据量/安全七段，逐条引用实际测试名（已 grep 校验全部存在）；写明 Redis 单测用 fake/Noop、限流用 `RemoteAddr` 分 IP、`size>100` 截断、`q` 超 200 rune/非法 UTF-8/NUL 返回 400。新增 `scripts/seed-large.sh` 与 `make seed-large`：只允许非 blog/postgres/template 库，先清 `seed_large` 旧数据再生成 90% published/10% draft 与均分评论；`POSTS=50 COMMENTS=100` 冒烟通过，默认 10 万/20 万实跑 10.3s 输出 `100000 posts / 200000 comments`；对 `blog` 库会拒绝执行。）
- [x] 8.5 更新 `docs/adversarial-checklist.md`：把示例中的 `page_size` 统一改为 `size`，补充缓存、限流、并发搜索场景。验证：`grep -rn "page_size" docs/` 无结果。（§1 并发补「items 与 total 快照、并发翻页+增删、同 ID 冷启动只回源一次」的提问/测法/验收；§6 依赖故障补缓存坏数据/宕机降级、429 + `Retry-After`、受保护写与 healthz 不限流；§9 审计表新增「缓存」「限流」两行。`grep -rn "page_size" docs/` 无结果；`make check-matrix ALL=1` 两个变更均 7/7；`git diff --check` 通过。）
- [x] 8.6 更新 `README.md` 与 `docs/roadmap.md` 的迭代 3 状态、能力列表与已知边界（offset 深分页、热门近似、单实例限流）。验证：README 的接口列表包含 `/posts/hot`，状态与 tasks 完成度一致。
  - 证据：README 顶部改为「迭代 3 进行中」，新增「接口清单」含 `GET /api/v1/posts/hot?limit=`；OpenSpec 状态段将迭代 2 标为已归档、迭代 3 标为第 9 节待验收；实施状态补迭代 3 能力与三条边界；目录树补 000005、`pkg/cache`、`pkg/bloom`、`pkg/pagination`、`RateLimit`、Redis compose。roadmap 新增「迭代 3 交付状态（2026-12-05）」列能力与已知边界，修正「评论分页当前全量返回」的过时描述，总览第 3 行改为已交付。（9.11 完成后两处状态已更新为「已完成，待评审归档」。）
  - 验证命令：`grep -n '/posts/hot' README.md` 命中第 54 行；`make check-matrix ALL=1` 两个变更均 7/7；`openspec validate add-scale-and-query --strict` 通过；`git diff --check` 无输出。

## 9. 集成验收与对抗性反查

### 测试矩阵

> 每行对应 `specs/posts/spec.md`、`specs/comments/spec.md` 的 Scenario 或具体测试；第三列写测试名、命令或 tasks 编号。

| 维度 | 状态 | 验证方式 / 不适用原因 |
|---|---|---|
| 正例 | 覆盖 | 公开列表分页、作者列表分页、搜索、热门、缓存命中、布隆过滤器放行已发布 ID（`TestBloomNoFalseNegative`、`TestPublishAddsToFilter`）；tasks 3.9–3.13、6.11、9.1、9.2、9.5 |
| 反例 | 覆盖 | 公开/作者列表非法 page/size、空 q、超长搜索、缓存坏 JSON、布隆过滤器拒绝未知 ID（`TestGetFilterRejectsMissingID`、`TestGetFilterStalePositiveFallsThrough`）；tasks 6.11、9.4、9.5 |
| 并发 | 覆盖 | 缓存并发读写 `TestCacheConcurrentReadsAndUpdate`（-race，50×20 读 + 1 更新）；布隆并发 `TestBloomConcurrent`；同 ID 并发首访 `TestCachePenetrationConcurrentSameID`（task 6.10 已接入，50 并发 → DB 1 次，`-race` PASS）；分页并发 tasks 9.1、9.2 |
| 异常故障 | 覆盖 | 注入错误/死端口 `TestCacheErrorDegradesToDatabase`、`TestCacheDownDegradesToDatabase`、`TestCacheDelErrorDoesNotFailUpdate`、`TestCacheErrorNotFoundStillNotFound`；启动 Ping 失败 `TestBuildCacheDisabledWhenPingFails`；坏 JSON `TestCacheCorruptJSONFallsBackToDatabase`；tasks 6.7、9.5、9.6 |
| 生命周期 | 覆盖 | 缓存过期 `TestDetailCacheExpires`、`TestNegativeCacheExpires`；启动/停机 `TestBuildCacheDisabledWithoutAddr`、`TestDepsCloseClosesCache`；SIGTERM 关闭 ticker/Redis、`CONCURRENTLY` 中断恢复；tasks 6.10、8.2、9.7、9.8 |
| 数据量 | 覆盖 | 10 万文章 + 20 万评论的公开列表、作者列表、搜索、热门、评论分页 `EXPLAIN`；顺序穿透 200 次 → DB 1 次（`TestCachePenetration`）；不同 ID 穿透 1000 → 1000（`TestCachePenetrationManyDistinctIDs`），同批 ID 开布隆后 → 0（`TestCachePenetrationManyDistinctIDsWithFilter`，`docs/test-report.md` §17）；1 万 ID 布隆误判率 ≤1%（`TestBloomFalsePositiveRate`）；tasks 6.11、9.3 |
| 安全 | 覆盖 | 搜索注入、越权、日志敏感值；随机不存在 ID 在布隆层被拒（`TestGetFilterRejectsMissingID`）；tasks 6.11、9.4、9.9 |

- [x] 9.1 并发分页与写入：10 个 goroutine 同时翻公开列表与作者列表的不同页，另 100 次并发创建/发布/删除。验证：无 500、无 DATA RACE，每页 `len(items) <= size`，`total` 不出现负数。
  - 证据：新增 `service/post_pagination_concurrency_test.go` 的 `TestConcurrentPaginationAndWrites`：10 个读协程各翻 20 轮（公开/作者交替，page 1–5、size 1–10），100 个写协程（34 创建 + 33 发布 + 33 删除）同一屏障起跑。全程断言无错误、`total >= 0`、`len(items) <= size`、`items` 非 nil；收尾公开 `total=53`、作者 `total=87`，无丢写、无复活。
  - 验证命令与结果：`TEST_DATABASE_URL=... go test -race -count=1 -run TestConcurrentPaginationAndWrites ./service` → PASS（1.74s），无 DATA RACE。
- [x] 9.2 并发详情与缓存：50 个 goroutine 同时读同一文章详情，期间更新一次。验证：无 500、`-race` 通过；更新后的请求不会持续返回旧标题；`view_count` 单调不减。
  - 证据：复用 `TestCacheConcurrentReadsAndUpdate`（fake cache + counter）：50 个读协程各读 20 次，期间 `Update` 标题；只允许读到旧值或新值，逐协程校验 `view_count` 不回退，收尾读到新标题。
  - 验证命令与结果：`TEST_DATABASE_URL=... go test -race -count=1 -run TestCacheConcurrentReadsAndUpdate ./service` → PASS（0.26s），无 DATA RACE。
- [x] 9.3 10 万数据容量：10 万篇文章 + 20 万条评论，分别对公开列表、作者列表、搜索、热门、评论分页跑 `EXPLAIN (ANALYZE, BUFFERS)`。验证：公开列表命中 `idx_posts_status_created_at`，作者列表命中 `idx_posts_user_id_created_at_id`，热门命中 `idx_posts_hot`，评论命中 `idx_comments_post_status_created_id`，搜索走 GIN 或记录退化原因；无 N+1，记录响应字节与耗时。
  - 数据：`bash scripts/seed-large.sh "$TEST_DATABASE_URL" 100000 200000` → `100000 posts / 200000 comments`（90% published、单一作者、每篇约 2 条评论）。`ANALYZE posts/comments/users` 后再 EXPLAIN。
  - 索引实测（实际计划，非假设）：热门 `idx_posts_hot` 0.096ms；搜索 `Bitmap Index Scan on idx_posts_title_trgm` + 10 行 Sort 5.856ms；评论基线（每篇 2 条）走 `idx_comments_post_id` + 小 Sort 0.082ms。
  - 分布敏感性：基线公开列表 90% published，规划器选 `idx_posts_created_at_id`（有序索引扫 10 行，0.056ms），未选 status 索引；基线单一作者拥有全部 10 万篇，作者列表同样选 `idx_posts_created_at_id`。事务内改分布并 `ANALYZE`、EXPLAIN 后 `ROLLBACK`：10% published 时公开列表命中 `idx_posts_status_created_at_id`（0.045ms）；把 5000 篇划给临时作者后作者列表命中 `idx_posts_user_id_created_at_id`（0.024ms）；把 2 万条评论集中到 post 1 后评论列表命中 `idx_comments_post_status_created_id`（0.018ms）。说明三份索引在选择性足够时确实生效，基线未选是成本更低的正确选择，不是索引失效。
  - 接口实测（100k/200k，`RATE_LIMIT_ENABLED=false`，Redis 关闭）：公开列表 `page=1&size=10` 2173B/13ms（total 90000）；深页 `page=5000` 2273B/17ms、`page=9000` 2274B/30ms；搜索 `q=seed 文章 9999` 2263B/9ms（total 10）；热门 `limit=10` 2213B/2ms；作者列表 `size=10` 2171B/9ms（total 100000）；评论列表 `size=10` 423B/21ms（total 2）。响应体只含列表列，不随 total 线性增长。
  - 无 N+1：`LOG_LEVEL=info` 捕获一次 `size=50` 公开列表请求，SQL 只有 3 条——posts count、`SELECT id,username FROM users WHERE users.id = $1`（1 条）、posts 列表（50 行）；没有按 50 条逐条查 users。启动时布隆全量载入另有一条 `SELECT id FROM posts ... ORDER BY id`（90000 行，31.6ms），不计入请求。
  - 验证命令：`psql ... -c "EXPLAIN (ANALYZE, BUFFERS) ..."`；`curl -w '%{size_download} %{time_total}'`；SQL 计数来自 `LOG_LEVEL=info` 的服务日志。
- [x] 9.4 搜索对抗：`%`、`_`、`\`、`' OR 1=1 --`、大小写、空 `q`、1/200/201 rune、非法 UTF-8、NUL。验证：字面量匹配、注入不生效、边界返回 400/200 正确，不出现 500 或 SQL 错误。
  - 证据：`TestPostRepositoryListPublishedSearch` 覆盖 `%`/`_`/`\` 按字面量匹配、大小写不敏感、正文命中不算、草稿/软删排除、注入串只命中标题含该串的文章且表未被破坏、无结果返回 `[]`/total 0；`TestValidateSearchQuery` 覆盖空串/空白不过滤、200 可搜、201 拒绝、NUL 与非法 UTF-8 返回 `ErrInvalidInput`。
  - 新增 HTTP 边界：`handlers/post_list_test.go` 的 `TestPublicListInvalidParamsWithoutDB` 增加 `q=%00` 与 `q=%FF%FE`；在连接池已关闭时仍返回 400/`40000`，证明参数校验发生在查库之前。
  - 验证结果：`go test -run TestPostRepositoryListPublishedSearch ./repository` PASS；`go test -run 'TestPublicListSearch|TestPublicListInvalidParamsWithoutDB' ./handlers` PASS（5 个子用例全 400）；`go test -run TestValidateSearchQuery ./service` PASS。无 500、无 SQL 错误。
- [x] 9.5 缓存对抗：首次 miss/二次 hit、写后失效、负缓存后发布、Redis 停止、并发读写、缓存返回损坏 JSON。验证：失效后读新值；损坏/故障按 miss 处理；均不返回 5xx。
  - 证据（`-race`）：`TestPostCacheMissThenHit`（首次回源、二次命中）、`TestCacheStaleAfterUpdate`（更新后读新值）、`TestCacheMissKeyBlocksPublish`（负缓存后发布可读）、`TestCacheDownDegradesToDatabase`（Get/Set 错误降级 DB）、`TestCacheConcurrentReadsAndUpdate`（50×20 并发读 + 1 更新）、`TestCacheCorruptJSONFallsBackToDatabase`（坏 JSON 按 miss 回库）全部 PASS。
  - 启动降级：`TestBuildCacheDisabledWithoutAddr`、`TestBuildCacheDisabledWhenPingFails` PASS——地址为空或 Ping 失败时缓存关闭，服务仍启动。运行期 Redis 全部故障用错误注入 Store 模拟，未真实停容器。
  - 验证命令：`go test -race -run '<上述 6 个用例>' ./service`；`go test -run 'TestBuildCacheDisabled.*' ./internal/app`。
- [x] 9.6 限流对抗：同 IP burst+1、burst+50 并发、等待 `Retry-After` 后恢复、IP 间独立、公开 vs 受保护、OPTIONS 与 healthz。验证：第 N+1 次 429/42900 且带 `Retry-After`；受保护写接口与健康检查不被限；关闭开关后不返回 429。
  - 证据：`TestRateLimiterBurstPlusOne`（第 burst+1 次 429/`42900`，`Retry-After >= 1`）、`TestRateLimiterDifferentIPsIndependent`、`TestRateLimiterCleanupRemovesIdle`、`TestRateLimiterConcurrentAllow`。
  - 新增：`TestRateLimiterBurstPlusManyConcurrent`——burst=5、同 IP 同时 55 个请求，断言 200 恰好 5 个、429 恰好 50 个且每个都带合法 `Retry-After`；`TestRateLimiterRecoversAfterRetryAfter`——rps=1/burst=1，等待 `Retry-After`（1s+100ms）后恢复 200。
  - 路由级：`TestRouterRateLimitOnlyPublic` 验证公开读与注册受限、受保护写始终 401 不出现 429、OPTIONS 与 `/healthz` 不消耗令牌；新增 `TestRouterRateLimitDisabled` 验证不挂限流时同 IP 连续请求无 429。
  - 验证命令与结果：`go test -race -run 'TestRateLimiter' ./middleware` PASS（含 1.10s 恢复用例）；`go test -race -run 'TestRouterRateLimit' ./router` PASS。
- [x] 9.7 进程生命周期：慢请求进行中 `kill -TERM`；限流 ticker 与 Redis 客户端关闭；重复 `Close()`。验证：在途请求完成、退出码 0、goroutine 退出（`goleak` 或 pprof 对比）、无 panic。
  - 真实进程 probe（`/tmp/hw4-lifecycle.sh`，仅连 `blog_test`，一次性 `JWT_SECRET`，Redis 指向 `localhost:6380`）：`LOCK TABLE posts IN ACCESS EXCLUSIVE MODE` 卡住在途列表请求 → 请求仍在阻塞时发 SIGTERM → 进程仍存活且新连接被拒绝（监听已关闭，Shutdown 等待旧连接）→ 释放锁后请求返回 **200**，`app_exit=0`，端口释放，日志无 panic，退出流程打印「收到退出信号，开始优雅关闭」→「server 已退出」。
  - 关闭顺序覆盖：HTTP Shutdown → `drainLogs` → 停浏览量 ticker 并 `FlushAllViews` → limiter `Close`（停 cleanupLoop）→ Redis `Close` → `sqlDB.Close`；Redis Ping 成功说明本次走的是真实 Redis 客户端关闭路径。
  - goroutine 退出：新增 `TestDepsCloseStopsBackgroundGoroutines`——记录 build 前 goroutine 基线，build 后断言数量增加（limiter ticker + 日志 worker + 连接池），`drainLogs`/`close` 后 3s 内轮询回落到基线；`TestDepsCloseTwiceNoPanic` 验证重复 `Close()` 幂等。
  - 验证命令与结果：`TEST_DATABASE_URL=... go test -race -count=1 -run 'TestDepsCloseStopsBackgroundGoroutines|TestDepsCloseTwiceNoPanic' ./internal/app -v` → 两个用例 PASS（0.22s/0.26s），无 panic、无 DATA RACE。
- [x] 9.8 迁移生命周期：空库全量 up、10 万行 up、down/up、中断 `CONCURRENTLY` 后按 runbook 恢复。验证：版本始终 4↔5 正确，索引 `indisvalid=true`，down 后扩展保留、数据不丢。
  - 空库全量：新建 `blog_mig_empty`，`go run ./cmd/migrate up` 238ms → `version=5 dirty=false`，三份索引 `indisvalid=true`，4 张业务/迁移表齐全。
  - 10 万行：`blog_mig005` 造数 `100300 posts / 200000 comments`，4→5 正常迁移 676ms，三份索引 `indisvalid=t`。
  - down/up：`migrate down 1` 后 `version=4 dirty=false`、`pg_trgm=1`（扩展保留）、三份索引 0 份、行数仍 `100300/200000`；再 `up` 后 `version=5 dirty=false`、三份索引全部 `true`、行数不变。
  - 中断恢复：`ALTER DATABASE blog_mig005 SET statement_timeout='100ms'` 后 `migrate up` 按预期失败于 `CREATE INDEX CONCURRENTLY`（SQLSTATE 57014），状态 `5|t`，`idx_posts_title_trgm=f`；按 runbook 3.2 `DROP INDEX CONCURRENTLY` + `migrate force 4` + `migrate up` 后恢复为 `5|f`，三份索引 `indisvalid=t`，行数不变。
  - 验证命令：`DRILL_DATABASE_URL=... bash scripts/db-drill.sh`（输出留存 `/tmp/hw4-db-drill.log`）；down/up 与空库用例补查 `schema_migrations`、`pg_extension`、`pg_index.indisvalid`、`count(*)`。
- [x] 9.9 观测：固定 `X-Request-ID` 请求 429、缓存故障、400、正常分页。验证：响应头/响应体/访问日志/错误日志的 `request_id` 一致；429 记 warn；日志不含完整缓存内容、密码、token。
  - 真实进程 probe（`/tmp/hw4-observability.sh`，仅连 `blog_test`，一次性 `JWT_SECRET`，限流 rps=0.001/burst=3）：四个固定 ID 全部贯穿响应头与响应体——`obs-normal-1` 200、`obs-cache-1` 200、`obs-400-1` 400/`40000`、`obs-429-1` 429/`42900` 且 `Retry-After=1000`。
  - 缓存故障：真停 `blog-redis` 后请求详情 → 200（降级查库）；日志出现 `level=WARN msg=缓存操作失败，降级处理 request_id=obs-cache-1 op=get post_id=1 err="...connection refused"`，同 ID 的 SQL 日志与访问日志齐全。
  - 日志核对：四个 ID 的 `http_request` 访问日志均存在；400/429 为 `level=WARN`，429 的 `warn_429_lines=1`；`sensitive_hits=0`（无 password/JWT_SECRET/正文标题）。
  - 修正：原 `warnCache` 只持有启动 logger，缓存告警不带 `request_id`。改为 `warnCache(ctx, ...)` 优先取 `logger.FromContextIfPresent(ctx)`（AccessLog 已把请求 logger 放进 context），无请求 logger 时回退 `s.log`；`TestCacheWarnHasNoContent` 同步断言 `request_id=trace-cache` 且不泄露标题/正文。
  - 验证命令与结果：`go test -race -run 'TestCacheWarnHasNoContent|TestCacheErrorDegradesToDatabase' ./service` → PASS；probe 输出见 `/tmp/hw4-observability-app.log`。
- [x] 9.10 不适用项说明：分布式锁、MQ、跨实例缓存一致性、多机房、缓存预热、UV 去重。验证：在 `docs/test-report.md` 写明不适用原因与留待的迭代，不伪造 probe 结果。
  - 已新增 `docs/test-report.md` 第十八节，逐项写明原因与留待迭代：分布式锁/singleflight 单实例边界、MQ 无跨服务消费者、跨实例缓存失效广播缺失、多机房单区域、缓存预热收益不足、UV 去重仅 PV。
  - 明确声明这些能力未实现、未运行对应 probe，不进入七行矩阵的「覆盖」行。
- [x] 9.11 更新 `docs/test-report.md` 新增迭代 3 一节，写入 9.1–9.10 的真实输出与已知边界。验证：报告中的命令与数字可复现。
  - 已新增第十九节「迭代 3 集成验收（9.1–9.11）」：全量 `make test` 各包耗时、并发分页/详情用例数字、10 万行索引与接口字节/耗时、搜索/缓存/限流对抗结论、SIGTERM 真实进程、迁移 4↔5 与中断恢复、固定 `X-Request-ID` 四场景、不适用项引用与六条已知边界。
  - 复现命令与真实输出均已写入；全量测试在只传 `TEST_DATABASE_URL`、不 source `.env` 的环境下 `make test` 全绿（config 1.484s … service 33.820s）。

## Workflow follow-up

- 代码与测试评审通过后运行 `openspec validate add-scale-and-query --strict`，归档并同步 `posts`、`comments`、`production-baseline` 三个主 spec。
- 归档后同步 README 的迭代状态与规格列表。
- 按用户要求提交、推送并开 PR。
