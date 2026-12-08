# file-upload Specification

## Purpose
为登录用户提供文件元数据与直传通道：浏览器把文件字节直接 PUT 到对象存储，后端只承担预签名、完成校验、状态管理与访问授权，使大文件不占用 API 进程的带宽、内存与请求时限。

## Requirements

### Requirement: 预签名上传入口

登录用户 MUST 能通过 `POST /api/v1/uploads/presign` 创建一次上传，提交 `purpose`、`filename`、`content_type`、`size_bytes`。服务端 MUST 校验 purpose 取值、类型允许列表与声明大小上限，MUST 生成服务端控制的暂存 key，并 MUST 返回 `file_id`、一次性 `upload_url`、`method=PUT`、需要携带的 `headers` 与 `expires_at`。响应 MUST 带 `Cache-Control: no-store`。

#### Scenario: 创建头像上传

- **WHEN** 用户提交 `purpose=avatar`、`content_type=image/png`、`size_bytes=524288`
- **THEN** 返回 201，`data.file_id` 非空，`upload_url` 指向私有桶 `incoming/` 前缀，`method` 为 `PUT`，`expires_at` 等于当前时间加配置的预签名 TTL

#### Scenario: 声明大小超过类型上限

- **WHEN** 用户为 `purpose=attachment`、`content_type=video/mp4` 声明 `size_bytes=104857601`
- **THEN** 返回 413、`code=41300`，不创建文件记录，不返回签名 URL

#### Scenario: 类型不在允许列表

- **WHEN** 用户提交 `content_type=image/svg+xml` 或 `application/x-msdownload`
- **THEN** 返回 415、`code=41500`，不创建文件记录

#### Scenario: 参数非法

- **WHEN** `purpose` 为空、`filename` 为空或 `size_bytes` 小于 1
- **THEN** 返回 400、`code=40000`，消息指出非法字段

### Requirement: 暂存前缀与服务端 key

预签名 URL MUST 只允许写入服务端生成的 `incoming/{userID}/{fileID}` 对象，MUST NOT 允许客户端指定桶、路径或最终 key。最终对象 MUST 只能由服务端在校验通过后复制产生；同一预签名 URL 在 TTL 内可重复 PUT。

#### Scenario: 客户端无法影响 key

- **WHEN** 用户在 presign 请求中附带 `key`、`bucket` 或含 `../` 的 `filename`
- **THEN** 服务端忽略这些字段，签名对象仍为 `incoming/{userID}/{fileID}`，`filename` 仅经清洗后作为展示名保存

#### Scenario: 重放预签名 URL

- **WHEN** 客户端在 complete 成功后再次用同一 `upload_url` PUT 新字节
- **THEN** 新字节只落在暂存对象，已 ready 的文件与最终对象不变，最终对象只能由服务端校验后复制

### Requirement: 完成确认与内容校验

`POST /api/v1/uploads/{id}/complete` MUST 只允许文件本人操作，MUST 校验记录为 `pending` 且未过期。服务端 MUST 通过 HEAD 核对对象存在与实际大小，MUST 读取对象前 256 KiB 做类型探测，MUST 对图片执行 `DecodeConfig` 尺寸校验且 MUST NOT 解码整张图片。实际大小 MUST 大于 0、MUST 不超过声明值与类型上限，探测类型 MUST 与声明一致。

#### Scenario: 合法视频完成

- **WHEN** 用户对 `pending` 且已 PUT 的 `video/mp4` 文件调用 complete
- **THEN** HEAD 大小与声明一致、`ftyp` 探测通过，文件进入 `ready`，并返回实际 `size_bytes`、`width`、`height`

#### Scenario: 伪装类型

- **WHEN** 声明 `image/png` 的对象前 256 KiB 实际是 SVG、HTML 或可执行文件头
- **THEN** 返回 415、`code=41500`，文件标为 `rejected`，不复制到最终 key

#### Scenario: 实际大小与声明不一致

- **WHEN** 对象实际大小为 0，或大于声明值，或超过该类型上限
- **THEN** 返回 413 或 400/`code=40001`，文件标为 `rejected`，不进入 ready

#### Scenario: 图片尺寸超限

- **WHEN** 头像声明尺寸为 2048×2048，超过头像每边 1024 上限
- **THEN** 返回 400、`code=40001`，文件标为 `rejected`

#### Scenario: 对象尚未出现

- **WHEN** complete 时 HEAD 短暂返回 404，且三次退避重试后仍不存在
- **THEN** 返回 409、`code=40900`，文件保持 `pending`，提示先 PUT 再 complete

#### Scenario: 文件已过期

- **WHEN** 用户对 `expires_at` 已过的 `pending` 文件调用 complete
- **THEN** 文件先标为 `rejected`、删除暂存对象，返回 409、`code=40900`

### Requirement: 状态机与并发完成幂等

文件状态 MUST 只能按 `pending → ready | rejected`、`ready → deleted`、`rejected → deleted` 迁移，MUST NOT 出现 `processing`。complete MUST 通过条件更新 `WHERE status='pending'` 抢占；并发调用 MUST 最多产生一次状态变更与一次事务性入队。后到的调用 MUST 返回与先到者一致的 ready 结果，MUST NOT 重复写入转码任务或 outbox。

#### Scenario: 同一文件并发 complete

- **WHEN** 20 个请求同时 complete 同一 `pending` 文件
- **THEN** 只有一次更新命中，其余请求重读后返回 200/ready；`video_transcodes` 与 `outbox` 各只有一行

#### Scenario: 已完成再次 complete

- **WHEN** 对已 `ready` 的文件再次调用 complete
- **THEN** 返回 200 与相同元数据，不重复复制对象、不重复入队

#### Scenario: 非法状态跳转

- **WHEN** 对 `rejected` 或 `deleted` 的文件调用 complete
- **THEN** 返回 409、`code=40900`，状态不变

### Requirement: 定稿与对象复制

校验通过后，服务端 MUST 把暂存对象复制到最终 key：头像复制到公开桶 `avatars/{userID}/{fileID}`，附件复制到私有桶 `files/{userID}/{fileID}`。MUST 只在复制成功后把状态更新为 `ready`；MUST 尽力删除暂存对象，删除失败 MUST 只记录告警。若复制成功但数据库更新失败，服务端 MUST 删除已复制的最终对象并保持 `pending` 可重试。

#### Scenario: 头像跨桶定稿

- **WHEN** 合法头像完成校验
- **THEN** 公开桶出现 `avatars/{userID}/{fileID}`，响应 `url` 为公开域名下该对象的永久地址

#### Scenario: 附件私有定稿

- **WHEN** 合法 PDF 完成校验
- **THEN** 私有桶出现 `files/{userID}/{fileID}`，响应 `url` 为短时预签名 GET 且 `url_expires_at` 非空

#### Scenario: 复制成功但数据库失败

- **WHEN** CopyObject 成功而状态更新返回错误
- **THEN** 服务端删除最终对象，文件仍为 `pending`，用户可重新 complete；最终 key 不残留无记录对象

#### Scenario: 暂存删除失败

- **WHEN** 定稿后删除 `incoming/` 对象失败
- **THEN** 文件仍为 `ready`，仅记录告警，由桶生命周期规则兜底清理

### Requirement: 文件读取与访问授权

`GET /api/v1/files/{id}` MUST 只对文件本人返回元数据，MUST NOT 向非本人暴露文件是否存在。元数据 MUST 包含 `file_id`、`purpose`、`status`、`filename`、`content_type`、`size_bytes`、`width`、`height`、`created_at` 与短时访问 `url`；视频附件 MUST 额外包含 `hls_status` 与就绪时的 `hls_url`。

#### Scenario: 本人读取元数据

- **WHEN** 文件所有者请求 `GET /api/v1/files/{id}`
- **THEN** 返回 200 与完整元数据，附件 `url` 可下载

#### Scenario: 非本人读取

- **WHEN** 另一登录用户请求他人文件元数据
- **THEN** 返回 404、`code=40400`，不区分「不存在」与「无权限」

#### Scenario: 未登录读取

- **WHEN** 未携带有效 token 请求文件接口
- **THEN** 返回 401、`code=40100`

### Requirement: 下载与原始流

`GET /api/v1/files/{id}/download` MUST 对本人返回 302 到短时预签名 GET；PDF/ZIP MUST 通过响应参数强制 `attachment`。`GET /api/v1/files/{id}/stream` MUST 对本人返回 302 到 `inline` 预签名 GET，MUST 保留对象存储原生 Range 能力。两个接口 MUST NOT 代理文件字节，MUST NOT 记录签名 URL。

#### Scenario: 下载文档

- **WHEN** 本人请求 PDF 的 download 接口
- **THEN** 返回 302，Location 指向带 `response-content-disposition=attachment` 的签名 GET

#### Scenario: 视频拖动进度

- **WHEN** 播放器对 stream 返回的地址发送 `Range: bytes=1000-1999`
- **THEN** 对象存储返回 206 与对应片段，API 进程不接收该字节流

#### Scenario: 签名过期

- **WHEN** 客户端使用超过 TTL 的下载地址
- **THEN** 对象存储拒绝请求；客户端重新调用 API 获取新地址

### Requirement: 删除与使用中保护

`DELETE /api/v1/files/{id}` MUST 只允许本人删除。服务端 MUST 用一条条件删除同时检查：文件未删除、`attached_at IS NULL`、且不存在 `queued` 或 `processing` 的转码任务。已绑定为头像或转码中的文件 MUST 返回 409、`code=40900`。删除 `ready` 文件时 MUST 尽力删除最终对象、HLS 前缀与转码记录；对象删除失败 MUST 只告警。重复删除 MUST 幂等返回 200。

#### Scenario: 删除未使用附件

- **WHEN** 本人删除一个 `ready` 且未绑定、无转码任务的 PDF
- **THEN** 返回 200，文件标为 `deleted`，最终对象被删除

#### Scenario: 删除已绑定头像

- **WHEN** 本人删除 `attached_at` 非空的头像文件
- **THEN** 返回 409、`code=40900`，文件与对象保持不变

#### Scenario: 删除转码中的视频

- **WHEN** 文件的转码任务处于 `queued` 或 `processing`
- **THEN** 返回 409、`code=40900`，不删除对象

#### Scenario: 重复删除

- **WHEN** 对已 `deleted` 的文件再次调用删除
- **THEN** 返回 200，不报错、不重复删除对象

#### Scenario: 删除与完成竞争

- **WHEN** 删除与 complete 同时到达同一 `pending` 文件
- **THEN** 条件更新最多一方成功；失败方按最终状态返回 409，不出现已删文件变 ready

### Requirement: 配额与按用户限流

服务端 MUST 限制每用户未完成上传数不超过配置值，MUST 按原始文件大小累计每用户配额（`pending` 与 `ready` 求和），MUST 对上传组按 `user:<id>` 限流。超配额 MUST 返回 429 或 400/`code=40001`；限流 MUST 返回 429、`code=42900` 并带 `Retry-After`。限流 MUST 按用户相互独立，关闭限流时 MUST NOT 返回 429。

#### Scenario: 未完成上传过多

- **WHEN** 用户已有 20 个 `pending` 文件再次 presign
- **THEN** 返回 429 或 400/`code=40001`，提示先完成或等待过期

#### Scenario: 超出总配额

- **WHEN** 用户已用原始文件总量加上本次声明大小超过每用户配额
- **THEN** 拒绝 presign，返回 400/`code=40001`，不创建记录

#### Scenario: 单用户高频 presign

- **WHEN** 同一用户短时间内超过上传令牌桶配额
- **THEN** 超出部分返回 429/`42900` 并带 `Retry-After`；其他用户不受影响

### Requirement: 过期清理与对象生命周期

后台 MUST 定期按固定批量清理 `expires_at < now()` 的 `pending` 文件：删除暂存对象并把状态标为 `rejected`。清理 MUST NOT 整表加载，MUST 在进程关闭时随 context 停止。对象存储 MUST 对 `incoming/` 配置生命周期规则作为兜底。

#### Scenario: janitor 清理过期上传

- **WHEN** 一个 `pending` 文件超过 `upload_pending_ttl` 未被 complete
- **THEN** 下一轮 janitor 删除其暂存对象并标为 `rejected`，之后 complete 返回 409

#### Scenario: 关闭时停止清理

- **WHEN** 服务收到关闭信号
- **THEN** janitor 停止领取新批次，已领取批次完成后退出，不阻塞关闭

#### Scenario: 只处理一批

- **WHEN** 存在 10000 条过期 `pending`
- **THEN** 每轮只取固定 batch 并处理，内存占用不随总量增长

### Requirement: 上传配置与降级

上传相关配置 MUST 支持关闭上传、R2 凭据与桶名、预签名与访问 TTL、四类大小上限、图片尺寸上限、配额与限流参数。`upload_enabled=true` 且 R2 字段部分缺失 MUST 启动失败；字段全空时 `dev`/`test` MUST 注入 Disabled 实现并告警，`prod` MUST 启动失败。关闭上传时上传接口 MUST 返回 503、`code=50301`，其他业务不受影响。

#### Scenario: 生产缺少 R2 配置

- **WHEN** `CONFIG_ENV=prod` 且 `upload_enabled=true` 但桶名为空
- **THEN** 启动失败并指出缺失的配置项

#### Scenario: 开发环境全空降级

- **WHEN** `CONFIG_ENV=dev` 且所有 R2 字段为空
- **THEN** 服务启动成功，记录告警，上传接口返回 503/`50301`

#### Scenario: 部分配置缺失

- **WHEN** 配置了 access key 却没有 secret 或桶名
- **THEN** 无论环境均启动失败，避免半可用状态

#### Scenario: 关闭上传

- **WHEN** `upload_enabled=false`
- **THEN** 上传与文件接口返回 503、`code=50301`，登录、文章、评论正常

### Requirement: 客户端头像契约

头像 MUST 由客户端在 PUT 前完成缩放，目标每边不超过 1024 像素、文件不超过 2 MiB，格式限定 JPEG/PNG/WebP。服务端 MUST NOT 同步压缩或转码头像，只做尺寸与内容校验。客户端 MUST 在 `PUT` 时携带 presign 返回的 `Content-Type`。

#### Scenario: 客户端缩放后上传

- **WHEN** 浏览器把 8 MiB 原图缩放到 800×800、300 KiB 后 PUT 并 complete
- **THEN** 校验通过，公开桶保存该缩放后版本，原图不上传

#### Scenario: 未缩放的超大头像

- **WHEN** 客户端直接上传 6000×6000 或 3 MiB 头像
- **THEN** 服务端在 presign 或 complete 阶段返回 413/400，提示先缩放

#### Scenario: 携带错误 Content-Type

- **WHEN** 客户端 PUT 时使用与声明不同的 `Content-Type`
- **THEN** complete 的 HEAD 校验失败，返回 415/`41500`，文件不进入 ready
