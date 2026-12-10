# Proposal

## Why

迭代 0–1 已有注册、登录、文章和评论，但用户只有账号标识：无法设置昵称与头像，无法修改密码，也没有任何角色区分。评论创建仍直接写成 `approved`，`pending` 状态从未被真正使用，管理员既看不到待审核队列，也无法处理违规内容；管理员同样无法更新或删除他人文章。迭代 4 补齐用户资料、角色授权与评论审核，让「用户体系」从能登录变成可运营。

头像上传不再由本 change 实现：`add-file-upload` 已经提供预签名直传、校验、`files` 记录与公开头像桶；本 change 只负责把 ready 的 `avatar_file_id` 绑定到用户，避免重复实现 multipart、对象存储与服务端压缩。

## What Changes

- `users` 增加 `nickname`、`avatar_url`、`avatar_file_id`、`role`、`password_updated_at`；昵称回填为 username 并设为 NOT NULL，角色只允许 `user`/`admin`，默认 `user`，`avatar_file_id` 外键指向 `files(id)` 且 `ON DELETE SET NULL`。
- 新增个人资料接口：`GET /api/v1/users/me`、`PUT /api/v1/users/me`、`PUT /api/v1/users/me/password`。
- `PUT /api/v1/users/me` 可选接受 `avatar_file_id`，校验归属、`purpose=avatar`、`status=ready` 后，在同一事务写 `users.avatar_file_id`、`users.avatar_url` 与 `files.attached_at`。
- 新增头像解绑：`DELETE /api/v1/users/me/avatar`；清空绑定与 `attached_at`，best-effort 删除文件。头像上传由 `add-file-upload` 的 `POST /api/v1/uploads/presign` + complete 完成。
- 角色由数据库作为唯一事实源，`RequireAuth` 每次鉴权读取 role，JWT 不新增 role claim；降权/升权在下一次请求立即生效。
- 新增 `RequireAdmin` 与 `/api/v1/admin` 路由组；admin 可更新、删除任意文章（仍遵守文章存在性、软删与可见性规则）。
- 新评论默认 `pending`，公开列表仍只返回 `approved`；新增管理员待审核队列与 approve/reject 状态机，重复审核返回 409。
- 文章/评论的公开作者字段增加 `nickname`、`avatar_url`；评论响应增加 `status`（作者可看到自己的 pending）。
- 新增 `migrations/000007_user_profile`：资料列、`avatar_file_id` 外键、role CHECK、小写邮箱唯一索引、pending 审核队列部分索引。
- **BREAKING**：评论响应从六字段扩为九字段并包含 `status`；文章详情/列表与评论的作者字段增加 `nickname`、`avatar_url`；用户注册/登录响应从四字段扩为八字段。依赖精确字段集合的客户端和测试需要同步。
- **硬前置**：迭代 2 的 `000004`、迭代 3 的 `000005` 与 `add-file-upload` 的文件表迁移必须先落地；实施第一步 `make migrate-version` 必须为 6，审核队列分页复用迭代 3 的 `pkg/pagination` 与六字段信封。

## Capabilities

### New Capabilities

- `user-profile`: 个人资料读取/更新、头像绑定与解绑、修改密码、角色（user/admin）与管理员授权。
- `comment-moderation`: 管理员待审核评论队列、approve/reject 状态机、重复审核冲突与审核数据边界。

### Modified Capabilities

- `user-auth`: 注册昵称默认 username；注册与登录返回扩展后的用户视图；受保护接口鉴权注入数据库 role。
- `posts`: 作者公开字段增加昵称/头像；admin 可更新、删除任意文章；文章响应契约扩展。
- `comments`: 新评论默认 pending；评论响应字段扩展并暴露 status。
- `user-data-access`: 展示型公开投影扩展到昵称/头像；密码改密路径可读哈希；role 与 avatar_file_id 不参与序列化。
- `production-baseline`: 版本化数据库迁移顺延为 `000007_user_profile`，前置版本 6。

## Impact

- 代码：`models`、`repository/user.go`、`repository/comment.go`、`repository/post.go`、`service/auth.go`、`service/comment.go`、`service/post.go`、新增 `service/user.go`、`handlers`、`middleware/auth.go`、新增 `middleware/admin.go`、`router`、`main.go`、`config`。
- 数据库：`000007_user_profile`；`users` 新增五列与角色约束、`avatar_file_id` 外键；邮箱唯一性改为 `lower(email)`；`comments` 新增 pending 队列索引。
- 依赖：复用 `add-file-upload` 的 `pkg/storage` 与 `files` 表；不新增对象存储 SDK 或头像存储配置；`docker-compose.yml` 不需要为头像单独加服务。
- 文档：`docs/api.md`、`database.md`、`architecture.md`、`errors.md`、`testing.md`、`runbook.md`、`requirements.md`、`roadmap.md`、README。
- 非目标：头像上传/裁剪/压缩/CDN（上传归 `add-file-upload`）、敏感词过滤、用户自助注销、邮箱修改、管理员发布他人草稿、角色管理接口。
