# Design

## Context

动机见 `proposal.md`；行为契约见三份 delta spec。影响本设计取舍的现状：

- 迭代 2 只完成了规划，代码与 `000004_post_lifecycle` 尚未落地。`posts` 目前没有 `status`、`view_count`、`deleted_at`；本设计以迭代 2 完成后的结构为前提，实施前 `make migrate-version` 必须为 4。
- `migrations/embed.go:33-35` 使用 `MultiStatementEnabled: true`，迁移语句逐条执行、不包在显式事务里，这是 `CREATE INDEX CONCURRENTLY` 可用的前提。
- 测试按包使用独立 schema 并设置 `search_path`；扩展安装在 `public`，因此索引 opclass 必须写成 `public.gin_trgm_ops`。
- 列表当前无分页、无搜索；`limit` 参数无效。`repository/post.go` 的查询没有 count 概念，`Preload("User")` 读取整行用户。
- 迭代 2 的浏览量是「进程内 pending + 5s 批量落库」，响应值为 `DB 值 + Pending`；缓存设计必须不破坏这个语义。
- 项目没有 Redis；`docker-compose.yml` 只有 PostgreSQL。

## Goals / Non-Goals

**Goals:**

- 列表、搜索、热门、评论分页都有明确上限与稳定排序，响应结构统一且可预测。
- 搜索只依赖 PostgreSQL，不引入搜索引擎；通配符与注入串按字面量处理。
- Redis 只做文章详情的加速层，任何缓存故障都不改变 API 语义。
- 限流是进程内、按 IP、可关闭的，不影响现有受保护写接口与测试。
- 迁移可在线执行，失败可恢复，回退不破坏已有数据。

**Non-Goals:**

- 游标分页、无限滚动、跨页一致性快照。
- 全文检索（`tsvector`）、搜索高亮、拼写纠错、按正文搜索。
- 分布式限流、跨实例共享配额、按用户限流。
- 多实例共享缓存失效广播、缓存预热、缓存击穿保护（singleflight）。
- 热门时间窗口、趋势算法、去重 UV。

## Decisions

### 1. offset 分页，`page`/`size` 归一化后再进 SQL

`page` 默认 1、`size` 默认 10、`size` 上限 100；解析用 `strconv.ParseInt`，非整数或溢出直接 400/40000，不进入 repository。归一化后 `offset=(page-1)*size`。

- 选 offset 是因为 API 简单、可以直接展示总页数，符合本项目「教学 + 小规模」定位。
- 备选 cursor 分页在深翻页更稳，但需要不透明游标、无法给 `total_pages`，与已确认的六字段信封冲突。
- 深分页的代价用 `page ≤ 1000000` 截断兜底；10 万数据下记录耗时，作为迭代 7 的输入，不在本轮换 cursor。
- `total_pages = ceil(total/size)`，`total=0` 时为 0；`has_next = page*size < total`。页越界返回空 `items` 而不是 404，避免分页竞态下客户端报错。

### 2. 六字段信封 + 列表去正文，接受 BREAKING

公开列表、作者列表、搜索、评论统一返回 `{items,page,size,total,total_pages,has_next}`；热门使用 `{items,limit}`。列表项用独立 DTO，只映射八个字段，不序列化 `content`。

- 裸数组无法携带总数；HTTP 头传总数会让客户端和日志都难用。
- 列表去正文把 1000 条响应从约 2.2 MB 降到约 100 KB 量级，是本次最直接的容量收益。
- 备选「保留 `content` 只加分页」会让首页仍然传输全部正文，不符合迭代目标。
- 详情、创建、更新、发布、作者详情仍是九字段；作者列表与公开列表共用八字段摘要 DTO，用两个 DTO 明确区分，避免列表泄漏正文。
- 作者列表复用同一套 `page`/`size` 与 `total` 计算，只是过滤条件换成 `user_id`；索引 `(user_id, created_at DESC, id DESC) WHERE deleted_at IS NULL` 已在迭代 2 建好。

### 3. 标题搜索用 `pg_trgm` + `ILIKE`，应用层转义

SQL 固定为 `title ILIKE $1 ESCAPE '\'`，参数是 Go 侧转义后的 `%...%`：先替换 `\` → `\\`、`%` → `\%`、`_` → `\_`，再包首尾 `%`。只搜 `title`，大小写不敏感由 `ILIKE` 提供。

- 备选 `to_tsvector` 全文检索：对中文分词不友好，且改变了「子串匹配」的语义。
- 备选 `similarity()`：需要阈值调参，结果不再是「包含」。
- GIN trigram 对 1–2 个字符的查询帮助有限，可能退化为扫描；10 万行下实测可接受，若不可接受再考虑最小长度限制（会改 spec，故本轮不做）。
- 迁移里写 `public.gin_trgm_ops`，避免测试 schema 的 `search_path` 找不到 opclass。

### 4. 热门用独立端点，不做时间窗口

`GET /api/v1/posts/hot?limit=` 直接 `ORDER BY view_count DESC, id DESC LIMIT ?`，过滤已发布未删除；部分索引 `(view_count DESC, id DESC) WHERE status='published' AND deleted_at IS NULL` 覆盖。

- 备选在列表上加 `sort=hot`：会让分页、搜索、排序三个维度耦合，缓存与索引也复杂。
- `view_count` 本身是 5s 批量落库的近似值，所以热门排名最多滞后一个 flush 周期；文档写明「近似排名」，不引入实时计数器。
- 时间窗口（如 7 天热榜）需要额外的时间列与索引，留到有产品需求时做。

### 5. 评论分页复用同一套分页规则

先 `FindPublishedByID` 判断文章可见性（草稿/已删/不存在一律 404），再执行 count + 分页；排序保持 `created_at ASC, id ASC`。索引 `(post_id, status, created_at, id) WHERE deleted_at IS NULL` 同时服务 count 与分页。

- 先判文章再分页，保证「文章不可见」与「评论为空」不会混淆。
- 评论 DTO 不变，只把外层换成 `pageResponse[commentResponse]`。

### 6. Redis cache-aside，只缓存公开详情

`pkg/cache` 定义最小接口 `Get/Set/Del/Close`，`Redis` 与 `Noop` 两个实现；`REDIS_ADDR` 为空时注入 `Noop`。只缓存 `GET /posts/:id` 的成功快照，key `blog:v1:post:detail:{id}`；404 用 `blog:v1:post:miss:{id}`，TTL 10s。

- 写路径：`Update`、`Publish`、`Delete` 成功后删除 detail 与 miss key；`Create` 不失效（新 id 没有旧缓存）；`view_count` 落库不失效。
- 读路径：miss → 查库 → 命中可见文章则 `Set` 快照；不可见则 `Set` miss key 后返回 404。
- 缓存只存 8 个静态字段（不含 `view_count`）。命中时仍执行 `counter.Inc`，并额外查一次 `SELECT view_count FROM posts WHERE id=? AND status='published' AND deleted_at IS NULL`，响应值为「DB 值 + Pending」。这样避免「缓存快照落后于 flush 导致响应浏览量回退」，代价是命中时多一条主键查询（仍省掉用户 join 与正文行读取）。
- 备选把 `view_count` 放进快照：flush 后快照仍旧值，响应会倒退，否决。备选 flush 后删缓存：热点文章每 5s 失效一次，缓存几乎无用，否决。
- TTL 60s + 0–15s 随机抖动，防止同一批 key 同时过期；负缓存 10s 限制穿透。
- 任何缓存错误（超时、连接失败、反序列化失败）都按 miss 处理：查库并返回，不返回 5xx；写缓存失败只记日志。
- 不直接序列化 GORM model，使用专用 JSON 快照，避免 `User` 内部字段或 `deleted_at` 泄漏。

### 7. Redis 客户端：短超时、零重试、故障不阻塞

`go-redis/v9` 配置 `DialTimeout/ReadTimeout/WriteTimeout` 在 50ms 量级、`MaxRetries=0`、连接池有上限；启动 `Ping` 失败只 warn，不阻止启动。Redis 故障时每个请求最多多付一次短超时，随后走 DB。

- 备选引入熔断器：需要额外依赖与状态机，本轮用短超时 + 降级已足够。
- 备选 Ping 失败就切 `Noop`：实现简单，但 Redis 恢复后必须重启；保留客户端更适合本地开发。
- 不缓存列表/搜索/热门：查询条件组合多、失效面大，收益不如详情明确。

### 8. 限流：`x/time/rate` + 按 IP 的 map，进程内

`middleware/ratelimit.go` 维护 `map[string]*rate.Limiter` + `sync.Mutex`，键为 `c.ClientIP()`；默认 10 rps、burst 20，可配置。用 `Reserve()` 判断并在拒绝时计算 `Retry-After`（向上取整，最小 1 秒）。每 10 分钟清理空闲超过 `RateLimitIdleSeconds` 的条目；`Close()` 停止清理 goroutine。

- 只挂在公开读接口与 `login`/`register`；`/healthz` 与 `OPTIONS` 直接放行；受保护写接口不挂。与已确认的范围一致。
- 测试默认关闭（或在构造 router 时不注入），避免多个用例共享 `127.0.0.1` 互相打满；限流用例单独构造 limiter。
- `ClientIP()` 依赖 Gin 的 trusted proxies 配置；部署在反向代理后必须正确设置，否则所有用户共享代理 IP。文档写明，代码不擅自信任全部代理。
- 备选 Redis 令牌桶：能跨实例，但引入网络依赖，限流中间件在 Redis 故障时还要决定 fail-open/closed，超出本轮范围。

### 9. 迁移 000005：扩展与 `CONCURRENTLY` 索引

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

- 逐条执行由 `MultiStatementEnabled: true` 保证；`CREATE INDEX CONCURRENTLY` 不能在事务块内运行。
- `CONCURRENTLY` 失败会留下 `indisvalid=false` 的索引。恢复步骤：`DROP INDEX CONCURRENTLY` → `migrate force 4` → 重新 `up`；写入 `docs/runbook.md`。
- down 用普通 `DROP INDEX IF EXISTS`，不删除 `pg_trgm`（其他查询可能依赖，且扩展删除需要更高权限）。
- 迁移测试在 10 万行数据上执行 `up`，并断言三个索引 `indisvalid=true`、版本 4→5、down 后索引消失而扩展保留。

### 10. 配置与装配

新增配置项（环境变量同名大写）：`REDIS_ADDR`（空 = Noop）、`REDIS_PASSWORD`、`REDIS_DB`、`CACHE_TTL_SECONDS`（默认 60）、`RATE_LIMIT_ENABLED`（默认 true，测试关闭）、`RATE_LIMIT_RPS`（10）、`RATE_LIMIT_BURST`（20）、`RATE_LIMIT_IDLE_SECONDS`（600）。

装配顺序：db → redis（Ping 失败 warn）→ cache → limiter → repository → service（注入 cache）→ handler → router。关闭顺序：HTTP `Shutdown` → 日志 drain → counter `FlushAll` → limiter `Close` → cache `Close` → `sqlDB.Close()`。

- 关闭顺序保证在途请求仍能读写缓存与数据库，之后才释放依赖。
- 限流与缓存都实现 `Close()`，重复调用必须安全（测试会覆盖）。

### 11. 详情拦截层与布隆过滤器（6.11）

公开详情是最容易被随机 ID 穿透的入口。单靠缓存与负缓存只能挡住「同一个不存在的 ID 重复访问」，挡不住「每个请求换一个不存在的 ID」。本节先给出企业级参考分层，再说明本项目做到哪几层，最后展开 6.11 的布隆过滤器。

**企业级参考分层（8 层）**：

| 层 | 位置 | 挡什么 | 典型手段 |
|---|---|---|---|
| L1 | 边缘 / 网关 | 流量洪峰、恶意来源 | WAF、CDN、网关限流、IP 黑名单 |
| L2 | 传输层 | 慢连接、超大请求 | `ReadHeaderTimeout`、`ReadTimeout`、`WriteTimeout`、请求体上限 |
| L3 | 认证授权 | 未登录、越权 | JWT、角色校验、资源归属校验 |
| L4 | 参数校验 | 非法 ID、超长字符串 | 类型/范围/长度校验，ID 上限 |
| L5 | 应用限流 | 单 IP / 单账号高频 | 令牌桶、`Retry-After`、429 |
| L6 | 存在性与缓存 | 不存在的 ID、热点重复读 | 布隆过滤器 → 详情缓存 → 负缓存 → TTL 抖动 |
| L7 | 并发回源 | 缓存失效瞬间的并发穿透 | singleflight、分布式锁、逻辑过期 |
| L8 | 数据访问 | 慢查询、连接耗尽 | 连接池上限、索引、查询超时、熔断 |

可观测性（日志、指标、追踪）不单独成层，横切所有层。

**排序原则**：

- 越便宜越靠前：内存判断先于网络，网络先于数据库。
- 每层回答不同问题：布隆回答「有没有可能」，缓存回答「最近读过没有」，singleflight 回答「是否已有同 key 在查」。
- 失败方向必须安全：存在性过滤只能「放行 + 多查一次」，不能「误拒真实文章」。

**本项目最终 7 层（代码内 L2–L8）**：

| 层 | 状态 | 落点 |
|---|---|---|
| L2 传输与超时 | 已有 | `http.Server` 超时、BodyLimit、Timeout 中间件 |
| L3 认证授权 | 已有 | JWT + `RequireAuth` + 作者归属校验 |
| L4 参数校验 | 部分 | `Atoi` + `id <= 0` 返回 400；尚无 ID 上限 |
| L5 应用限流 | 待做 | 任务 7.x，`middleware/ratelimit.go` |
| L6 存在性与缓存 | 部分 | 详情缓存/负缓存/抖动已完成（6.5–6.7）；布隆过滤器 6.11 |
| L7 并发回源 | 待做 | singleflight，任务 6.10 |
| L8 数据访问 | 已有 | 连接池上限、版本化索引、迁移 |

**布隆过滤器设计（6.11）**：

- `pkg/bloom` 包装 `github.com/bits-and-blooms/bloom/v3`，暴露线程安全的 `New(n uint, p float64)`、`Add(id uint)`、`Test(id uint) bool`。
- 启动时 `repository.ListPublishedIDs` 全量载入已发布且未删除的 ID；加载失败只 `warn`，过滤器置空，服务照常启动。
- `PostService.Get` 在读写缓存之前先 `Test`：`false` 直接 `ErrPostNotFound`；`true` 继续缓存 → 负缓存 → 数据库。过滤器为 nil 时整段跳过。
- `Create` 以 `published` 成功、`Publish` 的「更新成功」「已是发布态」「并发已发布」三个成功分支都 `Add`；草稿不加入。
- 删除不删位（布隆不支持删除）：残留位只会让已删文章多查一次库，最终仍由数据库返回 404。
- 误判率默认 1%。内存量级：1 万 ID ≈ 117KB，100 万 ≈ 1.2MB，1000 万 ≈ 12MB。
- 多实例边界：本实例看不到其他实例的发布事件，会把新文章误判为不存在。因此该过滤器**只在单实例部署启用**；多实例要么关闭，要么后续引入跨实例事件/定期重建，本轮不做。

**暂缓方案**：

| 方案 | 适用场景 | 本轮不做原因 |
|---|---|---|
| 分布式锁（Redis） | 多实例共享回源 | 多一次网络往返与锁失效处理，singleflight 已够单实例 |
| 逻辑过期 | 热点 key 永不过期、异步刷新 | 需要后台刷新与一致性窗口，复杂度高 |
| 熔断 | 下游持续故障时快速失败 | 当前依赖只有 DB/Redis，已有超时与降级 |
| 布隆自动重建 | 长时间运行后误判率上升 | 单实例重启即重建，本轮先手动 |
| 边缘 WAF / CDN | 公网大流量 | 属部署层，不在应用代码范围 |

**现状**：`pkg/bloom` 与 service 的测试已写好（`TestBloomNoFalseNegative`、`TestBloomFalsePositiveRate`、`TestBloomConcurrent`、`TestBloomEmpty`、`TestGetFilterRejectsMissingID`、`TestGetFilterStalePositiveFallsThrough`、`TestPublishAddsToFilter`、`TestCreatePublishedAddsToFilter`、`TestDraftCreateDoesNotAddToFilter`），实现待做，当前为红。

## Risks / Trade-offs

- **BREAKING 响应结构** → 客户端与既有测试会失败。`docs/api.md` 标 BREAKING，迁移指南给出旧/新结构；先改测试 helper，再改实现。
- **深分页慢** → offset 在百万级页会扫描大量行。本迭代用 `page` 截断与 10 万行 benchmark 记录边界，游标分页留待后续。
- **搜索结果退化** → 1–2 字符查询可能不走 trigram 索引。10 万行实测；若超预算，后续迭代再讨论最小长度或其它索引。
- **缓存与 flush 的浏览量一致性问题** → 快照不含 `view_count`，命中时读一次 DB 计数，避免响应回退。
- **写后失效失败** → Redis 删除失败会留下旧快照，最长 75s。记录 warn；TTL 是最后兜底，不把缓存当作强一致存储。
- **负缓存掩盖新建/发布** → `Publish`/`Create` 后删除 miss key；负缓存 TTL 仅 10s，最坏情况短暂 404。
- **布隆误判** → 只放行，多查一次库，不影响正确性；误判率按 1% 设计，测试断言 ≤2%。
- **布隆删除残留** → 位不可删除，已删文章仍可能被判为存在；只会多查一次库，不会返回 200。
- **布隆多实例不一致** → 其他实例发布后本实例可能误拒真实文章；仅在单实例部署启用，多实例必须关闭或引入跨实例同步。
- **启动全量载入** → 大表加载慢且占内存；失败只 warn 并降级为不过滤，不阻塞启动。
- **NAT/代理后共享 IP** → 限流可能误伤同一出口的用户。配额可配置，文档要求正确配置 trusted proxies；不做按用户限流。
- **多实例限流不共享** → 每个实例独立计算，总配额是实例数倍。非目标，文档写明。
- **迁移失败留下 invalid 索引** → runbook 提供 `DROP INDEX CONCURRENTLY` + `force 4` + 重跑；迁移测试覆盖 `indisvalid`。
- **扩展权限** → 部分托管数据库不允许 `CREATE EXTENSION`。部署文档要求预装 `pg_trgm` 或由 DBA 执行；应用不自动重试。
- **测试受 Redis/限流影响** → 缓存测试注入 fake/Noop，限流测试单独构造；默认测试不依赖 Redis 容器。
- **总数字段成本** → 每次分页多一条 count 查询。10 万行可接受；列表结果与 count 在不同事务中可能短暂不一致，文档声明为最终一致。

## Migration Plan

1. 确认迭代 2 已上线，`make migrate-version` 为 4；备份测试库。
2. 在空库与 10 万行测试库分别执行 `up`，检查三个索引 `indisvalid=true`、版本为 5。
3. 与应用一起发布；启动时 Redis Ping 失败只 warn，限流默认开启。
4. 回滚：`down 1` 删除索引，保留扩展与数据；若索引创建中断，先按 runbook 清理 invalid 索引再回退。
5. 验证顺序：空库全量 up → 10 万行 up → down 1 → up，结构一致。
