# posts Specification

## Purpose
让已登录用户创建、修改和删除自己的文章，让所有访问者查看文章列表与详情，并为后续评论、标签、分页提供稳定的文章契约。

## Requirements

### Requirement: 文章创建

已登录用户 SHALL 通过 `POST /api/v1/posts` 创建文章；请求体 MUST 含 `title` 与 `content`，作者 MUST 取自鉴权上下文，MUST NOT 接受请求体中的 `user_id`。成功后 MUST 返回 201 与完整文章视图。

#### Scenario: 创建成功

- **WHEN** 已登录用户提交 `{"title":"第一篇","content":"hello"}`
- **THEN** 返回 201、`code=0`，data 中 `user_id` 为当前登录用户，`username` 为其用户名

#### Scenario: 请求体伪造 user_id

- **WHEN** 已登录用户提交的请求体额外包含 `{"user_id":999}`
- **THEN** 该字段被忽略，文章作者仍是 token 对应的用户

#### Scenario: 未登录创建

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`、message「登录已失效，请重新登录」，且不写入数据库

#### Scenario: 标题为空或超长

- **WHEN** `title` 为空白、超过 200 个字符，或缺失
- **THEN** 返回 400、`code=40000`，且不写入数据库

#### Scenario: 内容为空

- **WHEN** `content` 为空白或缺失
- **THEN** 返回 400、`code=40000`，且不写入数据库

#### Scenario: 请求体不是合法 JSON

- **WHEN** 请求体为 `not-json` 或字段类型错误
- **THEN** 返回 400、`code=40000`

### Requirement: 文章公开读取

`GET /api/v1/posts` 与 `GET /api/v1/posts/:id` MUST 允许未登录访问。列表 MUST 按 `created_at` 倒序、同一时间按 `id` 倒序；无数据时 MUST 返回 `[]`。详情不存在 MUST 返回 404。

#### Scenario: 列表公开且按时间倒序

- **WHEN** 未登录用户请求 `GET /api/v1/posts`
- **THEN** 返回 200、`code=0`，data 为数组，最新创建的文章排在最前

#### Scenario: 空列表

- **WHEN** 数据库中没有文章
- **THEN** 返回 200，data 为 `[]` 而不是 `null`

#### Scenario: 公开接口忽略无效 token

- **WHEN** 请求 `GET /api/v1/posts` 时带上无效或已失效的 `Authorization` 头
- **THEN** 仍按公开接口返回 200，不因 token 无效而返回 401

#### Scenario: 查看详情

- **WHEN** 未登录用户请求存在的文章 `GET /api/v1/posts/1`
- **THEN** 返回 200、`code=0`，data 含文章内容与作者信息

#### Scenario: 文章不存在

- **WHEN** 请求 `GET /api/v1/posts/:id`，对应文章不存在
- **THEN** 返回 404、`code=40400`、message「资源不存在」

#### Scenario: 文章 id 非法

- **WHEN** `:id` 为 `0`、负数或非数字
- **THEN** 返回 400、`code=40000`，且不查询数据库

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

### Requirement: 文章删除

作者 SHALL 通过 `DELETE /api/v1/posts/:id` 删除自己的文章。成功 MUST 返回 200 与统一成功结构。文章不存在或已被删除 MUST 返回 404；存在但不是作者 MUST 返回 403。

#### Scenario: 删除成功

- **WHEN** 作者删除自己的文章
- **THEN** 返回 200、`code=0`，随后详情与列表都不再包含该文章

#### Scenario: 重复删除

- **WHEN** 作者再次删除同一篇文章
- **THEN** 返回 404、`code=40400`

#### Scenario: 非作者删除

- **WHEN** 已登录用户不是文章作者
- **THEN** 返回 403、`code=40300`，文章保持不变

#### Scenario: 未登录删除

- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 401、`code=40100`

### Requirement: 文章响应契约

文章响应 MUST 只包含 `id`、`title`、`content`、`user_id`、`username`、`created_at`、`updated_at`，MUST NOT 包含密码、`token_version` 等内部字段。创建用 201，列表、详情、更新、删除成功用 200。

#### Scenario: 响应字段固定

- **WHEN** 任一文章接口成功返回
- **THEN** data 的字段集合与上述七个字段一致，`username` 为作者归一化后的用户名

#### Scenario: 不泄露关联用户内部字段

- **WHEN** 响应包含作者信息
- **THEN** 只出现 `user_id` 与 `username`，不出现 `email`、`password`、`token_version`

### Requirement: 文章输入校验

`title` MUST 去除首尾空白后按字符（rune）计为 1–200；`content` MUST 去除首尾空白后非空，入库与响应 MUST 保留原文（不 trim）。校验失败 MUST 返回 400，且不写入数据库。

#### Scenario: 标题按字符计数

- **WHEN** 标题为 200 个字符（含 emoji 或中文）
- **THEN** 返回成功；201 个字符则返回 400

#### Scenario: 标题首尾空白被去除

- **WHEN** 提交 `title` 为 `"  标题  "`
- **THEN** 响应中的标题为 `"标题"`

#### Scenario: 内容保留原文

- **WHEN** 提交 `content` 为 `"  第一行\n第二行  "`
- **THEN** 响应中的内容与提交值完全一致

### Requirement: 文章鉴权与旧 token

写接口 MUST 经过与 `user-auth` 相同的鉴权：合法 token 放行并把身份注入上下文；token 缺失、无效、过期或版本失效 MUST 返回 401；鉴权时数据库故障 MUST 返回 503 与 `code=50301`。

#### Scenario: 再次登录后旧 token 被拒绝

- **WHEN** 用户用旧 token 调用 `POST /api/v1/posts`，期间已再次登录
- **THEN** 返回 401、`code=40100`、message「登录已失效，请重新登录」

#### Scenario: 新 token 可写

- **WHEN** 用户使用最新一次登录得到的 token
- **THEN** 写接口正常放行

### Requirement: 文章异常处理

数据库查询或写入失败 MUST 返回 500、`code=50000`，响应 MUST NOT 包含 SQL 或内部错误细节；细节只进日志。

#### Scenario: 数据库不可用

- **WHEN** 创建、更新或删除时数据库连接不可用
- **THEN** 返回 500、`code=50000`、message「服务器内部错误」
