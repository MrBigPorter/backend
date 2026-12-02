# Tasks

## 1. 前置检查与迁移 000005

- [ ] 1.1 实施前检查：`make migrate-version` 必须为 4，`posts` 必须已有 `status`、`view_count`、`deleted_at`，迭代 2 的发布/软删代码已合入。验证：命令输出为 4，`\d posts` 显示三列；任一条件不满足则停止本变更，不继续后续任务。
- [ ] 1.2 新增 `migrations/000005_query_indexes.up.sql`：`CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public`，以及标题 GIN、热门、评论三个 `CREATE INDEX CONCURRENTLY` 部分索引，opclass 写 `public.gin_trgm_ops`。验证：空库 `make migrate-up` 成功，`\d posts`、`\d comments` 显示三个索引；`SELECT indisvalid FROM pg_index WHERE indexrelid='idx_posts_title_trgm'::regclass` 为 true。
- [ ] 1.3 新增 `migrations/000005_query_indexes.down.sql`：用 `DROP INDEX IF EXISTS` 删除三个索引，不删除 `pg_trgm` 扩展。验证：`down 1` 后三个索引消失、扩展仍在、版本回到 4，数据行数不变。
- [ ] 1.4 更新 `migrations/migrate_test.go`：断言版本 4→5、三个索引存在且 `indisvalid=true`、down 后索引消失而扩展保留、up→down→up 结构一致。验证：`go test ./migrations` 通过。
- [ ] 1.5 10 万行迁移验证：在独立测试库生成 10 万篇已发布文章与 20 万条评论后执行 `up`。验证：迁移成功、三个索引 `indisvalid=true`，记录迁移耗时；记录 `CREATE INDEX CONCURRENTLY` 期间并发写入不阻塞的观察结果。
- [ ] 1.6 更新 `docs/database.md`：000005 的 up/down、部分索引过滤条件、`CONCURRENTLY` 不能进事务、`pg_trgm` 权限与 schema 要求。验证：文档 SQL 与迁移文件逐行一致。
- [ ] 1.7 更新 `docs/runbook.md`：索引创建中途失败留下 `indisvalid=false` 时的恢复步骤（`DROP INDEX CONCURRENTLY` → `migrate force 4` → 重新 `up`）。验证：在测试库用 `pg_cancel_backend` 中断一次 `CREATE INDEX CONCURRENTLY`，按文档恢复成功。

## 2. 分页基础设施

- [ ] 2.1 新增 `pkg/pagination`：`Params{Page,Size,Offset,Limit}`、`Normalize(page,size)`、`Page[T]{Items,Total,Page,Size}`。验证：表驱动单测覆盖默认 1/10、`page=0`、`page>1000000`、`size=0`、`size>100`，以及 `total_pages`/`has_next` 计算。
- [ ] 2.2 `pkg/pagination` 的解析函数拒绝非整数与 64 位溢出。验证：`page=abc`、`size=1.5`、`size=99999999999999999999` 均返回错误；合法值返回归一化结果。
- [ ] 2.3 新增 `handlers/page_dto.go`：六字段 `pageResponse[T]`、`parsePage`、空切片保证 `[]` 的构造函数。验证：单测断言 JSON 字段集合恰好为 `items,page,size,total,total_pages,has_next`，`total=0` 时 `total_pages=0`、`has_next=false`。
- [ ] 2.4 handler 的非法分页参数统一映射 400/40000。验证：handler 测试断言 `page=abc`、`size=1.5` 返回 400 且 repository 未被调用。
- [ ] 2.5 更新 `docs/api.md` 的分页参数与信封说明，参数名统一为 `page`/`size`。验证：`grep -rn "page_size" docs/` 无结果；示例 JSON 与 DTO 字段一致。

## 3. 文章列表与标题搜索

- [ ] 3.1 `repository/post.go` 新增 `ListPublished(ctx, opts{Query,Limit,Offset}) ([]Post, int64, error)`：同一过滤条件执行 count 与分页，`Preload("User", selectUserPublic)` 只取公开用户字段。验证：集成测试插入 draft/published/软删数据，只返回 published；断言 `total` 与过滤条件一致。
- [ ] 3.2 实现标题搜索：Go 侧转义 `\`、`%`、`_` 后再包 `%...%`，SQL 用 `title ILIKE ? ESCAPE '\'` 参数化查询，只搜标题。验证：单测断言转义结果；集成测试中 `100%`、`a_b`、`\` 均按字面量匹配，SQL 注入串不扩大结果集。
- [ ] 3.3 搜索词校验：trim 后为空不过滤；1–200 rune 可搜索；超过 200、非法 UTF-8、含 NUL 返回 400/40000。验证：表驱动测试覆盖 `""`、空白、200/201 rune、`\x00`、非法 UTF-8。
- [ ] 3.4 `service/post.go` 的公开列表接入分页与搜索，返回 `pagination.Page[Post]`；页越界返回空 `items` 与真实 `total`。验证：service 测试覆盖首页、末页、越界页、空结果。
- [ ] 3.5 `handlers/post_dto.go` 拆出列表摘要 DTO（八字段，无 `content`）与详情 DTO（九字段）。验证：handler 测试断言列表 `items` 恰好八个字段、详情恰好九个字段，列表不含 `content`。
- [ ] 3.6 `handlers/post.go` 的列表响应用 `pageResponse` 包装，保持路由 `GET /api/v1/posts` 不变，`q` 与 `page`/`size` 组合生效。验证：handler 测试断言状态码、信封、顺序（`created_at DESC, id DESC`）与 `q` 过滤。
- [ ] 3.7 更新现有列表相关测试与 smoke：裸数组断言改为 `items`，空列表断言改为 `items: []`。验证：`go test ./handlers ./service ./repository` 与 smoke 全绿。
- [ ] 3.8 更新 `docs/api.md` 的列表/搜索章节：BREAKING 标注、参数、八字段摘要、示例请求与响应。验证：文档示例可直接对照 handler 测试输出。
- [ ] 3.9 `repository/post.go` 的 `ListByAuthor` 改为分页签名 `(ctx, userID uint, limit, offset int) ([]models.Post, int64, error)`：同一 `user_id` 过滤条件执行 count 与分页，排除软删，排序 `created_at DESC, id DESC`。验证：集成测试断言本人 draft/published 分页正确、他人与软删不计入、`total` 正确、空结果 `[]`；context 取消与连接池关闭仍不被误判为 `ErrNotFound`。
- [ ] 3.10 `service/post.go` 的 `ListMine` 接入分页并返回 `pagination.Page[Post]`；页越界返回空 `items` 与真实 `total`。验证：service 测试覆盖首页、末页、越界页、空结果。
- [ ] 3.11 `handlers/post.go` 的 `ListMine` 改用 `pageResponse` 并复用 `parsePage`；列表项改为八字段摘要（含 `status`、不含 `content`）。验证：handler 测试断言六字段信封、八字段集合、`page=abc`/`size=1.5` 返回 400 且不查询数据库、未登录 401 优先。
- [ ] 3.12 更新作者列表相关测试与 smoke：裸数组断言改为 `items`，空列表断言改为 `items: []`。验证：`go test ./handlers ./service ./repository` 与 smoke 全绿。
- [ ] 3.13 更新 `docs/api.md` 作者列表章节：分页参数、六字段信封、八字段摘要，并标注相对迭代 2 的响应结构变化。验证：文档示例与 handler 测试输出一致。

## 4. 热门文章

- [ ] 4.1 `repository/post.go` 新增 `ListHot(ctx, limit) ([]Post, error)`：`WHERE status='published' AND deleted_at IS NULL ORDER BY view_count DESC, id DESC LIMIT ?`，`Preload` 公开用户字段。验证：集成测试断言排序、同计数按 id 倒序、草稿与软删不出现。
- [ ] 4.2 `handlers/post.go` 新增 `Hot`：解析 `limit`（默认 10、上限 50、非法 400/40000、越界归一化），响应 `{items,limit}`。验证：handler 测试覆盖默认、上限、`limit=abc`、空结果 `items: []`。
- [ ] 4.3 `router/router.go` 注册 `GET /api/v1/posts/hot`，放在 `GET /posts/:id` 之前并确认无路由冲突。验证：路由测试断言 `/posts/hot` 命中 Hot handler，`/posts/123` 仍命中 Detail。
- [ ] 4.4 更新 `docs/api.md` 热门章节与 `docs/roadmap.md` 的热门说明（近似排名、刷新滞后）。验证：文档示例与 handler 测试一致，写明 `view_count` 为近似值。

## 5. 评论分页

- [ ] 5.1 `repository/comment.go` 新增 `ListApprovedByPost(ctx, postID, limit, offset) ([]Comment, int64, error)`：同一过滤条件执行 count 与分页，排序 `created_at ASC, id ASC`。验证：集成测试构造 approved/pending/rejected/软删评论，只计与只返回 approved 且未删除。
- [ ] 5.2 `service/comment.go` 先 `FindPublishedByID` 判断文章可见性，再做分页；草稿、软删、不存在均返回 `ErrPostNotFound`。验证：service 测试覆盖三类文章与空评论。
- [ ] 5.3 `handlers/comment.go` 的列表改用 `pageResponse[commentResponse]`，保持评论 DTO 六字段不变。验证：handler 测试断言外层六字段、`items` 每项六字段、文章 404 优先于分页。
- [ ] 5.4 更新现有评论列表测试与 `docs/api.md` 评论章节。验证：`go test ./handlers ./service ./repository` 全绿；文档参数名统一为 `page`/`size`。

## 6. Redis 文章详情缓存

- [ ] 6.1 引入 `github.com/redis/go-redis/v9`，新增 `pkg/cache`：`Store` 接口、`ErrMiss`、`Noop`、key 构造函数（`blog:v1:post:detail:{id}`、`blog:v1:post:miss:{id}`）。验证：单测断言 `Noop.Get` 返回 `ErrMiss`，写入与删除不报错；key 前缀与拼接符合约定。
- [ ] 6.2 实现 `cache.Redis`：短超时（50ms 量级）、`MaxRetries=0`、连接池上限、`Ping`。验证：单测用可注入的 fake/本地 Redis 覆盖 Get/Set/Del 与超时错误映射；无 Redis 时构造失败不影响编译。
- [ ] 6.3 `config/config.go` 新增 `RedisAddr`、`RedisPassword`、`RedisDB`、`CacheTTLSeconds`，空 `REDIS_ADDR` 注入 `Noop`。验证：默认值与环境变量覆盖测试通过；`CACHE_TTL_SECONDS<=0` 启动失败。
- [ ] 6.4 `docker-compose.yml` 增加 `redis:7-alpine`、`redis_data` 卷与 healthcheck；`.env.example` 增加 Redis 配置。验证：`docker compose config` 通过，`docker compose up -d redis` 后 `redis-cli ping` 返回 `PONG`。
- [ ] 6.5 `service/post.go` 的公开详情接入 cache-aside：miss 查库并写 8 字段快照，404 写 miss key；命中仍 `counter.Inc`，并查询一次 `view_count` 后返回「DB 值 + Pending」。验证：service 测试断言首次 miss、二次 hit、命中后 `view_count` 递增且不回退；快照不含 `deleted_at`、`token_version`。
- [ ] 6.6 写后失效：`Update`、`Publish`、`Delete` 成功后删除 detail 与 miss key；`Create` 不失效；`view_count` flush 不失效。验证：集成测试先读缓存，再执行写操作，随后公开详情立即读到新状态或 404。
- [ ] 6.7 故障降级：缓存 Get/Set/Del 返回错误或超时，公开详情仍从数据库返回 200/404，不返回 5xx；日志记录 warn 且不含缓存内容。验证：fake store 注入错误测试；停掉 Redis 容器后请求仍成功。
- [ ] 6.8 作者入口不读写缓存：`/users/me/posts/:id` 不调用 cache。验证：fake store 记录调用次数，作者入口请求后为 0。
- [ ] 6.9 更新 `docs/architecture.md`、`docs/environment.md`：缓存只覆盖公开详情、TTL/抖动/负缓存、失效规则、降级行为与新配置项。验证：文档描述与 `pkg/cache`、service 实现一致。

## 7. 公开接口限流

- [ ] 7.1 引入 `golang.org/x/time/rate`，新增 `middleware/ratelimit.go`：按 `ClientIP()` 的 limiter map、`Reserve()` 判定、`Retry-After` 向上取整且最小 1、空闲回收 ticker、线程安全 `Close()`。验证：单测覆盖 burst+1、不同 IP 互不影响、`Retry-After >= 1`、重复 `Close()` 不 panic。
- [ ] 7.2 `config/config.go` 新增 `RateLimitEnabled`、`RateLimitRPS`、`RateLimitBurst`、`RateLimitIdleSeconds`，非法值（rps<=0、burst<=0、idle<=0）启动失败。验证：默认值与覆盖测试通过。
- [ ] 7.3 `pkg/response` 新增 429/42900 响应，写响应前设置 `Retry-After`。验证：单测断言状态码、code、message、头与 `request_id`。
- [ ] 7.4 `router/router.go` 只对公开读接口、`POST /login`、`POST /register` 挂限流；`OPTIONS` 与 `GET /healthz` 直接放行；受保护写接口不挂。验证：路由/handler 测试断言公开接口超限 429、受保护写接口高频仍非 429、healthz 与 OPTIONS 不限流。
- [ ] 7.5 限流关闭开关生效。验证：`RATE_LIMIT_ENABLED=false` 时高频请求不返回 429；测试默认不注入 limiter，避免共享 IP 干扰。
- [ ] 7.6 更新 smoke：以 `RATE_LIMIT_ENABLED=false` 启动，或把 burst 调大，确保既有用例稳定。验证：`go test -tags smoke ./smoke` 全绿。
- [ ] 7.7 更新 `docs/errors.md`（429/42900 与 `Retry-After`）、`docs/runbook.md`（反向代理下 `ClientIP` 与 trusted proxies 配置、NAT 误伤说明）、`docs/environment.md`（四个限流配置）。验证：文档字段与实现一致，`grep -rn "42900" docs/` 有且仅有正确位置。

## 8. 配置、装配与文档收口

- [ ] 8.1 `main.go` 装配顺序：db → redis（Ping 失败 warn）→ cache → limiter → repository → service → handler → router。验证：启动日志顺序正确；Redis 不可用时服务仍启动，公开详情可用。
- [ ] 8.2 关闭顺序：HTTP `Shutdown` → 日志 drain → counter `FlushAll` → limiter `Close` → cache `Close` → `sqlDB.Close()`。验证：在途慢请求中 `kill -TERM`，请求完成、退出码 0；重复 `Close()` 不 panic。
- [ ] 8.3 更新 dev/prod yaml、`.env.example`、`docs/environment.md` 的全部新配置项与默认值。验证：启动时打印/文档中的默认值与 config 单测一致；`go vet ./...` 无未使用字段。
- [ ] 8.4 更新 `docs/testing.md`：迭代 3 用例、Redis 可选依赖、限流测试隔离方式、10 万数据准备脚本。验证：按文档步骤可复现分页、搜索、缓存、限流用例。
- [ ] 8.5 更新 `docs/adversarial-checklist.md`：把示例中的 `page_size` 统一改为 `size`，补充缓存、限流、并发搜索场景。验证：`grep -rn "page_size" docs/` 无结果。
- [ ] 8.6 更新 `README.md` 与 `docs/roadmap.md` 的迭代 3 状态、能力列表与已知边界（offset 深分页、热门近似、单实例限流）。验证：README 的接口列表包含 `/posts/hot`，状态与 tasks 完成度一致。

## 9. 集成验收与对抗性反查

### 测试矩阵

> 每行对应 `specs/posts/spec.md`、`specs/comments/spec.md` 的 Scenario 或具体测试；第三列写测试名、命令或 tasks 编号。

| 维度 | 状态 | 验证方式 / 不适用原因 |
|---|---|---|
| 正例 | 覆盖 | 公开列表分页、作者列表分页、搜索、热门、缓存命中；tasks 3.9–3.13、9.1、9.2、9.5 |
| 反例 | 覆盖 | 公开/作者列表非法 page/size、空 q、超长搜索、缓存坏 JSON；tasks 9.4、9.5 |
| 并发 | 覆盖 | 公开/作者列表并发分页+写入、并发详情+缓存；tasks 9.1、9.2 |
| 异常故障 | 覆盖 | Redis 停止、缓存损坏、限流开关；tasks 9.5、9.6 |
| 生命周期 | 覆盖 | SIGTERM 关闭 ticker/Redis、`CONCURRENTLY` 中断恢复；tasks 8.2、9.7、9.8 |
| 数据量 | 覆盖 | 10 万文章 + 20 万评论的公开列表、作者列表、搜索、热门、评论分页 `EXPLAIN`；tasks 9.3 |
| 安全 | 覆盖 | 搜索注入、越权、日志敏感值；tasks 9.4、9.9 |

- [ ] 9.1 并发分页与写入：10 个 goroutine 同时翻公开列表与作者列表的不同页，另 100 次并发创建/发布/删除。验证：无 500、无 DATA RACE，每页 `len(items) <= size`，`total` 不出现负数。
- [ ] 9.2 并发详情与缓存：50 个 goroutine 同时读同一文章详情，期间更新一次。验证：无 500、`-race` 通过；更新后的请求不会持续返回旧标题；`view_count` 单调不减。
- [ ] 9.3 10 万数据容量：10 万篇文章 + 20 万条评论，分别对公开列表、作者列表、搜索、热门、评论分页跑 `EXPLAIN (ANALYZE, BUFFERS)`。验证：公开列表命中 `idx_posts_status_created_at`，作者列表命中 `idx_posts_user_id_created_at_id`，热门命中 `idx_posts_hot`，评论命中 `idx_comments_post_status_created_id`，搜索走 GIN 或记录退化原因；无 N+1，记录响应字节与耗时。
- [ ] 9.4 搜索对抗：`%`、`_`、`\`、`' OR 1=1 --`、大小写、空 `q`、1/200/201 rune、非法 UTF-8、NUL。验证：字面量匹配、注入不生效、边界返回 400/200 正确，不出现 500 或 SQL 错误。
- [ ] 9.5 缓存对抗：首次 miss/二次 hit、写后失效、负缓存后发布、Redis 停止、并发读写、缓存返回损坏 JSON。验证：失效后读新值；损坏/故障按 miss 处理；均不返回 5xx。
- [ ] 9.6 限流对抗：同 IP burst+1、burst+50 并发、等待 `Retry-After` 后恢复、IP 间独立、公开 vs 受保护、OPTIONS 与 healthz。验证：第 N+1 次 429/42900 且带 `Retry-After`；受保护写接口与健康检查不被限；关闭开关后不返回 429。
- [ ] 9.7 进程生命周期：慢请求进行中 `kill -TERM`；限流 ticker 与 Redis 客户端关闭；重复 `Close()`。验证：在途请求完成、退出码 0、goroutine 退出（`goleak` 或 pprof 对比）、无 panic。
- [ ] 9.8 迁移生命周期：空库全量 up、10 万行 up、down/up、中断 `CONCURRENTLY` 后按 runbook 恢复。验证：版本始终 4↔5 正确，索引 `indisvalid=true`，down 后扩展保留、数据不丢。
- [ ] 9.9 观测：固定 `X-Request-ID` 请求 429、缓存故障、400、正常分页。验证：响应头/响应体/访问日志/错误日志的 `request_id` 一致；429 记 warn；日志不含完整缓存内容、密码、token。
- [ ] 9.10 不适用项说明：分布式锁、MQ、跨实例缓存一致性、多机房、缓存预热、UV 去重。验证：在 `docs/test-report.md` 写明不适用原因与留待的迭代，不伪造 probe 结果。
- [ ] 9.11 更新 `docs/test-report.md` 新增迭代 3 一节，写入 9.1–9.10 的真实输出与已知边界。验证：报告中的命令与数字可复现。

## Workflow follow-up

- 代码与测试评审通过后运行 `openspec validate add-scale-and-query --strict`，归档并同步 `posts`、`comments`、`production-baseline` 三个主 spec。
- 归档后同步 README 的迭代状态与规格列表。
- 按用户要求提交、推送并开 PR。
