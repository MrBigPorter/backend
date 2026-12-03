# Spec Delta

## MODIFIED Requirements

### Requirement: 评论公开列表

`GET /api/v1/posts/:id/comments` MUST 允许未登录访问，只返回 `status=approved` 且未删除的评论，并按 `created_at` 升序、同一时间按 `id` 升序。接口 MUST 接受 `page` 与 `size`：`page` 默认 1、`size` 默认 10、`size` 上限 100，归一化与非法参数规则与文章分页一致。响应 MUST 使用 `items`、`page`、`size`、`total`、`total_pages`、`has_next` 六字段信封；`total` MUST 为该文章全部可见评论数，无评论时 `items` MUST 为 `[]`。目标文章不存在、为 `draft` 或已软删除 MUST 返回 404。

#### Scenario: 公开列表无需登录

- **WHEN** 未登录用户请求某已发布文章的评论列表
- **THEN** 返回 200、`code=0`，`items` 按创建先后排列

#### Scenario: 空列表

- **WHEN** 已发布文章没有任何可见评论
- **THEN** 返回 200，`items` 为 `[]` 而不是 `null`，`total=0`、`total_pages=0`

#### Scenario: 不返回待审核、已拒绝或已删除的评论

- **WHEN** 文章中同时存在 `pending`、`rejected`、已软删除和 `approved` 的评论
- **THEN** `items` 只包含 `approved` 且未删除的评论

#### Scenario: 公开列表忽略无效 token

- **WHEN** 请求评论列表时带上无效或已失效的 `Authorization` 头
- **THEN** 仍按公开接口返回 200，不返回 401

#### Scenario: 文章不存在

- **WHEN** 请求不存在文章的评论列表
- **THEN** 返回 404、`code=40400`、message「资源不存在」

#### Scenario: 文章是草稿或已软删除

- **WHEN** 请求 `draft` 或已软删除文章的评论列表
- **THEN** 返回 404、`code=40400`，不返回该文章的评论

#### Scenario: 文章 id 非法

- **WHEN** 路径中的文章 id 为 `0`、负数或非数字
- **THEN** 返回 400、`code=40000`

#### Scenario: 评论分页

- **WHEN** 某文章有 12 条可见评论，请求 `?page=2&size=10`
- **THEN** 返回 200，`items` 为第 11–12 条，`total=12`、`total_pages=2`、`has_next=false`

#### Scenario: 评论页越界

- **WHEN** 请求 `page=9&size=10`，实际只有 12 条评论
- **THEN** 返回 200，`items=[]`、`total=12`、`has_next=false`

#### Scenario: 评论分页参数归一化

- **WHEN** 请求 `?page=-1&size=500`
- **THEN** 返回 200，按 `page=1&size=100` 处理

#### Scenario: 评论分页参数非法

- **WHEN** `page=abc`、`size=1.5` 或数值溢出
- **THEN** 返回 400、`code=40000`，且不查询评论
