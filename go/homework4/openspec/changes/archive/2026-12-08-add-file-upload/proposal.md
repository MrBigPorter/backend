# Proposal

## Why

现有后端只有头像上传的初步规划，且原方案是「浏览器 multipart 上传 → Go 进程接收 → 转存 S3/MinIO」。这条路径只适合 ≤512 KiB 的小头像；一旦支持 100 MiB 视频，文件字节会占满连接、内存与 `ReadTimeout`，API 进程还可能被同步压缩/转码拖死。学习作业又要求把 Kafka 真正用起来，而不是只写一个用不上的队列。

本 change 把文件字节改为 Cloudflare R2 预签名直传，后端只处理元数据与校验；视频转码放到独立 Kafka worker，API 不跑 ffmpeg、不代理文件字节。它排在迭代 4 之前，为头像绑定提供 `files` 基础，也为后续异步邮件、日志缓冲留下可复用的 outbox/Kafka 接入方式。

## What Changes

- 新增 `files` 表与文件生命周期：`pending → ready | rejected`，删除为 `deleted`；所有类型统一先写入私有桶 `incoming/` 暂存，服务端校验后再 CopyObject 到最终 key。
- 新增登录用户文件接口：预签名、完成确认、元数据、下载、原文件流、删除；头像与通用附件共用一套流程，头像最终进入公开桶。
- 新增完整校验链：purpose/content_type 允许列表、声明大小、R2 HEAD 实际大小、Range 读前 256 KiB 魔法字节、图片 `DecodeConfig` 尺寸、每用户 pending 数/总配额/限流。
- 新增事务性 `outbox` 与 Kafka 转码链路：complete 在同一事务写 `files`、`video_transcodes`、`outbox`；独立 `outbox-relay` 发布，`transcode-worker` 用 consumer group 消费，失败重试、耗尽进 DLQ。
- 新增 HLS 输出：私有桶 `hls/{userID}/{fileID}/`；单码率，H.264/AAC 优先 remux，否则 720p 转码；manifest 接口动态把 segment 换成短时签名 GET。
- 调整 HTTP 超时与限流：移除全局 3s 超时，公开/受保护组仍是 3s，上传组 30s；上传组按用户限流；`writeTimeout` 与关闭等待同步放宽。
- 修改 `production-baseline`：请求超时、公开接口限流、统一错误出口、版本化数据库迁移增加上传组与 41300/41500、000006 的口径。
- **BREAKING**：新增 `files`、`video_transcodes`、`outbox` 三张表；上传接口全部要求登录；全局超时中间件从根路由移到分组，未挂载分组的路径不再自动继承 3s 超时。
- **硬前置**：迭代 2 的 `000004` 与迭代 3 的 `000005` 必须先落地，实施第一步 `make migrate-version` 必须为 5。

## Capabilities

### New Capabilities

- `file-upload`: 文件元数据、预签名直传、完成校验、最终对象定稿、访问 URL/流、删除与绑定保护、配额与限流、生命周期清理。
- `video-hls`: 视频转码任务的事务性入队、Kafka 消费、幂等与重试、DLQ、HLS 生成/上传、manifest 访问、stale 回收、资源与安全边界。

### Modified Capabilities

- `production-baseline`: 请求超时从全局改为分组并新增 30s 上传组；公开限流之外新增按用户上传限流；统一错误出口新增 413/41300、415/41500；版本化数据库迁移新增 000006 及 down 顺序。

## Impact

- 代码：新增 `handlers/upload.go`、`service/file.go`、`repository/file.go`、`pkg/storage`（R2/Disabled）、`pkg/kafka`、`cmd/outbox-relay`、`cmd/transcode-worker`、`internal/app` 的文件 janitor 与装配；修改 `router/router.go`、`config/config.go`、`internal/app/server.go`、`internal/app/check.go`、`pkg/response/response.go`、`handlers/errors.go`、`migrations/`、`go.mod`、`docker-compose.yml`、`Makefile`。
- API：`POST /api/v1/uploads/presign`、`POST /api/v1/uploads/{id}/complete`、`GET /api/v1/files/{id}`、`GET /api/v1/files/{id}/download`、`GET /api/v1/files/{id}/stream`、`DELETE /api/v1/files/{id}`、`GET /api/v1/files/{id}/hls/index.m3u8`。
- 数据库：`000006_files` 创建 `files`、`video_transcodes`、`outbox`；down 先删 `outbox`、`video_transcodes`，再删 `files`。
- 依赖与基础设施：AWS SDK for Go v2 S3 客户端、`golang.org/x/image/webp`、`github.com/twmb/franz-go`；Compose 增加单节点 KRaft Kafka、topic 初始化、worker 与 outbox-relay；不引入 MinIO。
- 文档：`README.md`、`docs/roadmap.md`、`docs/requirements.md`、`docs/database.md`、`docs/errors.md`；实施时再补 `docs/api.md`、`docs/environment.md`、`docs/runbook.md`、`docs/testing.md`、`docs/architecture.md`。
- 非目标：缩略图、病毒扫描、EXIF 清理、多码率自适应、DRM、HLS 加密、长视频断点续传、文章附件绑定、Kafka 多副本/SASL TLS；异步邮件与日志 Kafka 缓冲另开 change。
