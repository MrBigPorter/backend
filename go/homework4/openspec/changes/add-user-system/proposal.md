# Proposal

## Why

迭代 0–1 已有注册、登录、文章和评论，但用户只有账号标识：无法设置昵称与头像，无法修改密码，也没有任何角色区分。评论创建仍直接写成 `approved`，`pending` 状态从未被真正使用，管理员既看不到待审核队列，也无法处理违规内容；管理员同样无法更新或删除他人文章。迭代 4 补齐用户资料、角色授权与评论审核，让「用户体系」从能登录变成可运营。

## What Changes

- `users` 增加 `nickname`、`avatar_url`、`avatar_key`、`role`、`password_updated_at`；昵称回填为 username 并设为 NOT NULL，角色只允许 `user`/`admin`，默认 `user`。
- 新增个人资料接口：`GET /api/v1/users/me`、`PUT /api/v1/users/me`、`PUT /api/v1/users/me/password`。
- 新增头像上传/删除：`PUT /api/v1/users/me/avatar`、`DELETE /api/v1/users/me/avatar`；文件上限 512 KiB，只接受 JPEG/PNG，存储到 S3/MinIO，响应使用 `avatar_url`。
- 角色由数据库作为唯一事实源，`RequireAuth` 每次鉴权读取 role，JWT 不新增 role claim；降权/升权在下一次请求立即生效。
- 新增 `RequireAdmin` 与 `/api/v1/admin` 路由组；admin 可更新、删除任意文章（仍遵守文章存在性、软删与可见性规则）。
- 新评论默认 `pending`，公开列表仍只返回 `approved`；新增管理员待审核队列与 approve/reject 状态机，重复审核返回 409。
- 文章/评论的公开作者字段增加 `nickname`、`avatar_url`；评论响应增加 `status`（作者可看到自己的 pending）。
- 新增 `migrations/000006_user_profile`：资料列、role CHECK、小写邮箱唯一索引、pending 审核队列部分索引。
- **BREAKING**：评论响应从六字段扩为九字段并包含 `status`；文章详情/列表与评论的作者字段增加 `nickname`、`avatar_url`；用户注册/登录响应从四字段扩为八字段。依赖精确字段集合的客户端和测试需要同步。
- **硬前置**：迭代 2 的 `000004_post_lifecycle` 与迭代 3 的 `000005_query_indexes` 必须先落地；实施第一步 `make migrate-version` 必须为 5，审核队列分页复用迭代 3 的 `pkg/pagination` 与六字段信封。

## Capabilities

### New Capabilities

- `user-profile`: 个人资料读取/更新、头像上传与删除、修改密码、角色（user/admin）与管理员授权。
- `comment-moderation`: 管理员待审核评论队列、approve/reject 状态机、重复审核冲突与审核数据边界。

### Modified Capabilities

- `user-auth`: 注册昵称默认 username；注册与登录返回扩展后的用户视图；受保护接口鉴权注入数据库 role。
- `posts`: 作者公开字段增加昵称/头像；admin 可更新、删除任意文章；文章响应契约扩展。
- `comments`: 新评论默认 pending；评论响应字段扩展并暴露 status。
- `user-data-access`: 展示型公开投影扩展到昵称/头像；密码改密路径可读哈希；role 与 avatar_key 不参与序列化。

## Impact

- 代码：`models`、`repository/user.go`、`repository/comment.go`、`repository/post.go`、`service/auth.go`、`service/comment.go`、`service/post.go`、新增 `service/user.go`、`handlers`、`middleware/auth.go`、新增 `middleware/admin.go`、`router`、`main.go`、`config`、新增 `pkg/storage`。
- 数据库：`000006_user_profile`；`users` 新增五列与角色约束；邮箱唯一性改为 `lower(email)`；`comments` 新增 pending 队列索引。
- 依赖：AWS SDK for Go v2（S3）；`docker-compose.yml` 增加 MinIO；`.env.example` 增加 S3 与头像配置；无 S3 配置时头像接口返回 503，其他功能不受影响。
- 文档：`docs/api.md`、`database.md`、`architecture.md`、`errors.md`、`testing.md`、`runbook.md`、`requirements.md`、`roadmap.md`、README。
- 非目标：敏感词过滤、用户自助注销、邮箱修改、管理员发布他人草稿、头像裁剪/压缩、头像 CDN、角色管理接口。
