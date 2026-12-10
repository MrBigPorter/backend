# Spec Delta

## MODIFIED Requirements

### Requirement: 展示型用户数据最小暴露

文章、评论等展示查询 MUST 只加载用户的公开字段（`id`、`username`、`nickname`、`avatar_url`），MUST NOT 加载 `email`、`password`、`token_version`、`role`、`avatar_file_id`、`email_verified_at` 等内部字段。验证 token 表 MUST NOT 参与任何展示查询。未来响应需要更多公开字段时，MUST 显式扩展公开投影，而不是退化为整行读取。

#### Scenario: 文章列表只加载公开字段

- **WHEN** 客户端请求文章列表或文章详情
- **THEN** 响应中的作者只包含 `id`、`username`、`nickname`、`avatar_url`，用户表查询 MUST NOT 选择 `email`、`password`、`token_version`、`role`、`avatar_file_id` 或 `email_verified_at`

#### Scenario: 评论列表只加载公开字段

- **WHEN** 客户端请求某篇文章的评论列表
- **THEN** 响应中的评论作者只包含 `id`、`username`、`nickname`、`avatar_url`，用户表查询 MUST NOT 选择 `email`、`password`、`token_version`、`role`、`avatar_file_id` 或 `email_verified_at`

#### Scenario: 昵称与头像属于公开字段

- **WHEN** 用户设置了昵称与头像
- **THEN** 文章与评论的公开响应可以包含 `nickname`、`avatar_url`，但不得包含 `avatar_file_id`、`role` 或 `email_verified_at`

### Requirement: 敏感用户字段不参与序列化

`User` 的 `password`、`token_version`、`avatar_file_id` 与 `email_verified_at` MUST NOT 出现在任何 JSON 响应中；即使未来某处直接序列化用户模型，JSON 也必须省略这些字段。验证 token 的明文与哈希 MUST NOT 出现在任何 JSON 响应、错误信息或日志中。`role` MUST NOT 出现在文章或评论的公开作者投影中，但 MAY 出现在用户读取自己的 `/users/me` 资料中。展示型接口 MUST 使用专用 DTO 或 `UserPublic` 投影，不得直接序列化整行用户。

#### Scenario: 直接序列化用户模型

- **WHEN** `models.User` 被 `json.Marshal` 序列化
- **THEN** 结果 MUST NOT 包含 `password`、`token_version`、`role`、`avatar_file_id` 或 `email_verified_at` 字段

#### Scenario: 公开响应不泄露内部字段

- **WHEN** 文章或评论接口返回作者信息
- **THEN** 响应中不出现 `password`、`token_version`、`role`、`avatar_file_id`、`email_verified_at` 或 `deleted_at`

#### Scenario: 本人资料可以包含角色

- **WHEN** 用户请求 `GET /api/v1/users/me`
- **THEN** 响应可以包含自己的 `role`，但不得包含 `password`、`token_version`、`avatar_file_id` 或 `email_verified_at`

#### Scenario: 验证响应不泄露 token

- **WHEN** 调用验证邮箱或重发验证邮件接口
- **THEN** 响应与错误信息中不出现明文 token、token 哈希或验证链接
