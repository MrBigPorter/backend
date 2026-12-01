# Spec Delta

## MODIFIED Requirements

### Requirement: 文章局部更新

作者 SHALL 通过 `PUT /api/v1/posts/:id` 局部更新自己的文章。请求体 MUST 至少包含 `title`、`content` 之一；提供的字段 MUST 非空。文章不存在 MUST 返回 404；存在但不是作者 MUST 返回 403。每次更新 MUST 只写入本次请求提供的字段；并发更新同一文章的不同字段 MUST NOT 互相覆盖。

#### Scenario: 只更新标题

- **WHEN** 作者提交 `{"title":"新标题"}`
- **THEN** 返回 200、`code=0`，标题更新，内容保持不变

#### Scenario: 只更新内容

- **WHEN** 作者提交 `{"content":"新内容"}`
- **THEN** 返回 200、`code=0`，内容更新，标题保持不变

#### Scenario: 并发更新不同字段

- **WHEN** 两个请求同时更新同一篇文章，一个只提交 `title`，另一个只提交 `content`，且两个请求都返回 200
- **THEN** 最终文章的标题与内容分别是两个请求提交的新值，不得有一个字段被旧值覆盖

#### Scenario: 两个字段都没传

- **WHEN** 作者提交 `{}`，或两个字段都为 `null`
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 提供的字段为空

- **WHEN** 作者提交 `{"title":"   "}` 或 `{"content":""}`
- **THEN** 返回 400、`code=40000`，且不修改数据

#### Scenario: 非作者更新

- **WHEN** 已登录用户不是文章作者
- **THEN** 返回 403、`code=40300`、message「无权限」，文章保持不变

#### Scenario: 更新不存在的文章

- **WHEN** 文章不存在，无论请求者是否为作者
- **THEN** 返回 404、`code=40400`，优先于作者判断

#### Scenario: 未登录更新

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`
