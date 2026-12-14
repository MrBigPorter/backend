# tags Specification

## Purpose
让文章可以按主题打标签，并让所有访问者按标签浏览与筛选文章；标签按名字自动创建与复用，作为公开的归类数据存在。

## Requirements

### Requirement: 标签创建与复用

已登录用户创建或更新文章时 SHALL 可通过 `tags` 传入标签名；服务端 MUST 按归一化后的名字自动创建不存在的标签并复用已存在的标签，MUST NOT 要求调用方预先创建标签，也 MUST NOT 提供独立的标签创建接口。标签写入 MUST 与文章写入处于同一事务，任一步失败 MUST 回滚全部变更。

#### Scenario: 创建文章时自动新建标签
- **WHEN** 作者创建文章并提交 `tags: ["go", "并发"]`，两个标签均不存在
- **THEN** 返回 201，响应 `tags` 为 `["go", "并发"]`，`tags` 表中新增两行，`post_tags` 新增两条关联

#### Scenario: 复用已有标签
- **WHEN** 标签 `go` 已被其他文章使用，作者创建文章时再次提交 `tags: ["go"]`
- **THEN** 返回 201，`tags` 表不新增 `go` 行，新文章与同一 `tag_id` 建立关联

#### Scenario: 标签写入失败回滚文章
- **WHEN** 作者创建文章时标签写入失败
- **THEN** 返回 500、`code=50000`，文章与标签关联均不落库，不出现只有文章没有标签或只有标签没有文章的部分状态

### Requirement: 标签命名归一化

标签名 MUST 依次去除首尾空白、做 Unicode 小写化、把连续空白折叠为单个空格；归一化后 MUST 按字符（rune）计为 1–30 个字符，且 MUST NOT 包含 NUL 或控制字符。请求内的标签 MUST 按归一化结果去重，并保留首次出现的顺序。

#### Scenario: 首尾空白与大小写归一
- **WHEN** 作者提交 `tags: ["  Go  "]`
- **THEN** 返回 201，响应 `tags` 为 `["go"]`，数据库中标签名为 `go`

#### Scenario: 内部连续空白折叠
- **WHEN** 作者提交 `tags: ["web   backend"]`
- **THEN** 响应中的标签名为 `web backend`

#### Scenario: 空标签被拒绝
- **WHEN** 作者提交 `tags: [""]` 或 `tags: ["   "]`
- **THEN** 返回 400、`code=40000`，文章与标签均不写入

#### Scenario: 标签超长被拒绝
- **WHEN** 归一化后的标签名为 31 个字符，或超过 30 个字符
- **THEN** 返回 400、`code=40000`，文章与标签均不写入

#### Scenario: 控制字符被拒绝
- **WHEN** 标签名包含 NUL、换行或其他控制字符
- **THEN** 返回 400、`code=40000`，且不写入数据库

#### Scenario: 归一化后重复去重
- **WHEN** 作者提交 `tags: ["Go", "go", " GO "]`
- **THEN** 返回 201，响应 `tags` 为 `["go"]`，只建立一条关联

### Requirement: 每篇标签数量上限

每篇文章 MUST 最多关联 5 个标签，按归一化去重后的数量计算；超过 5 个 MUST 返回 400 与 `code=40001`，且 MUST NOT 写入文章或标签关联。

#### Scenario: 恰好五个标签
- **WHEN** 作者提交 5 个不同的标签名
- **THEN** 返回 201 或 200，文章关联 5 个标签

#### Scenario: 超过五个标签
- **WHEN** 作者提交 6 个不同的标签名
- **THEN** 返回 400、`code=40001`，文章与标签关联均不写入

#### Scenario: 重复名去重后不超限
- **WHEN** 作者提交 `tags: ["go", "Go", "go", "go", "go", "go"]`
- **THEN** 归一化去重后只有 1 个标签，请求成功

### Requirement: 标签列表

`GET /api/v1/tags` MUST 允许未登录访问，返回全部标签及每个标签关联的已发布且未软删除文章数；响应 MUST 为 `items` 数组，每项 MUST 含 `name` 与 `post_count`，按 `post_count` 倒序、同一计数按 `name` 升序排列；无标签时 MUST 返回 200 与 `items=[]`。

#### Scenario: 返回标签与文章数
- **WHEN** 标签 `go` 关联 3 篇已发布文章，标签 `redis` 关联 1 篇
- **THEN** 返回 200，`items` 首项为 `{"name":"go","post_count":3}`，其次为 `{"name":"redis","post_count":1}`

#### Scenario: 只统计公开可见文章
- **WHEN** 某标签只关联草稿与已软删除文章
- **THEN** 该标签的 `post_count` 为 0，标签本身仍出现在 `items` 中

#### Scenario: 标签列表为空
- **WHEN** 数据库中没有任何标签
- **THEN** 返回 200、`code=0`，`items` 为 `[]` 而不是 `null`

#### Scenario: 未登录访问标签列表
- **WHEN** 请求不带 `Authorization` 头
- **THEN** 返回 200，不返回 401

### Requirement: 按标签筛选文章

`GET /api/v1/posts?tag=` MUST 按归一化后的标签名精确匹配已发布且未软删除的文章，并 MUST 可与 `q`、`page`、`size` 组合；`total` MUST 使用同一筛选条件。`tag` 去除首尾空白后为空 MUST 视为未提供；非法标签（超长、含控制字符）MUST 返回 400 与 `code=40000`；没有匹配文章 MUST 返回 200、`items=[]` 与 `total=0`。

#### Scenario: 按标签筛选
- **WHEN** 存在 3 篇带 `go` 标签的已发布文章与 1 篇不带该标签的文章，请求 `GET /api/v1/posts?tag=go`
- **THEN** 返回 200，`total=3`，`items` 均带 `tags` 且包含 `go`

#### Scenario: 标签与搜索组合
- **WHEN** 请求 `GET /api/v1/posts?tag=go&q=并发&page=1&size=5`
- **THEN** 返回 200，只返回同时带 `go` 标签且标题匹配 `并发` 的文章，`total` 为同一条件下的总数

#### Scenario: 不存在的标签
- **WHEN** 请求 `tag=不存在的标签`
- **THEN** 返回 200、`items=[]`、`total=0`，不返回 404

#### Scenario: 非法标签参数
- **WHEN** `tag` 超过 30 个字符或包含控制字符
- **THEN** 返回 400、`code=40000`，且不查询文章

#### Scenario: 空标签参数视为未提供
- **WHEN** 请求 `GET /api/v1/posts?tag=%20%20`
- **THEN** 返回 200，按不带标签筛选处理

### Requirement: 标签生命周期

标签一旦创建 MUST NOT 通过公开接口删除或重命名；文章被软删除后其标签 MUST 不再计入标签列表与公开筛选结果，但标签与关联行 MUST 保留；文章被物理删除时其 `post_tags` 行 MUST 由外键级联删除，标签本身 MUST 保留。

#### Scenario: 软删除文章后标签不再计数
- **WHEN** 某标签只关联一篇已发布文章，该文章被作者软删除后请求 `GET /api/v1/tags`
- **THEN** 该标签仍存在，`post_count` 变为 0；公开列表按该标签筛选返回空

#### Scenario: 标签不随文章物理删除消失
- **WHEN** 文章被物理删除
- **THEN** 其 `post_tags` 行级联删除，`tags` 行保留

#### Scenario: 没有删除或重命名接口
- **WHEN** 客户端对 `/api/v1/tags` 发起 `POST`、`PUT` 或 `DELETE`
- **THEN** 返回 404 或 405，标签数据不变化

### Requirement: 标签数据公开与顺序

文章详情、列表、搜索与热门的 `tags` MUST 为字符串数组，并按标签名升序排列；没有标签 MUST 返回 `[]` 而不是 `null`；响应 MUST NOT 包含 `tag_id`、`post_id` 等标签内部字段。

#### Scenario: 详情与列表返回标签
- **WHEN** 请求带标签文章的公开详情或列表
- **THEN** 响应中的 `tags` 为标签名字符串数组，按升序排列

#### Scenario: 无标签返回空数组
- **WHEN** 文章没有关联任何标签
- **THEN** 响应中的 `tags` 为 `[]`，不是 `null`

#### Scenario: 不泄露关联表内部字段
- **WHEN** 任意文章响应包含标签
- **THEN** 不出现 `tag_id`、`post_id` 或 `post_tags` 等内部字段
