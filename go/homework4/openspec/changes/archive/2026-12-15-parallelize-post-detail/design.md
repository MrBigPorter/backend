# Design

## 现状

- 缓存命中：读快照后调用一次 `FindPublishedMeta`，一条 JOIN 取浏览量与作者资料，无需聚合。
- 缓存未命中：`singleflight` 内调用 `FindPublishedByID`，GORM `Preload("User")`、`Preload("Tags")` 串行发出多条 SQL。
- `golang.org/x/sync` 已在依赖中，可直接使用 `errgroup`。

## 设计

### 1. 通用并发任务聚合

新增 `service/detail_parallel.go`：

```go
const detailQueryTimeout = 300 * time.Millisecond

type parallelTask struct {
	optional bool
	run      func(context.Context) error
}

func runParallelTasks(ctx context.Context, timeout time.Duration, tasks ...parallelTask) error
```

- 用 `context.WithTimeout(ctx, timeout)` 包住父 context，再交给 `errgroup.WithContext`。
- 每个任务一个 goroutine；必选任务返回错误时 `errgroup` 取消其余任务并让 `Wait` 返回该错误；可选任务错误被吞掉并返回 nil，保持零值结果。
- 超时或上游取消时所有任务都通过同一个 `ctx` 收到取消信号。

### 2. repository 拆分

- `FindPublishedWithAuthor(ctx, id)`：一条 JOIN 查询已发布未删除文章与作者公开字段，返回带 `User` 的 `*models.Post`；不存在/草稿/已删返回 `ErrNotFound`。
- `FindPostTags(ctx, postID)`：查询文章标签并返回 `[]models.Tag`；无标签返回空切片。
- 现有 `FindPublishedByID` 保留给未改路径/测试使用，不强行改动其他入口。

### 3. 公开详情未命中路径

`PostService.Get` 的 `singleflight` 闭包内：

1. 启动两个必选任务：查文章+作者、查标签。
2. 用 `runParallelTasks(ctx, detailQueryTimeout, ...)` 等待。
3. 成功后把 `tags` 赋给 `post.Tags`，继续原有负缓存/回填逻辑。
4. 失败时保持原有错误映射：`ErrNotFound` 写负缓存并返回 `ErrPostNotFound`；其他错误返回给上层。

缓存命中、`applyViewCount`、响应字段均不改。

## 取舍

- 超时固定 300ms，不新增配置项，保证验收口径明确；后续有需要再做成配置。
- 两个生产查询都按必选处理，避免标签缺失破坏响应契约；可选降级能力通过通用函数测试覆盖，供未来真正可选依赖使用。
