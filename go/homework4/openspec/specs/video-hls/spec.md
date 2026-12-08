# video-hls Specification

## Purpose
把视频附件从同步请求路径中剥离：complete 只做事务性入队，独立 relay 通过 Kafka 分发任务，独立 worker 用 ffmpeg 生成单码率 HLS，播放接口按需签发 segment 地址，使转码可重试、可分摊、可观测且不拖垮 API。

## Requirements

### Requirement: 视频任务事务性入队

视频附件 complete 成功时，`files.status=ready`、`video_transcodes` 首行（`status=queued`、`attempts=0`）与 `outbox` 首条 MUST 在同一数据库事务内写入；任一写入失败 MUST 整体回滚。MUST 只对 `purpose=attachment` 且 `content_type` 为 `video/mp4` 或 `video/webm` 的文件入队；头像、图片、PDF、ZIP MUST NOT 入队。`transcode_enabled=false` 时 MUST NOT 入队且 `hls_status` 为 `null`。

#### Scenario: 视频完成入队

- **WHEN** 合法 MP4 附件 complete 成功
- **THEN** 同一事务产生 1 行 ready `files`、1 行 `video_transcodes(queued)` 与 1 条 `outbox(topic=video.transcode.jobs, key=file_id)`；响应返回 `hls_status=queued` 且不等待 worker

#### Scenario: 数据库写入失败回滚

- **WHEN** 插入 `outbox` 时数据库报错
- **THEN** `files` 与 `video_transcodes` 一并回滚，complete 返回 500，不出现 ready 却无任务的文件

#### Scenario: 非视频不入队

- **WHEN** complete 一个 PNG、PDF 或 ZIP 附件
- **THEN** 不创建 `video_transcodes` 与转码 outbox，响应 `hls_status=null`

#### Scenario: 关闭转码

- **WHEN** `transcode_enabled=false` 时 complete 视频
- **THEN** 视频文件正常 ready，但不入队，`hls_status=null`，原文件 stream 仍可播放

### Requirement: 事务性发件箱投递

`cmd/outbox-relay` MUST 以固定批量领取 `published_at IS NULL` 且 `available_at <= now()` 的 outbox 行，领取 MUST 使用行锁与跳过已锁行，使多副本不重复领取同一行。发布 MUST 使用 `acks=all`，成功后 MUST 标记 `published_at`；失败 MUST 记录 `attempts` 与 `last_error` 并留待下轮重试。单行失败 MUST NOT 阻塞同批其他行。

#### Scenario: 正常发布

- **WHEN** 一条待发布 outbox 指向 `video.transcode.jobs`
- **THEN** relay 以 `file_id` 为 key 发布成功并写入 `published_at`，消息进入对应分区

#### Scenario: Kafka 暂时不可用

- **WHEN** relay 发布时 broker 不可达
- **THEN** 该行保持未发布并累加失败次数，complete 早已成功不受影响；broker 恢复后自动补发

#### Scenario: 多副本不重复领取

- **WHEN** 两个 relay 副本同时轮询
- **THEN** 同一行只被一个副本领取，另一副本跳到下一行

#### Scenario: 重复发布可容忍

- **WHEN** relay 发布成功但标记 `published_at` 前崩溃，重启后再次发布同一行
- **THEN** Kafka 出现重复消息，消费者按数据库状态幂等跳过，业务结果不变

### Requirement: Kafka 消费与条件领取

`cmd/transcode-worker` MUST 以 consumer group 消费转码 topic，MUST 手动提交 offset，MUST 在处理完成或明确跳过后再提交。领取任务 MUST 使用条件更新：`status='queued' AND attempts < max_attempts AND next_run_at <= now()`，命中时置 `processing`、写 `locked_at`、`worker_id` 并 `attempts+1`。命中 0 行 MUST 直接提交并跳过。

#### Scenario: 正常领取

- **WHEN** worker 收到 `{job_id,file_id,attempt}` 且任务为 queued 且退避已到
- **THEN** 条件更新命中，任务进入 processing，`attempts` 加 1

#### Scenario: 重复消息

- **WHEN** 同一 `file_id` 的消息被投递两次
- **THEN** 第二次条件更新命中 0 行，worker 提交 offset 并跳过，不重复转码

#### Scenario: 退避未到

- **WHEN** 重试消息到达时 `next_run_at` 仍在未来
- **THEN** worker 不领取并提交 offset，由到点后的 outbox 消息再次触发

#### Scenario: 任务已被其他 worker 领取

- **WHEN** 两个 consumer 因 rebalance 短暂同时处理同一分区
- **THEN** 只有一个条件更新成功，另一个跳过，输出前缀不被并发写坏

### Requirement: 转码策略

worker MUST 先用 `ffprobe` 读取容器、视频/音频编码、时长与分辨率。视频为 H.264 且音频为 AAC 时 MUST 优先 `-c copy` remux，不重编码；否则 MUST 转码为 H.264/AAC、输出高度不超过配置上限。时长超过 `transcode_max_duration`、无视频流、ffprobe 失败或输出为空 MUST 判为不可重试失败。

#### Scenario: H.264/AAC 直接切片

- **WHEN** 输入为 H.264 + AAC 的 MP4
- **THEN** worker 使用 `-c copy` 生成 HLS，不重新编码，耗时应明显低于转码

#### Scenario: 其他编码转码

- **WHEN** 输入为 VP9/Opus 的 WebM
- **THEN** worker 转码为 H.264/AAC 并缩放到不超过 720p，再切片

#### Scenario: 时长超限

- **WHEN** 视频时长超过 `transcode_max_duration`
- **THEN** 任务直接标为 failed，不启动长转码

#### Scenario: 无视频流

- **WHEN** 输入实际是纯音频或损坏容器
- **THEN** ffprobe/校验失败，任务标为 failed 并记录 `error_code`

### Requirement: HLS 生成与上传

worker MUST 在临时目录生成 `index.m3u8` 与 `seg_*.ts`，切片长度 MUST 使用配置值并生成 VOD 播放列表。上传 MUST 只接受文件名匹配 `index.m3u8` 或 `seg_*.ts`，MUST 先上传 segment 再上传 manifest，目标前缀 MUST 为私有桶 `hls/{userID}/{fileID}/`。全部上传成功后 MUST 在数据库写入 `hls_prefix`、`playlist_key`、时长、分辨率与输出字节数并置 `ready`。

#### Scenario: 成功后可见

- **WHEN** 转码与上传全部成功
- **THEN** `video_transcodes.status=ready`，`playlist_key` 指向 `index.m3u8`，文件元数据接口返回 `hls_status=ready` 与 `hls_url`

#### Scenario: manifest 最后上传

- **WHEN** 上传过程中途失败
- **THEN** 目标前缀不存在可播放的 `index.m3u8`，不会出现「manifest 已存在但 segment 缺失」

#### Scenario: 非预期输出文件

- **WHEN** 临时目录出现不在允许列表中的文件
- **THEN** worker 忽略并记录告警，不上传到私有桶

### Requirement: Manifest 访问与地址改写

`GET /api/v1/files/{id}/hls/index.m3u8` MUST 只允许文件本人访问，MUST 仅在转码 `ready` 时返回。响应 MUST 为 `application/vnd.apple.mpegurl` 且 `Cache-Control: no-store`。服务端 MUST 读取私有桶 manifest，把每个相对 segment 行改写为短时预签名 GET，其余 `#EXT-X-*` 行 MUST 原样保留。服务端 MUST 拒绝绝对 URL、含 `..` 或非 `seg_*.ts` 的行。

#### Scenario: 就绪后播放

- **WHEN** 本人请求 ready 文件的 manifest
- **THEN** 返回 200，segment 行均为带签名的绝对地址，播放器可直接请求并支持 Range

#### Scenario: 非本人访问

- **WHEN** 他人请求该 manifest
- **THEN** 返回 404、`code=40400`，不泄露转码状态

#### Scenario: 转码未完成

- **WHEN** `hls_status` 为 `queued`、`processing` 或 `failed`
- **THEN** 返回 409、`code=40900`，failed 时消息包含错误码；客户端改用原文件 stream

#### Scenario: 恶意 manifest 行

- **WHEN** manifest 包含绝对 URL、`../` 或非预期文件名
- **THEN** 服务端拒绝改写并返回 500，不把任意地址或签名泄露给客户端

### Requirement: 失败重试与退避

可重试失败（R2 超时、ffmpeg 非零退出、临时磁盘不足等）MUST 把任务改回 `queued`、写入 `next_run_at=now()+backoff`，并在同一事务插入一条 `available_at` 相同的 outbox。重试 MUST 以 `video_transcodes.attempts` 为准，MUST NOT 因 Kafka 重复消息绕过退避。清理目标前缀与临时目录 MUST 在重试前完成。

#### Scenario: 第一次失败退避

- **WHEN** 第一次转码因 R2 超时失败且 `attempts < max_attempts`
- **THEN** DB 改回 queued、`next_run_at` 为 1 分钟后，outbox 在该时刻可发布；本轮 offset 提交

#### Scenario: 重试成功

- **WHEN** 退避后的消息被处理且转码成功
- **THEN** 任务进入 ready，后续不再产生重试 outbox

#### Scenario: 清理失败输出

- **WHEN** 上一轮已上传部分 segment 后失败
- **THEN** worker 重试前删除该前缀，避免新旧 segment 混用

### Requirement: 耗尽与死信

当 `attempts` 达到 `max_attempts` 后仍失败，worker MUST 在同一事务把任务标为 `failed`、记录 `error_code`，并插入一条指向死信 topic 的 outbox。死信 MUST NOT 被 API 暴露；MUST 可通过命令行或运维手册查看。达到上限后 MUST NOT 再有新的重试消息。

#### Scenario: 三次失败进死信

- **WHEN** 任务在第三次尝试后仍失败
- **THEN** `status=failed`，`attempts=max_attempts`，死信 outbox 被 relay 发布到 `video.transcode.dlq`

#### Scenario: 死信不被自动重试

- **WHEN** 死信 topic 收到消息
- **THEN** 没有 worker 消费它，任务保持 failed，文件元数据返回 `hls_status=failed`

#### Scenario: 条件领取阻止超额

- **WHEN** 已 failed 的任务收到迟到的重复消息
- **THEN** 条件更新要求 `status='queued'`，命中 0 行，`attempts` 不会超过 `max_attempts`

### Requirement: Stale 任务回收

`processing` 且 `locked_at` 早于 `transcode_stale_lock` 的任务 MUST 被视为 worker 崩溃。relay 的回收循环 MUST 把未耗尽尝试的任务改回 `queued` 并写 outbox；已耗尽尝试的任务 MUST 标为 `failed`。回收 MUST 分批执行，MUST NOT 整表扫描。

#### Scenario: worker 崩溃后恢复

- **WHEN** 任务 processing 超过 stale 阈值且 attempts 未耗尽
- **THEN** 回收后改回 queued 并重新发布，任务最终可完成

#### Scenario: 崩溃时已耗尽

- **WHEN** 任务 processing 超过 stale 阈值且 attempts 已达上限
- **THEN** 直接标为 failed，不产生新的重试消息

#### Scenario: 正常任务不被误回收

- **WHEN** 长任务仍在 `transcode_job_timeout` 内运行
- **THEN** `locked_at` 未超过 stale 阈值，回收循环不触碰该任务

### Requirement: 删除竞态与对象清理

文件删除 MUST 与转码状态互斥：存在 `queued` 或 `processing` 任务时删除 MUST 返回 409。转码完成或失败后删除 MUST 清理原文件、HLS 前缀与转码记录。正在运行时收到删除请求 MUST NOT 导致 worker 把已删文件重新标为 ready。

#### Scenario: 转码中删除

- **WHEN** 用户在 `hls_status=queued` 或 `processing` 时删除视频
- **THEN** 返回 409、`code=40900`，任务继续执行

#### Scenario: 就绪后删除

- **WHEN** 删除 `hls_status=ready` 的视频
- **THEN** 文件标 deleted，原对象、`hls/{userID}/{fileID}/` 前缀与转码行被清理

#### Scenario: 删除后迟到消息

- **WHEN** 文件已删除后队列里仍有该 `file_id` 的旧消息
- **THEN** worker 读取文件发现非 ready 或已删，直接跳过并提交 offset

### Requirement: 资源与安全边界

worker MUST 在容器资源限额内运行，MUST 限制并发 consumer 数、单任务时长与输入大小，MUST 下载前检查临时盘剩余空间大于文件大小的 3 倍。ffmpeg MUST 通过参数数组执行，MUST NOT 经过 shell；进程 MUST 以进程组方式终止。Kafka 消息 MUST 只包含 `job_id`、`file_id`、`attempt`；日志 MUST NOT 记录文件内容、签名 URL、凭据或完整消息体。

#### Scenario: 磁盘不足

- **WHEN** 临时盘剩余空间不足文件大小的 3 倍
- **THEN** worker 不下载并判为可重试失败，不写满磁盘拖垮容器

#### Scenario: ffmpeg 超时

- **WHEN** ffmpeg 超过 `transcode_job_timeout`
- **THEN** worker 终止整个进程组，任务按失败流程处理，不留孤儿进程

#### Scenario: 关闭 worker

- **WHEN** worker 收到 SIGTERM
- **THEN** 停止拉取新消息，在 `transcode_shutdown_timeout` 内等待当前任务，超时则终止；未完成任务由 stale 回收接管

#### Scenario: 日志不泄露

- **WHEN** 转码成功或失败
- **THEN** 日志只有 `request_id`/`job_id`/`file_id`/状态/耗时等字段，不含签名 URL、Kafka 消息体或用户文件内容

### Requirement: 转码配置校验

转码与 Kafka 配置 MUST 支持开关、broker、topic、consumer group、轮询与批量、worker 数量、最大尝试、任务超时、stale 阈值、关闭等待、ffmpeg/ffprobe 路径、时长上限、切片长度、输出高度、线程数、segment 签名 TTL 与重试退避。`transcode_enabled=true` 时 relay/worker MUST 在启动时检查 Kafka 连通与 ffmpeg/ffprobe 可执行；API MUST NOT 因 Kafka 不可用而启动失败。`stale_lock` MUST 大于 `job_timeout`，`max_poll_interval` MUST 大于 `job_timeout`。

#### Scenario: 配置关系非法

- **WHEN** `transcode_stale_lock` 小于等于 `transcode_job_timeout`
- **THEN** worker/relay 启动失败并给出明确配置错误

#### Scenario: ffmpeg 缺失

- **WHEN** `transcode_enabled=true` 但配置的 ffmpeg 不可执行
- **THEN** worker 启动失败，不进入消费状态

#### Scenario: Kafka 不可用但 API 正常

- **WHEN** broker 停机而 API 启动
- **THEN** API 启动成功，complete 仍写 outbox；relay 恢复后补发

#### Scenario: 长任务与 poll interval

- **WHEN** 单个任务运行接近 `transcode_job_timeout`
- **THEN** `max_poll_interval` 仍大于任务超时，consumer 不被踢出组、不触发无谓 rebalance
