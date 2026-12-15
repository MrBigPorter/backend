# Proposal

## Why

文章详情每次访问都在内存累加浏览量，再由 ticker 每 5 秒批量落库；但当前 `pkg/counter.Counter.Inc` 从查 map 到 `atomic.Add(1)` 全程持有全局写锁，同一篇热帖的并发浏览仍然排队过同一把锁，且每篇文章只有一个 `atomic.Int64`。迭代 7 第 1 项要求把热帖阅读计数从「能跑」加固到高并发不丢、写库不放大。

## What Changes

- 每篇文章的待落库计数由单个 `atomic.Int64` 改为固定 16 个分片 `atomic.Int64`，`Inc` 随机选择分片累加，`Pending`/`TakeBatch` 汇总全部 16 片。
- `Inc` 查已有文章改用读锁，只有首次插入 map 才升级写锁并二次检查；`TakeBatch` 仍在写锁内取走并清空，保证与并发 `Inc` 不丢计数。
- 保持现有对外接口、配置项、5 秒 ticker 落库、失败整批回加、停机 `FlushAllViews`、软删跳过行为不变。
- 补充测试：1 万个 goroutine 并发对同一篇文章 +1 精确、并发 `Inc` 与 `TakeBatch` 分批取走无丢失、批量落库调用次数与浏览量请求数解耦。

## Capabilities

### New Capabilities

无。

### Modified Capabilities

- `posts`: 修改「文章浏览量」需求，明确高并发下计数精确、进程内分片聚合与批量写入不随请求数线性增长。

## Impact

- 代码：`pkg/counter/counter.go`、`pkg/counter/counter_test.go`、`service/post_views_test.go`（可能补充批量写库断言）。
- 文档：`docs/testing.md`、`docs/roadmap.md`（第 1 项状态）。
- 不改 HTTP API、数据库表结构、配置默认值、路由、依赖或部署文件。
