# 视频上传全链路：presign → 直传 → complete → outbox → Kafka → 转码 → 播放

一句话：**文件字节始终由浏览器和 worker 直接对 R2 读写，Go API 只做校验、记账、发任务。** 视频的"转码"发生在独立 worker 里，API 进程不跑 ffmpeg。

## 30 秒版：先记住三张纸、三步

三张表就是一条流水线上的三张纸：

| 表 | 当它是 | 回答的问题 |
|---|---|---|
| `files` | 入库单 | 原材料到了没？能不能用？ |
| `video_transcodes` | 工单 | 加工到哪一步？试了几次？成品在哪？ |
| `outbox` | 发件盘 | 有一封「去转码」的信，寄了没？ |

流程只有三步：

```text
写单子（一个事务） → 寄信（relay） → 干活（worker）
```

卡住时只问自己：**现在是在写单子、寄信，还是干活？**

第一次看建议按这个顺序：先读「三、一条数据走完全程」的第 3、4、5 节 → 再看「四、状态机」→ 最后回头读全景图。代码层面最快的入口是 `service/file_test.go` 里的 `TestFileServiceCompleteVideoEnqueues`：它直接断言了工单和 outbox 里到底写了什么。

> 查看方式：GitHub 与 VSCode（安装 Mermaid 预览扩展）可直接渲染下面的图；纯文本终端看图下方的文字说明。

## 一、角色速览

| 角色 | 干什么 | 代码位置 | 状态 |
|---|---|---|---|
| 浏览器 | presign → 拿签名 URL 直传 R2 → complete → 播放 | — | — |
| Go API | 校验、写 `files`、HEAD/Range/Copy、写 outbox、改写 manifest | [handlers/upload.go](../handlers/upload.go)、[service/file.go](../service/file.go) | presign、complete、元数据、manifest 已实现 |
| PostgreSQL | 存 `files`、`video_transcodes`、`outbox` 三张表 | [migrations](../migrations) | 000006 已迁移 |
| R2 私有桶 | 存 `incoming/`、`files/`、`hls/` | [pkg/storage/r2.go](../pkg/storage/r2.go) | 已实现 |
| outbox-relay | 读 outbox → 发 Kafka → 标记已发 | `cmd/outbox-relay` | 已实现（10.x） |
| Kafka | topic `video.transcode.jobs`，key=`file_id` | — | 已实现；compose 容器在 11 组接入 |
| transcode-worker | 抢任务 → 下载 → ffprobe/ffmpeg → 上传 HLS → 改状态 | `cmd/transcode-worker` | 已实现（10.1–10.6） |
| ffmpeg / ffprobe | 真正干转码的本地程序 | 系统安装 | 已实现；worker 启动时用 `LookPath` 检查 |

**当前已实现到哪**：presign、complete（含视频三表事务）、`GET /files/{id}` 元数据、`GET /files/{id}/hls/index.m3u8`、relay、worker 都已实现并有测试；compose 容器与真实 R2/Kafka/ffmpeg 联调在 11/13 组完成。

## 二、全景图

```mermaid
flowchart LR
    B[浏览器] -->|1 POST presign| A[Go API]
    A -->|INSERT files pending| DB[(PostgreSQL)]
    A -->|返回 file_id + 签名 PUT| B
    B -->|2 PUT 字节直传| R2[(R2 私有桶)]
    B -->|3 POST complete| A
    A -->|HEAD + 读前 256KB| R2
    A -->|Copy incoming → files| R2
    A -->|4 事务: files ready<br/>+ video_transcodes queued<br/>+ outbox| DB
    A -->|返回 hls_status=queued| B
    RELAY[outbox-relay] -->|5 读未发布行| DB
    RELAY -->|Produce| K[(Kafka)]
    K -->|6 消费| W[transcode-worker]
    W -->|下载原视频| R2
    W -->|上传 hls/ 前缀| R2
    W -->|UPDATE video_transcodes| DB
    B -->|7 GET manifest| A
    A -->|读 m3u8 + 换签名| R2
    B -->|segment 直取| R2
```

文字版：浏览器上传和播放时只跟 API 打交道两次（presign、complete / 拿 manifest），其余字节都直连 R2；API 和 worker 通过 PostgreSQL 里的三张表交接任务。

## 三、一条数据走完全程（用户 7，`demo.mp4`，10 MB）

### 1. presign

```json
{"purpose":"attachment","filename":"demo.mp4",
 "content_type":"video/mp4","size_bytes":10485760}
```

API 校验后插入一行，并签一个**只能写 `incoming/7/42`** 的 PUT URL。

| 位置 | 状态 |
|---|---|
| `files` | `id=42, user_id=7, status=pending, content_type=video/mp4, incoming_key=incoming/7/42, final_key=files/7/42, size_bytes=10485760, expires_at=now+24h` |
| R2 | 无 |
| Kafka | 无 |

### 2. 浏览器直传

浏览器拿 URL PUT 10 MB 字节，Go 完全不参与。

| 位置 | 状态 |
|---|---|
| R2 | `incoming/7/42` 存在 |
| `files` | 仍是 `pending` |

### 3. complete

API 按顺序做：

1. 查行：是 7 的、`pending`、没过期
2. HEAD `incoming/7/42`：大小、Content-Type（刚 PUT 完可能 404，重试 3 次 × 200ms）
3. 大小 1..100 MB 且 ≤ 声明值；Content-Type 等于声明
4. Range 读前 256 KB：`ftyp` → 确认是 mp4（视频不查尺寸）
5. Copy `incoming/7/42` → `files/7/42`
6. **一个事务写三张表**
7. 尽力删 `incoming/7/42`

| 位置 | 状态 |
|---|---|
| `files` | `status=ready, size_bytes=10485760, etag=..., expires_at=NULL` |
| `video_transcodes` | `file_id=42, status=queued, attempts=0` |
| `outbox` | `topic=video.transcode.jobs, partition_key=42, payload={"job_id":1,"file_id":42}, published_at=NULL` |
| R2 | `files/7/42` 存在；`incoming/7/42` 已删 |

返回 `hls_status="queued"`。**上传到此成功，Kafka 挂了也不影响。**

### 4. outbox-relay

循环查 `outbox WHERE published_at IS NULL`，把 payload 发到 Kafka（key=42），成功才标记。

| 位置 | 状态 |
|---|---|
| `outbox` | `published_at=现在` |
| Kafka | topic 中多一条消息，key=42 |

### 5. transcode-worker

1. 条件更新抢占：`UPDATE video_transcodes SET status='processing', attempts=attempts+1 WHERE status='queued' AND next_run_at<=now()`；0 行说明重复消息或没轮到，直接提交 offset
2. 下载 `files/7/42` 到临时目录
3. ffprobe 读时长/宽高，ffmpeg 切片
4. 先传所有 `seg_*.ts`，最后传 `index.m3u8`（顺序反了播放器会拿到指向不存在切片的清单）
5. `UPDATE video_transcodes SET status='ready', hls_prefix='hls/7/42'`
6. 提交 Kafka offset

| 位置 | 状态 |
|---|---|
| `video_transcodes` | `status=ready, hls_prefix=hls/7/42, duration_ms, width, height, output_bytes` |
| R2 | `hls/7/42/index.m3u8` + `seg_*.ts` |
| Kafka | offset 已提交 |

### 6. 播放

1. `GET /api/v1/files/42` → `hls_status:"ready"`、`hls_url:"/api/v1/files/42/hls/index.m3u8"`
2. `GET .../hls/index.m3u8` → API 从 R2 读清单，把每个 segment 行换成 6 小时签名 URL，`Cache-Control: no-store`
3. 播放器直连 R2 拉 segment；Go 不转发字节

原视频 `files/7/42` 保留，`GET /files/42/stream` 作为 HLS 未就绪/失败时的兜底。

## 四、三张表的状态机

### files（文件本身）

```mermaid
stateDiagram-v2
    [*] --> pending: presign 插行
    pending --> ready: complete 校验 + Copy + 更新成功
    pending --> rejected: 过期 / 大小 / 类型 / 魔法字节不符
    pending --> rejected: janitor 清理过期行
    ready --> deleted: 用户删除
```

### video_transcodes（转码任务）

```mermaid
stateDiagram-v2
    [*] --> queued: complete 事务插入
    queued --> processing: worker 条件更新抢占
    processing --> ready: ffmpeg + 上传 HLS 成功
    processing --> queued: 失败且 attempts < max，写延迟 outbox
    processing --> failed: attempts 用完
    processing --> queued: locked_at 超时（worker 崩溃）被回收
```

### outbox（待发消息）

```mermaid
stateDiagram-v2
    [*] --> unpublished: 业务事务插入
    unpublished --> unpublished: 发布失败，attempts+1，下轮再试
    unpublished --> published: relay 发 Kafka 成功
```

**三张表分工**：`files` 管文件生命周期，`video_transcodes` 管转码任务阶段，`outbox` 管消息有没有发出去。"下载完成"不单独记状态——下载失败就等于这次尝试失败，整个任务从头再来。

## 五、失败与重试对照表

| 失败点 | 谁发现 | 处理 |
|---|---|---|
| 浏览器没传或传一半 | complete 的 HEAD | 3 次 404 后返回"对象不存在"，行保持 pending，等 janitor 清理 |
| 实际大小/类型不符 | complete 校验 | 标 `rejected` + 删暂存，返回 413/415 |
| Copy 到最终 key 失败 | complete | 不改库，行仍 pending，用户可重试 complete |
| Copy 成功但 DB 更新失败 | complete | 删刚复制出的最终对象，行仍 pending |
| 并发 complete（两条同时到） | 条件 UPDATE 0 行 | 输的一方重查：对方已 ready 就幂等返回，**保留最终对象** |
| complete 输给 delete/janitor | 条件 UPDATE 0 行且重查非 ready | 删除自己刚复制的最终对象，避免无主残留（3.7） |
| relay 发 Kafka 失败 | relay | outbox 行保留，`attempts+1`，下轮重试；complete 早已成功 |
| worker ffmpeg 失败 | worker | `attempts+1`，改回 `queued` + 插延迟 outbox（1m/5m/15m） |
| worker 重试 3 次仍失败 | worker | 标 `failed`，插一条 DLQ outbox，原文件仍可 stream |
| worker 进程崩溃 | stale 回收 | `locked_at` 超阈值 → 改回 `queued` + 新 outbox |
| HLS 未就绪/失败 | 播放接口 | 409，前端改用 `/stream` 播原文件 |

## 六、最容易混的四点

1. **`files.status=ready` 只代表"上传完成"**，不代表 HLS 能播；视频要看 `hls_status`。
2. **`hls_status` 不存在 `files` 表**，它来自 `video_transcodes.status`，API 查询时拼进响应。
3. **API 不直接发 Kafka**：先写 `outbox`，relay 再转发。这样 Kafka 故障不会让 complete 失败。
4. **R2 不进数据库事务**：跨系统没法回滚，所以用"Copy 成功才更新库，库失败就删 Copy 出的对象"补偿。

## 七、自测（先答，再展开）

<details>
<summary>1. complete 成功后，outbox 那行的 published_at 是什么？</summary>

`NULL`。它要等 relay 成功发到 Kafka 才会被写成时间。

</details>

<details>
<summary>2. worker 抢任务用哪条 SQL？</summary>

`UPDATE video_transcodes SET status='processing', attempts=attempts+1 WHERE id=? AND status='queued' ...`。更新到 1 行才算抢到；0 行说明重复消息或还没到重试时间，直接提交 offset。

</details>

<details>
<summary>3. `hls_status` 存在哪张表？</summary>

不在 `files`，在 `video_transcodes.status`；非视频文件没有这一行，响应里为 `null`。

</details>

<details>
<summary>4. 转码失败后原视频还能播吗？</summary>

能。`files/7/42` 一直保留，`GET /files/42/stream` 返回 302 到签名 GET，浏览器可直接播原文件。

</details>

<details>
<summary>5. 为什么视频 complete 要三表同事务？</summary>

否则可能 `files=ready` 但任务行/outbox 没写进去，视频永远不转码且接口还报成功。事务保证三张表同生共死。

</details>

<details>
<summary>6. "文件下载完成"记录了吗？</summary>

没有。`processing` 内部包含下载、转码、上传三步；失败就整次重来，不需要记下载进度。

</details>

## 八、错误怎么走（本链路约定）

三层各说各的语言，只有 handler 认识 HTTP：

| 层 | 返回什么 | 不知道的事 |
|---|---|---|
| repository | `ErrNotFound`（0 行）；其他错误原样返回 | HTTP、业务含义 |
| service | 只定义「需要特殊 HTTP 码」的错误：`ErrFileTooLarge`、`ErrUnsupportedType`、`ErrInvalidStatus`、`ErrQuotaExceeded` | HTTP 状态码 |
| handler | 状态码 + 业务码 JSON | SQL |

判断标准一句话：**这个错误需不需要特殊的 HTTP 码或提示？**

- 需要（413/415/409/429/503）→ 在 `service/errors.go` 定义哨兵，handler 加 `errors.Is` 分支
- 不需要（查不到、数据库故障等）→ `return nil, err` 原样上抛：
  - `repository.ErrNotFound` → handler 映射 404
  - 其他错误 → handler 兜底 500

`service` 不翻译 `repository.ErrNotFound`，因为「文件不存在」在业务上没有第二种含义。注意其他 service（如 `posts`）用的是「service 自己翻译」的另一套写法，那是已完成链路的历史约定，写文件功能时以 `handlers/upload.go` 为准，不要混用。
