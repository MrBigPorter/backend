# Proposal

## Why

公开详情缓存未命中时，`repository.FindPublishedByID` 通过 GORM `Preload` 串行查询文章、作者、标签；依赖变慢时延迟叠加。迭代 7 第 2 项要求把相互独立的查询并发执行，并为聚合设置超时与取消传导。

## What Changes

- 新增 repository 方法：一条查询取「已发布文章 + 作者公开资料」，另一条查询取文章标签；保留现有错误语义（不存在返回 `ErrNotFound`）。
- 公开详情缓存未命中路径改用 `errgroup.WithContext` 并发执行上述两个查询，整体超时 300ms；任一必选查询失败或超时，取消另一个查询并返回错误。
- 提供通用的并发任务聚合函数，支持必选/可选任务：必选失败返回错误，可选失败保留零值不阻塞请求。
- 缓存命中路径、`singleflight` 合并、缓存回填、负缓存、浏览量计数与响应 12 字段契约不变；不新增配置和 API 字段。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `posts`: 新增「公开详情并发查询」需求，规定独立查询并发执行、300ms 超时、错误与 context 取消传导，以及可选依赖降级。

## Impact

- 代码：`service/post.go`、`service/detail_parallel.go`（新）、`repository/post.go`、相关 service/repository 测试。
- 文档：`docs/testing.md`、`docs/roadmap.md`。
- 不改 HTTP 响应字段、缓存键、数据库迁移、配置默认值或外部依赖（`golang.org/x/sync` 已在 `go.mod`）。
