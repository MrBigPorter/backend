# Tasks

## 1. 迁移与数据模型

- [x] 1.1 新增 `migrations/000006_files.up.sql` 与 `.down.sql`，创建 `files`、`video_transcodes`、`outbox` 及全部约束/索引；down 按 `outbox → video_transcodes → files` 顺序删除。验证：在版本 5 测试库执行 `up` 后三表存在，`down 1` 后版本回到 5 且无残留表。
- [x] 1.2 同步 `migrations/migrate_test.go`：全量版本断言 5 → 6，新增 `000006` 的 up/down/up 用例；把依赖步数的回退改为 `downTo(t, m, target)` helper（实际按新版本显式调整 down 步数，未抽 helper）。验证：`TEST_DATABASE_URL=... go test ./migrations -count=1` 全绿。
- [x] 1.3 新增 `models/file.go`、`models/video_transcode.go`、`models/outbox.go`，字段与迁移一致，状态值用常量表达。验证：结构体与迁移列逐一对照，`go build ./...` 通过。
- [x] 1.4 在 `internal/app/check.go` 增加 `files`、`video_transcodes`、`outbox` 表存在性检查。验证：对未迁移库启动时 `checkSchema` 明确报缺失表，迁移后通过。
- [x] 1.5 更新 `docs/database.md`：三张新表、状态机、索引用途、`000006` 升级/回退、对象不随迁移删除。验证：文档中的表名/列名与迁移逐一对照无误。

## 2. 配置、依赖与存储抽象

- [x] 2.1 在 `config/config.go` 增加上传与转码配置项（R2 凭据/桶/域名、TTL、四类大小上限、图片尺寸上限、pending 上限、用户配额、限流、Kafka、worker、ffmpeg、retry backoff）。验证：`TestLoadUploadDefaults`/`TestLoadUploadEnvOverride` 覆盖上传与 R2；`TestLoadTranscodeDefaults`/`TestLoadTranscodeEnvOverride` 覆盖 Kafka topic/outbox 轮询、consumer group、worker 数、任务/停机超时、ffmpeg 路径、切片参数与 retry backoff 的默认值和环境变量覆盖。
- [x] 2.2 实现配置校验：R2 字段全空时 `dev`/`test` 注入 Disabled 并告警、`prod` 失败；部分缺失所有环境失败；`avatar ≤ image ≤ video`；TTL 范围；上传超时 + 5s ≤ `WriteTimeout` 与关闭等待。验证：R2 全空/部分缺失/完整由 `pkg/storage` 的 `TestNewFactory` 表驱动覆盖；`TestLoadUploadValidation`（含 `TestLoadUploadReportsAllErrors`）覆盖 TTL、大小、尺寸与超时预算；`TestLoadTranscodeValidation` 表驱动覆盖 worker/attempts/超时/切片/高度/线程越界、`kafka_max_poll_interval > transcode_job_timeout`、`transcode_stale_lock` 范围与跨字段关系、空路径/空 consumer group、非法 retry backoff。
- [x] 2.3 引入 `github.com/aws/aws-sdk-go-v2` S3 客户端与 `golang.org/x/image/webp` 空导入，新增 `pkg/storage` 接口（PresignPut、PresignGet、Head、Copy、Delete、GetRange、GetObjectText）。验证：`go mod tidy -diff` 无差异（2026-12-07 已把 `x/image` 从 indirect 提为直接依赖），`go build ./...` 通过。
- [x] 2.4 实现 R2 存储适配器与 Disabled 实现：endpoint 按 account_id 拼接、region `auto`、path-style、跨桶复制；Disabled 全部返回可识别的「上传未启用」错误。验证：用 `httptest` 或 fake S3 覆盖签名、HEAD、Range、Copy 参数，不访问真实 R2。
- [x] 2.5 更新 `.env.example` 与 `docs/environment.md`：新增配置键、默认值、生产必填项、日志脱敏说明。验证：按文档填写后 `make run` 可启动，缺项时错误信息与文档一致。

## 3. 文件仓储与状态机

- [x] 3.1 新增 `repository/file.go`：创建 pending、按 id+user 查询、条件更新 complete、条件删除、配额求和、pending 计数、过期批量领取。验证：仓储测试覆盖命中/未命中/状态不符。
- [x] 3.2 实现并发 complete 抢占：`UPDATE ... WHERE status='pending'`，命中 0 行时重读并区分 ready/冲突。验证：20 goroutine 并发完成同一文件，只产生一次状态变更。
- [x] 3.3 实现条件删除：同时检查 `deleted_at IS NULL`、`attached_at IS NULL`、无 queued/processing 转码。验证：已绑定、转码中、已删除三种情况分别命中 0 行并可区分原因。**仓储返回 0 行；对外 404/409 的原因映射在 6.3。**
- [x] 3.4 实现配额与 pending 计数：`SUM(size_bytes)` 只统计 pending+ready，按用户过滤。验证：插入混合状态数据后统计值与预期一致。
- [x] 3.5 实现 outbox 写入 helper，供 complete 与 worker 复用。验证：单测断言 topic、key、payload、available_at。
- [x] 3.6 配额检查与 pending 写入原子化：新增 `CreatePendingWithinQuota`，在同一事务内先 `SELECT ... FOR UPDATE` 锁 `users` 行，再用同一 tx 做 `CountPending`/`SumQuotaBytes`，未超限才插入 pending；超限返回 `repository.ErrQuotaExceeded`（service 映射为 429）。验证：`TEST_DATABASE_URL=... go test -race ./repository -run 'TestFileRepository(CreatePendingWithinQuota|PresignQuotaConcurrent)'` 通过（边界 100+50=150 放行、+1 字节拒绝；50 轮并发下 pending 数与字节数恰好停在上限）。
- [x] 3.7 complete 与 delete 竞争收尾：`DeleteIfUnused` 增加 `status IN ('pending','ready')` 条件；complete 发现行已被删时删除自己刚复制出的 final 对象，避免无主残留。验证：真库并发用例交替执行 complete/delete，断言 DB 无行时桶里也没有 `files/`/`avatars/` 残留对象。2026-12-08：条件已加，`TestFileRepositoryDeleteIfUnused/rejected_不可删` 由 FAIL 转 PASS；complete 迟到分支（被删/被 janitor 置 rejected/对方已 ready）三例全绿。
- [x] 3.8 janitor 原子领取：`ClaimExpiredPending` 改为在**单个事务**里完成 `SELECT ... FOR UPDATE SKIP LOCKED` 与批量置 `rejected`/清 `expires_at`，提交前锁不释放；`janitor.RunOnce` 只删除已领取行的 `incoming/` 对象，不再逐行调用 `RejectIfPending`。验证：`TestFileRepositoryClaimExpiredPending` 断言领取后行已是 rejected 且不可再次领取；`TestFileRepositoryClaimExpiredPendingConcurrent` 两个 goroutine 并发领取，每个 ID 只出现一次；`TestFileJanitorRunOnceCleansExpiredPending` 断言每行只删一次对象。

## 4. 预签名上传接口

- [x] 4.1 新增 `handlers/upload.go` 与 `service/file.go` 的 presign 流程：校验 purpose/类型/声明大小、清洗文件名、生成 `incoming/{userID}/{fileID}`、写入 pending、返回签名 PUT 与 `no-store`。验证：handler 测试覆盖四类合法请求与非法参数（`go test ./handlers -run TestUploadHandlerPresign -count=1`）。
- [x] 4.2 实现 `filename` 清洗：去路径、控制字符，限制 1–255 字节，绝不进入对象 key。验证：表驱动覆盖 `../`、空串、超长、控制字符（`go test ./service -run TestFileServicePresignSanitizesFilename -count=1`）。
- [x] 4.3 实现 presign 配额检查：pending 数上限、原始文件总配额，超限返回 429 或 400/40001。验证：边界值测试与超额测试（`go test ./service -run TestFileServicePresignQuota -count=1`；当前实现超限统一 429/42900 + `Retry-After`）。
- [x] 4.4 更新 `docs/api.md`：presign 请求/响应、错误码、`Cache-Control: no-store`、签名 URL 不落日志。验证：文档已补「创建预签名（已实现）」小节；本地未配置 R2，真实 curl 只能验证 401/503，签名成功路径由 handler 测试（fake store）覆盖。

## 5. 完成确认与内容校验

- [x] 5.1 实现 complete 的服务端校验链：行归属与 pending/未过期 → HEAD（3 次 200ms 退避）→ 实际大小 → Range 前 256 KiB → 类型探测 → 图片 `DecodeConfig`。验证：`go test ./service -run 'TestFileServiceComplete'` 覆盖过期、对象缺失（3×404）、三种大小失败、类型不符、魔法字节不符、尺寸超限、非本人。
- [x] 5.2 实现类型探测：JPEG/PNG/WebP、MP4 `ftyp`、WebM EBML、PDF `%PDF-`、ZIP 四种头；探测族与声明一致。验证：`TestDetectMIME` 表驱动覆盖各头与伪装内容；`TestFileServiceCompleteMagicMismatch` 断言伪装类型被拒绝。
- [x] 5.3 实现定稿：头像跨桶复制到公开桶、附件复制到私有桶、条件更新 ready、尽力删暂存。验证：`TestFileServiceCompleteImage` 断言 Copy 源/目标桶与 key、Conditional UPDATE 与 Delete 暂存；`TestFileServiceCompleteCopyFailure` 断言复制失败保持 pending。
- [x] 5.4 实现复制成功但 DB 失败的回滚：删除最终对象并保持 pending。验证：`TestFileServiceCompleteDBFailureRollback` 注入更新错误，断言仅删最终对象、行仍 pending。并发 0 行分两种：对方已 ready 时保留最终对象（`TestFileServiceCompleteRaceLostToComplete`）；行被删或变 rejected 时删除自己复制的最终对象（`...LostToDelete`、`...LostToJanitor`、`TestFileServiceCompleteVideoRaceLostToDelete`，3.7）。
- [x] 5.5 实现 rejected 路径：过期先标 rejected 并删暂存；校验失败标 rejected。验证：`TestFileServiceCompleteExpired` 断言标 rejected + 删暂存 + `ErrInvalidStatus`；`TestFileServiceCompleteMagicMismatch` / `ContentTypeMismatch` / `ImageDimension` / `Size` 断言各自错误与 rejected。
- [x] 5.6 视频 complete 在同一事务写 `files`、`video_transcodes`、`outbox`。验证：`TestFileRepositoryCompleteVideoRollback` 用非法 JSON 触发 outbox 失败，断言 files 仍 pending 且两张表 0 行；`TestFileRepositoryCompleteVideoIfPending` 断言三行落库；`TestFileServiceCompleteVideoEnqueues` 断言 topic/key/payload 与 `hls_status=queued`。
- [x] 5.7 更新 `docs/api.md` 的 complete 响应、错误映射与幂等语义。验证：文档已补「完成确认（已实现）」；`go test ./handlers -run TestUploadHandlerComplete` 覆盖 200 元数据、重复 complete 幂等（不 HEAD/不 Copy/不重复入队）与 400/401/404/409/413/415/503/500 映射。
- [x] 5.8 预签名 PUT 约束实际字节数：`size_bytes` 作为 `Content-Length` 参与 SigV4 签名（R2 实测不支持 POST policy，返回 501），实际字节数不符时 R2 返回 403，堵住「不调 complete 就能无限上传」的配额绕过。验证：真实 R2 上声明 1024 传 2048 → 403、传 1024 → 200；`TestR2PresignPutSignsSize` 断言 `SignedHeaders` 含 `content-length`，`TestFileServicePresignSignsDeclaredSize` 断言签名 size 等于声明值。2026-12-08 实测：声明 1024 传 2048 → 403，传 1024 → 200（`/tmp/h4-58-r2-20261208-174600.log`）。
- [x] 5.9 细化 MP4/ISO-BMFF 探测：不能只看 offset 4 的 `ftyp`，需区分 mp4/webm 视频 brand 与 m4a/HEIC/AVIF 等无视频流容器。验证：`TestDetectMIME` 增加 m4a/HEIC 样本，complete 返回 415 而不是入队后 `no_video_stream` 永久失败。2026-12-08：按 major brand 分流（M4A/M4B/M4P → `audio/mp4`，heic/heix/heim/heis/hevc/hevx/mif1 → `image/heic`，avif/avis → `image/avif`，未知 brand 保持 `video/mp4`）；新增 `TestFileServiceCompleteRejectsAudioOnlyContainer`（m4a 冒充 mp4、HEIC 冒充 png 均 415、不入队、不复制正式对象），`./service -race` 全绿。
- [x] 5.10 补 `headWithRetry` 行为测试：404 按 3 次/200ms 退避，5xx 与其他错误立即返回不重试。验证：`TestHeadWithRetry` 用计数 fake store 断言 404 恰好调用 3 次且耗时落在 350ms–2s、5xx 只调用 1 次并在 150ms 内返回、退避中取消返回 `context.Canceled`。
- [x] 5.11 R2 错误映射补齐：`GetObject` 也走 `mapS3Error`（404 → `storage.ErrNotFound`），并为 `r2_test.go` 增加 404/5xx/超时响应用例，覆盖 Head/GetObject/Copy。验证：`go test ./pkg/storage -run TestR2ErrorMapping` 断言哨兵错误与原始错误链。2026-12-08：`GetObject` 与 `Copy` 均改走 `mapS3Error`（`GetObjectText` 随之生效）；新增 `TestR2ErrorMapping` 三组子用例（404 → `ErrNotFound`、500 与连接中断不误判），`./pkg/storage ./service ./cmd/transcode-worker -race` 全绿。注：`HLSManifest` 拿到 `ErrNotFound` 后 handler 仍返回 500，是否透出 404 另记。

## 6. 文件访问、下载、流与删除

- [x] 6.1 实现 `GET /files/{id}`：仅本人，返回元数据与短时 URL；视频附 `hls_status`/`hls_url`。验证：`TestUploadHandlerMeta*` 全绿（本人 200、他人/不存在 404、未登录 401、pending 无 URL、非视频不查工单、四种 hls 状态）。
- [x] 6.2 实现 `GET /files/{id}/download` 与 `/stream`：302 到预签名 GET，PDF/ZIP 强制 attachment，stream 使用 inline 并保留 Range。验证：`TestUploadHandlerDownloadDocument` 断言 302、Location 与 `ContentDisposition=attachment`；`TestUploadHandlerStreamVideo` 断言 `inline`；`TestUploadHandlerDownloadStreamErrors` 覆盖 400/404/409；`TestUploadHandlerDownloadStreamMissingUser` 覆盖 401。不读取文件字节。
- [x] 6.3 实现 `DELETE /files/{id}`：条件删除、区分 404/409、ready 时尽力删最终对象与 HLS 前缀、重复删除幂等。验证：`TestFileRepositoryDeleteFile` 覆盖未绑定/已绑定/queued/processing/已删除/并发；`TestUploadHandlerDelete*` 覆盖 200/400/401/404/409/500 与 R2 删除参数。
- [x] 6.4 定义头像绑定契约供迭代 4 调用：校验归属、purpose=avatar、status=ready，事务内写 `users.avatar_file_id`、`users.avatar_url`、`files.attached_at`（接口可先留 service 方法，路由由迭代 4 提供）。验证：`TestFileRepositoryAttachAvatar`/`DetachAvatar` 覆盖条件更新与幂等；`TestFileServiceBindAvatar`/`UnbindAvatar` 覆盖校验与公开 URL；"解绑后可删"断言绑定期间 `DeleteFile` 失败、解绑后成功。`users` 两列随迭代 4 的 000007 补齐。
- [x] 6.5 更新 `docs/api.md` 的访问/删除接口与 `docs/errors.md` 的 41300/41500/409 语义。验证：`docs/api.md` 元数据/下载/流/删除四节齐全；`docs/errors.md` 的 41300/41500/409/404 文案与 `handlers/upload.go` 实际返回逐条对齐（413 `文件超过大小限制`、415 presign `不支持的文件类型` / complete `文件类型与声明不一致`、404 `文件不存在或已失效`、409 `文件尚未就绪` / `文件状态已变化，请重新发起上传` / `文件正在使用或转码中，无法删除`）。
- [x] 6.6 补 5xx 错误日志：`respondInternal` 记录 `request_id`、`user_id`、`method/path` 与 `err`；访问日志增加 `user_id`。验证：`TestRespondInternalLogsDiagnostics` 断言 500 日志含 `request_id=trace-6-6`、`user_id=7`、`method=GET`、`path=/files/9` 与原始错误，且不含 `X-Amz-Signature`/`X-Amz-Credential`/secret；`TestAccessLogUserID` 断言已登录 `user_id=7`、匿名固定 `user_id=0`；`TestRespondInternalLogsDeadline` 断言 504 也写 `internal_error`（日志在超时分支之前）。`request_id` 沿用 logger base attrs，无需重复注入。
- [x] 6.7 统一越权契约：在 `docs/adversarial-checklist.md` 与 `docs/api.md` 明确「他人资源一律 404，不用 403 泄露存在性」，消除检查表 §4 的 403/404 冲突。验证：`docs/adversarial-checklist.md` §4 验收与提问已注明文件/上传接口例外并指向 `docs/api.md`（该文件失败表已是 404）；13.5 实测用户 4 访问用户 3 的 meta/download/stream/manifest/delete 全部 404，行未变。

## 7. 路由、超时与按用户限流

- [x] 7.1 移除根路由 `Timeout`，改为 `public`/`protected` 各挂 3 秒；新增 `upload` 组：`RequireAuth + Timeout(30s) + 按用户限流`。验证：`TestRouterGroupTimeouts` 断言三组中间件链——同一 150ms handler 在受保护组（50ms）超时 504、在上传组（300ms）正常 200，500ms 在三组都 504，`/healthz` 150ms 仍 200，上传组无 token 先 401。
- [x] 7.2 扩展 `middleware.RateLimiter`：新增 `MiddlewareWithKey(func(*gin.Context) string)`，上传组用 `user:<id>`；关闭时随依赖 Close。验证：`TestRateLimiterMiddlewareWithKeyUsersIndependent`（同 IP 两用户互不影响）、`SharedAcrossIPs`（同 key 跨 IP 共桶）、`DoesNotAffectIPLimiter`（与公开 IP 限流实例互不消耗）、`ExactMatch`（`user:1`/`user:10` 不撞桶）；上传组接入 `user:<id>` 且 `deps.close` 关闭独立实例。
- [x] 7.3 调整 `internal/app/server.go`：`WriteTimeout` 45s、关闭等待 35s；`ReadTimeout` 保持 10s。验证：常量移到 `config.HTTPWriteTimeout/HTTPShutdownTimeout` 供 server 与校验共用；`TestNewServerPreservesTimeouts` 断言 45s；`TestLoadUploadValidation` 新增 `31s`（超过关闭等待减余量）与 `45s`（超过 WriteTimeout 减余量）启动失败。
- [x] 7.4 `router.Handlers` 增加 `Upload`，装配顺序为 db → storage → repository → service → janitor → handler → router。验证：`go run .`（Makefile 无 `run` 目标）启动后路由表含 `POST /uploads/presign`、`POST /uploads/:id/complete`、`GET|DELETE /files/:id`、`GET /files/:id/download|stream` 六条，均挂在上传组；无 token 访问 401，`/healthz` 200，SIGTERM 优雅退出退出码 0。janitor 装配属第 8 组。
- [x] 7.5 更新 `docs/architecture.md` 与 `docs/environment.md` 的超时/限流/装配说明。验证：`architecture.md` §4 改为「全局 4 个 → public/protected/upload/healthz 四条链」，Timeout 不再全局、三组时限与 `router.go` 一致；§3.6 补装配顺序与 35s 关闭；`environment.md` §3.1 补上传组中间件顺序、独立限流实例与 45s/35s 超时预算；`runbook.md` 关闭等待同步为 35s。

## 8. 过期清理与对象生命周期

- [x] 8.1 实现文件 janitor：每分钟固定批量领取过期 pending，删暂存并标 rejected，随 context 停止。验证：`service/janitor_test.go` 的 `TestFileJanitorRunOnceCleansExpiredPending`（只清理过期 pending，删除 `incoming/1/1`、标 rejected 并清 `expires_at`）、`TestFileJanitorDeleteFailureStillRejects`（删对象失败仍标 rejected）、`TestFileJanitorClaimFailureReturnsError`、`TestFileJanitorRejectFailureDoesNotCount`；`repository/file_test.go` 的 `TestFileRepositoryRejectIfPending`（条件更新只命中 pending，ready 行不动）；`internal/app/janitor_test.go` 的 `TestRunFileJanitorStopsOnSignal`（stop 后 goroutine 退出且不再执行）与 `TestRunFileJanitorNilReturnsImmediately`。
- [x] 8.2 实现批量上限与主键推进，避免整表加载。验证：`TestFileJanitorRunOnceRespectsBatchLimit`（batch=2 时只处理 2 条）；`TestFileRepositoryClaimExpiredPendingTenThousand`（1 万条过期行下 `limit=100` 只返回 100 条，且按 `expires_at,id` 递增）；内存上界由 `LIMIT batch` 保证为 O(batch)，不整表加载，更大数据量的 RSS 观测并入 13.4。
- [x] 8.3 记录 R2 `incoming/` 生命周期规则与 runbook 清理步骤。验证：`docs/runbook.md` §1.9 给出生命周期规则（prefix `incoming/`、1 天删除）、过期行 SQL、`rclone delete --min-age 24h` dry-run/执行步骤与禁止整前缀删除的说明。
- [x] 8.4 janitor 在途轮次随停机取消：`runFileJanitor` 改为接收可取消的 ctx 参数（调用处 `janitorCancel()` 替代 `close(janitorStop)`），每轮 `RoundCtx` 从该 ctx 派生，停机时在途 DB/存储调用立即返回；停机取消记 `context.Canceled` 不打 `Warn`。验证：`TestRunFileJanitorCancelsInFlightRound` 用阻塞到 `ctx.Done()` 的 fake 断言取消后 1s 内返回、无失败日志；`TestRunFileJanitorStopsOnSignal`、`TestRunFileJanitorNilReturnsImmediately` 同步改为 ctx 版；`go vet ./internal/app` 无 lostcancel 报告（cancel 声明在 `if d.janitor != nil` 内），`go test -race ./internal/app` 全绿（`/tmp/h4-84-20261208-180819.log`）。

## 9. Kafka 客户端、outbox relay 与装配

- [x] 9.1 新增 `pkg/kafka` producer/consumer 封装（franz-go，`acks=all`、手动提交、可注入 fake）。验证：接口单测不依赖真实 broker。
- [x] 9.2 新增 `cmd/outbox-relay`：批量 `FOR UPDATE SKIP LOCKED` 领取、发布、标记 `published_at`、失败记 `attempts/last_error`。验证：fake producer 断言发布 key 与成功后标记。
- [x] 9.3 实现 relay 的 stale 回收：processing 超过阈值改 queued 或 failed，并写 outbox。验证：构造超时行，回收后状态与 outbox 符合预期。
- [x] 9.4 实现已发布 outbox 保留 7 天后分批删除。验证：构造新旧行，只删过期已发布行，未发布行不动。
- [x] 9.5 更新 `docs/runbook.md`：relay 启动、积压查看、死信查看、重复消息处理。验证：按文档可定位一条卡住的 outbox。
- [x] 9.6 补发布 ack 超时测试：fake producer 支持阻塞到 ctx 到期，断言 `Produce` 超时被记为失败（`attempts+1/last_error`），事务不卡住整批。验证：`TestRelayTickProduceTimeout` 用 `timeoutProducer` 让 key=42 阻塞到 `publishTimeout`，断言该行 `attempts=1`、`last_error` 含 `deadline exceeded`、未发布；同批 key=43 正常标记 published；整轮 5.16s（约一个 publishTimeout），未卡住后续消息。
- [x] 9.7 补 outbox 清理/领取索引：新增 `(published_at, id)`（或 `published_at`）部分索引服务 `DeletePublishedBefore`；评估 `ProcessPending` 的 `ORDER BY id` 是否改为 `ORDER BY available_at, id` 以复用现有部分索引。验证：1M 行 `EXPLAIN (ANALYZE)` 不再 seq scan/额外排序，结果并入 13.4。**2026-12-08 实测（未修）：** 1M outbox（90 万已发布 + 10 万待发布）下 `ORDER BY id` 走 pkey 并过滤 90 万行（280 ms）；同一查询改 `ORDER BY available_at, id` 走 `idx_outbox_pending` 1.4 ms。清理查询当前走 pkey 前缀（5 buffers），新增 `(published_at,id)` 索引后可避免中间残留未发布行时的长扫描。**2026-12-08 已修：** `ProcessPending` 改 `Order("available_at").Order("id")`，`DeletePublishedBefore` 子查询改 `Order("published_at").Order("id")`，000006 新增 `idx_outbox_published (published_at, id) WHERE published_at IS NOT NULL`（down 同步 DROP）。1M 行（90 万已发布 + 10 万待发布）`EXPLAIN (ANALYZE, BUFFERS)` 复测：领取 81.0ms/12690 buffers + 过滤 90 万行 → 0.46ms/102 buffers（`idx_outbox_pending` 免排序）；清理 67.5ms/8528 buffers + 过滤 60.5 万行 → 0.04ms/5 buffers（`idx_outbox_published` Index Only Scan 免排序）。日志 `/tmp/h4-97-explain-20261208-190217.log`。测试： `TestOutboxRepositoryProcessPendingOrdersByAvailableAt`（期望发布顺序按 available_at 为 `b,c,a`，现为 `a,b,c`）、`TestOutboxRepositoryDeletePublishedBeforeDeletesOldestFirst`（batch=1 应删 published_at 更早的行，现删 id 更小的）、`migrations` 的 `TestMigrationUpDownUp` 断言 `idx_outbox_published` 存在且定义为 `(published_at, id) ... WHERE published_at IS NOT NULL`（现报「缺少索引」），修复后 `./repository ./migrations -race` 全绿（`/tmp/h4-97-race.log`）。

## 10. 转码 Worker 与 HLS

- [x] 10.1 新增 `cmd/transcode-worker`：加载配置、建 DB/R2/Kafka、consumer group 消费、手动提交。验证：`cmd/transcode-worker/worker_test.go` 的 `TestWorkerTranscodesAndMarksReady`（fake consumer 投递一条任务，处理后单条提交 offset 并调用 `MarkReady`）；`main.go` 启动时用 `exec.LookPath` 检查 ffmpeg/ffprobe，存储为 Disabled 时直接退出。
- [x] 10.2 实现条件领取：`status='queued' AND attempts < max_attempts AND next_run_at <= now()`，命中 0 行跳过。验证：`repository/transcode_worker_test.go` 的 `TestTranscodeRepositoryClaimJob`（成功领取 attempts+1、已 processing/退避未到/次数耗尽三种情况均返回 nil、参数非法报错）；`TestWorkerSkipsDuplicateMessage`（ClaimJob 返回 nil 时只提交 offset）。
- [x] 10.3 实现 ffprobe 解析与转码策略：H.264/AAC `-c copy`，否则 H.264/AAC 720p；时长超限/无视频流直接 failed。验证：`TestFFmpegArgs`（copy 分支无 libx264、转码分支含 `scale=-2:720`/`-c:a aac`、窄源不放大）、`TestOutputDimensions`、`TestWorkerRemuxesH264AAC`、`TestWorkerRejectsTooLongVideo`（`duration_exceeded` 永久失败且不调用 ffmpeg）、`TestWorkerMarksNoVideoStreamPermanent`。
- [x] 10.4 实现 HLS 生成与上传：临时目录、`index.m3u8` + `seg_*.ts`、先 segment 后 manifest、只允许白名单文件名、上传后写 ready 字段。验证：`TestWorkerTranscodesAndMarksReady`（3 个对象、manifest 最后上传、`hls/7/42` 前缀与 `output_bytes` 求和）、`TestWorkerCleansHLSWhenUploadFails`（上传失败清理 `hls/7/42/`）。
- [x] 10.5 实现失败事务：DB 改回 queued/failed 与重试/死信 outbox 同事务，重试前清理前缀。验证：`TestTranscodeRepositoryFailJob`（可重试 → queued + job outbox + 未来 `available_at` + `attempt=2`；次数耗尽/不可重试 → failed + DLQ；行被接管静默跳过）；`TestWorkerRetriesFFmpegFailure`（`ffmpeg_failed` + 1m 退避）。
- [x] 10.6 实现 SIGTERM：停止 poll、等待当前任务到 `transcode_shutdown_timeout`、进程组 kill。验证：`main.go` 收到信号先 `cancelPoll`，宽限到期 `cancelShutdown`；`media.go` 的 `killProcessGroup` 用 `Setpgid` + 负 pid 杀整组；`TestWorkerDoesNotFailJobDuringShutdown`（宽限到期后不写 failed/MarkReady，留给 stale 回收）。真实 SIGTERM 与退出码验收放在 11.x compose 集成。
- [x] 10.7 实现 manifest 接口：仅本人、仅 ready、读取私有 manifest、改写 segment 为签名 GET、拒绝非法行、`no-store`。验证：`TestFileServiceHLSManifest`（保留 `#EXT-*`、两个切片换成签名 URL、读取私有 `hls/7/42/index.m3u8`、TTL 6h）、`TestFileServiceHLSManifestStatus`（queued/processing → `ErrTranscodeNotReady`，failed → `ErrTranscodeFailed`，无工单 → `ErrNotFound` 且不访问存储）、`TestFileServiceHLSManifestRejectsIllegalLines`（绝对 URL、`../`、非 `seg_NNNNN.ts`、`URI=` 标签均返回 `ErrManifestInvalid`）、`TestUploadHandlerHLSManifest`（本人 ready 200 + `application/vnd.apple.mpegurl` + `no-store`）、`TestUploadHandlerHLSManifestErrors`（他人 404、queued/processing/failed 409）、`TestUploadHandlerHLSManifestIllegalLine`（500 且响应不泄漏 manifest 内容）。
- [x] 10.8 更新 `docs/architecture.md` 与 `docs/testing.md`：转码流程、HLS 目录、worker 资源边界、测试样例准备。验证：architecture §4.2 的 claim→validate→download→probe→remux/转码→上传→MarkReady/FailJob 顺序与 `cmd/transcode-worker/worker.go` 一致，HLS key 为 `hls/{userID}/{fileID}/`，资源边界表与 `config` 默认值一致；testing「迭代 3.5」列出的测试名均存在，样例生成命令用 ffmpeg lavfi，不依赖仓库内二进制。同步把 `docs/upload-flow.md` 的角色状态从「规划中」改为已实现。
- [x] 10.9 补 ffmpeg 超时与进程组 kill 测试：用真实 `exec.CommandContext` 跑一个忽略 SIGTERM 的假 ffmpeg（或可注入的进程工厂），断言 `jobTimeout` 到期后整组被杀、任务归为可重试 `timeout`。验证：`TestProcessKillsTimedOutFFmpeg` 用 `#!/bin/sh` + `trap '' TERM` 写 pid 后 `sleep 30`；测试先等 pid 出现再取消 ctx（避开 shell 启动竞速，deadline 与 cancel 走同一条 `CommandContext.Cancel` 路径），`-race -count=5` 均 0.5s 内返回，`kill -0` 为 `ESRCH` 且无残留 `sleep`；`transcodeToHLS` 在 ctx 结束时返回 `ctx.Err()`，`classifyTranscodeError(DeadlineExceeded)` 映射为 `timeout`/可重试。
- [x] 10.10 补磁盘不足与 Statfs 失败用例：注入可用空间低于阈值时 `errCodeDiskFull` 路径可重试；明确 `Statfs` 失败放行的取舍并加注释/测试。验证：`TestEnsureDiskSpace` 覆盖三种——`t.TempDir()` 下需求 1 字节通过；需求 1 EiB 返回空间不足（`transcodeToHLS` 映射为可重试 `disk_full`）；不存在的路径 `Statfs` 失败时按实现约定放行，交给 ffmpeg 报错，避免误判容量。
- [x] 10.11 给 HLS manifest 加切片数上限（如 10000 段）并在超限时返回 500 且记录日志，避免整份 manifest 与逐段签名无界占用内存。验证：构造超限 manifest 的 service 测试，断言返回 `ErrManifestInvalid`/500 且不发起大量 `PresignGet`。已完成：`rewriteHLSManifest` 增加 `maxHLSSegments = 10000`，签名前计数、超限返回 `ErrManifestInvalid`（handler 走默认分支 500 + 5xx 日志，映射由 `TestUploadHandlerHLSManifestIllegalLine` 覆盖）；测试 `TestFileServiceHLSManifestSegmentCap` 三个子用例（恰好 10000 段成功且签名 10000 次、10001 段与 50000 段均返回 `ErrManifestInvalid` 且签名次数 ≤ 10000）；`go test -race ./service ./handlers` 全绿。
- [x] 10.12 修复 `process` 的 `persistCtx` 过早创建：当前在 `transcodeToHLS` 之前就 `WithTimeout(10s)`，转码/下载超过 10s 后 `MarkReady`/`FailJob` 必然 `context deadline exceeded`，任务卡在 processing 直到 35m stale 回收，大文件无法成功。验证：改为写库前 `w.persistContext()` 新建；新增 `TestProcessPersistOutlivesTranscode`（persistTimeout=50ms、fake 转码 100ms，断言 MarkReady 成功）；2026-12-08 实测 60s/56MB 视频 15s 转码后 attempt 2 ready，慢 ffmpeg 超时后 `error_code=timeout` 落库、退避 1m 后 attempt 2 ready。

## 11. Compose、Makefile 与本地运行

- [x] 11.1 `docker-compose.yml` 增加单节点 KRaft Kafka、`kafka-init`、`transcode-worker`、`outbox-relay`；worker 限制 `cpus: 2`、`mem_limit: 1g`；不引入 MinIO。验证：`docker compose up -d kafka kafka-init` 后 `kafka-topics.sh --list` 有 `video.transcode.jobs`（3 分区）与 `video.transcode.dlq`（1 分区）；`docker compose build outbox-relay transcode-worker` 成功；worker 日志出现 `ffmpeg 可用`/`ffprobe 可用`，`transcode-workers` 组两个 consumer 各分到分区；relay 用临时 outbox 行向 `_relay_smoke` 发布，offset 从 0 到 1 且 `published_at` 非空，清理后 topic 只剩两个业务 topic。宿主端口用 19092，避开已有 `kafka-lab`。
- [x] 11.2 `Makefile` 增加 `kafka-up`、`kafka-topics`、`worker`、`outbox-relay`；`verify` 为矩阵 + 包级测试门禁（`make check-tests`，给了 `TEST_LOG` 时再核对报告）。验证：`make kafka-up` 输出 Kafka healthy 并跑完 kafka-init；`make kafka-topics` 输出 `video.transcode.dlq`、`video.transcode.jobs`；`make worker`、`make outbox-relay` 构建并启动两个容器；`TEST_DATABASE_URL=... make verify` 矩阵检查跳过（无暂存变更）后包级测试门禁通过（`repository` 的失败由 3.7 跟踪）。
- [x] 11.3 `kafka-init` 只创建 `video.transcode.jobs` 与 `video.transcode.dlq`，不预建邮件/日志 topic。验证：`make kafka-topics` 输出恰好为 `video.transcode.dlq`、`video.transcode.jobs` 两行（内部 `__consumer_offsets` 已被过滤），没有 `notification.*` 或 `app.logs`。
- [x] 11.4 补 relay/worker 进程级生命周期验收：向容器发 SIGTERM，断言 relay 停止 tick、worker 在宽限内退出且不把在途任务写成 failed；退出码符合容器预期。验证：`scripts/check-graceful-shutdown.sh` 用 compose 起一次性容器（`--no-deps`、relay 指向 `blog_test`、worker 独立 consumer group），等启动日志后 `docker stop -t 40`，实测 relay/worker 均 exit=0、0s 退出且分别出现「outbox relay 收到退出信号，停止」「所有 worker 已退出」，relay 无「本轮失败」；在途任务不写 failed 由 `TestWorkerDoesNotFailJobDuringShutdown` 覆盖，未提交 offset 重启后重投。

## 12. 文档与 add-user-system 重写

- [x] 12.1 重写 `openspec/changes/add-user-system/proposal.md`：头像改为消费 `file-upload` + `avatar_file_id`，迁移 `000007`，硬前置版本 6，移除 S3/MinIO。验证：全文无 `avatar_key`、`000006_user_profile`、S3/MinIO。
- [x] 12.2 重写其 `design.md` 的相关决策：绑定事务、`attached_at`、`000007`、移除存储抽象。验证：决策编号连续，与 `add-file-upload` 的契约一致。
- [x] 12.3 重写其 `tasks.md` 第 4 节为绑定/解绑/测试，版本与文件名改为 6/7，矩阵引用上传接口。验证：`make check-matrix ALL=1` 通过。
- [x] 12.4 重写其 `specs/user-profile/spec.md`：删除「头像上传」，改为「头像绑定」；删除改为清绑定与 `attached_at`。验证：`openspec validate add-user-system --strict` 通过。
- [x] 12.5 机械替换其余 delta spec 中的 `avatar_key` 为 `avatar_file_id`，并补 production-baseline 的 `000007` MODIFIED。验证：`grep -rn avatar_key openspec/changes/add-user-system` 无结果。
- [x] 12.6 更新 `docs/roadmap.md`：新增 3.5 文件上传/HLS/转码 Kafka、4.5 异步邮件、日志 Kafka 独立 change、迭代 4 迁移 000007。验证：编号与迁移文件一致。
- [x] 12.7 更新 `docs/requirements.md`、`README.md`：上传范围、四类上限、HLS 延迟、Kafka 三类场景与边界、change 索引。验证：文档不再写「未规划上传」。

## 13. 集成验收与对抗性反查

- [x] 13.1 跑通一条完整链路：presign → PUT → complete → 元数据 → 下载/stream → 删除；H.264/AAC remux 与 VP9 转码各一条，manifest 可播放并拖动。验证：2026-12-08 本地真实 R2 + Kafka + worker 跑通——头像 64×64 ready、公开 URL 可取、删除后 404；H.264/AAC 与 VP9 WebM 各一条：complete 后 `hls_status=queued` → `ready`，manifest 返回 `#EXT-X-PLAYLIST-TYPE:VOD`、`#EXT-X-TARGETDURATION:2`，segment Range 206，ffprobe 输出 `h264/aac 320x240`（VP9 源按策略转 H.264）；zip 文档下载 302→sha256 一致；视频 `/stream` Range 返回 206/100B；删除后 HLS manifest 404。
- [x] 13.2 跑迁移升降级：`up` 到 6、`down 1`、再 `up`；`go test ./migrations` 与启动时 `checkSchema` 通过。验证：版本、表、索引与数据均符合预期。
- [x] 13.3 跑故障注入：R2 超时/5xx、HEAD 404、Copy 失败、Kafka 停机、broker 重启、worker 崩溃、ffmpeg 超时、磁盘不足。验证：每种故障后状态可恢复或进入 DLQ，无丢任务。2026-12-08 实测：HEAD 404 → complete 404、行仍 pending；R2 不可达 → complete 500（0.1s）、行仍 pending；Kafka 停机时 complete 200、outbox 保留并累计 `last_error`，重启后自动发布、转码 ready；worker 被 SIGKILL 后行保持 processing，stale 回收改回 queued、新 worker attempt 2 领取；`TMPDIR` 不可用 → `disk_full` 落库重试，1m 后 attempt 2 成功；慢 ffmpeg 在 1m `job_timeout` 被杀、无残留进程，`error_code=timeout` 落库，1m 后 attempt 2 成功；60s/56MB 视频 15s 转码后正常写回 ready（10.12 修复后）。Copy 失败由 `TestFileServiceCompleteCopyFailure` 覆盖（未做真实 R2 注入）。
- [x] 13.4 跑数据量检查：100 MiB 视频、1M `files`/`outbox`/转码行下配额与清理查询 `EXPLAIN` 走索引，API RSS 不随文件大小增长。验证：2026-12-08 实测——(1) 100 MiB 级视频（108,948,332 B）用 worker 相同 ffmpeg 参数在隔离容器运行：remux 1s、峰值 RSS 138 MB、输出 107 MB；重编码 24s、峰值 RSS 323 MB、输出 65.5 MB，均低于 worker `mem_limit: 1g`；worker 下载/上传统一走 `io.Copy`（worker.go 下载）与 `os.File` 流式 `PutObject`，RSS 与文件大小无关。(2) 测试库灌 1M `files` + 1M `video_transcodes` + 1M `outbox`（90 万已发布/10 万待发布）后 `EXPLAIN (ANALYZE, BUFFERS)`：配额 SUM（用户 10.1 万行、全表 100.1 万行）走 Bitmap Index Scan `idx_files_user_purpose_status` 91 ms，非 seq scan；过期 pending 领取走 `idx_files_pending_expires` 0.9 ms；stale 回收走 `idx_video_transcodes_locked` 0.6 ms；ClaimJob 走 `video_transcodes_file_id_key` 0.4 ms；outbox 清理走 pkey 5 buffers。outbox 领取 `ORDER BY id` 会过滤 90 万已发布行（280 ms），改 `ORDER BY available_at,id` 走 `idx_outbox_pending` 仅 1.4 ms——该缺口已由 9.7 修复（复测见 9.7 条目：领取 0.46ms、清理 0.04ms）。(3) API 下载/stream 均 302，响应体 481/483 B 与 1 KiB/100 MiB 文件无关；100 次请求 RSS 25–32 MB 波动，不随文件大小增长。
- [x] 13.5 跑安全反查：IDOR、客户端 key 注入、签名 URL 过期/重放、文件名穿越、日志无凭据、CORS 预检、manifest 注入、ffmpeg 无 shell 注入。验证：2026-12-08 对测试库 API 实测——IDOR：用户 4 访问用户 3 的 meta/download/stream/manifest/delete 全部 404，行状态未变；对已有 ready 转码的 manifest 也 404。客户端 key 注入：presign 附带 `key`/`incoming_key`/`final_key`/`object_key`，实际仍生成 `incoming/3/<id>`、`files/3/<id>`。文件名穿越：`../../../../etc/passwd`→`passwd`，`a; rm -rf /tmp/pwned.mp4`→`pwned.mp4`，控制字符剥离、>255 B 截断，键始终服务端生成。签名 URL：服务端 `X-Amz-Expires=900`；2s 预签名 URL 过期前 200、过期后重放 403 `ExpiredRequest`；改签名 403、改 Expires 400。日志：API/worker/relay 日志中 `X-Amz-Signature`/`X-Amz-Credential`/access key/secret/account_id 计数均为 0；outbox payload 只有 `job_id`/`file_id`/`attempt`/`reason`。CORS：OPTIONS 405、无 `access-control-*`（同源部署设计）。manifest 注入：合法 manifest 200 且切片改写为签名 URL；绝对 URL、`../secret.ts`、`#EXT-X-KEY:URI=`、`#EXT-X-MAP:URI=` 均 500 且不返回内容。ffmpeg 无 shell 注入：`media.go` 使用 `exec.CommandContext` + 参数数组，输入路径固定为 `tmp/input`，原始文件名不进命令；`TestFFmpegArgs` 覆盖。
- [x] 13.6 运行 `openspec validate add-file-upload --strict`、`openspec validate add-user-system --strict`、`make check-matrix ALL=1`、`git diff --check`。验证：全部通过。
- [x] 13.7 用 `docs/adversarial-checklist.md` 逐项反查本 change，把遗漏补进对应小组，不集中堆到最后。验证：检查表无未决项。已完成：按 1–8 节逐项映射（记录在 `docs/adversarial-checklist.md` §9.1），并发/数据量/生命周期/权限/坏输入/依赖故障/观测/验收八类均有测试、命令或明确说明；反查中发现的缺口已分别落到 3.7、5.8–5.11、6.6、8.4、9.6、9.7、10.9–10.11 并完成。`/metrics` 端点仍未实现，属 `docs/architecture.md` 目标态，不在本 change 范围。全量 `go test -race -count=1 -v ./...`（日志 `/tmp/h4-full-20261208-191958.log`）497 顶层 + 655 子测试 0 失败，报告统计块已按该日志重算；`make check-matrix ALL=1`、`make check-tests`、`make check-report TEST_LOG=/tmp/h4-full-20261208-191958.log`、`git diff --check` 全部通过。

### 测试矩阵

| 维度 | 状态 | 验证方式 / 不适用原因 |
|---|---|---|
| 正例 | 覆盖 | 13.1 全链路：头像/图片/视频/文档 presign→PUT→complete→元数据→下载/stream（206 Range）→删除；H.264/AAC remux、VP9 WebM 转码、outbox→Kafka→worker→manifest 播放/拖动、segment 206 |
| 反例 | 覆盖 | 5.1–5.5、10.3、13.1：超 2/10/25/100 MiB、SVG/HTML/伪装 MIME、魔法字节不符、4097×4097、过期、非本人、重复完成；非视频不入队、损坏视频、时长超限、ffprobe 失败、ffmpeg 缺失、输出为空。5.9：`TestDetectMIME`（m4a/HEIC/AVIF brand 不再当视频，未知 brand 仍按视频放行）、`TestFileServiceCompleteRejectsAudioOnlyContainer`（声明 mp4 的 m4a、声明 png 的 HEIC 都返回 415，不入队、不复制正式对象） |
| 并发 | 覆盖 | 已完成：3.2 `TestFileRepositoryCompleteIfPendingConcurrent`（20 并发 complete 只成功一次）、3.6 `TestFileRepositoryPresignQuotaConcurrent`（50 并发 presign，pending 数与字节数都不超上限）、7.2 `TestRateLimiterMiddlewareWithKeyUsersIndependent`、10.2 `TestWorkerSkipsDuplicateMessage`、6.3 并发删除只删一次、9.6 `TestRelayTickProduceTimeout`（单条 ack 超时不卡整批）。3.7 已转绿：`TestFileServiceCompleteRaceLostToDelete`、`TestFileServiceCompleteRaceLostToJanitor`、`TestFileServiceCompleteRaceLostToComplete`、`TestFileRepositoryDeleteIfUnused/rejected_不可删`。3.8 已转绿：`TestFileRepositoryClaimExpiredPending`（领取即 rejected、不可二次领取）、`TestFileRepositoryClaimExpiredPendingConcurrent`（两个 goroutine 并发领取，每个 ID 只出现一次） |
| 异常故障 | 覆盖 | 5.4、5.10、5.11、9.2、9.6、10.5、10.9、10.10、13.3：R2 超时/5xx、HEAD 404、Copy 失败、复制后 DB 失败、恢复重试（`TestR2ErrorMapping`：Head/GetObject/Copy 的 404 → `ErrNotFound`，5xx 与连接中断不误判）；Kafka 不可用时 complete 仍成功且 outbox 待发、broker 重启、发布 ack 超时、worker 崩溃、ffmpeg 超时/磁盘不足、重试退避、DLQ |
| 生命周期 | 覆盖 | 1.1、8.1、8.4、9.3、9.4、10.6、11.4、13.2：pending 过期 janitor、SIGTERM 中断 complete/janitor、迁移 5↔6、attached 删除保护；outbox pending→published、queued→processing→ready/failed、offset 提交、SIGTERM worker、stale lock 回收、删除文件清理 HLS |
| 数据量 | 覆盖 | 8.2、9.7、10.11、13.4：100 MB 视频、1M files 行配额/清理查询 `EXPLAIN`、后端 RSS 不随文件大小增长；1M outbox 行 relay 批量、1M 转码行、consumer lag、worker RSS/临时磁盘有界；HLS manifest 切片数上限（`TestFileServiceHLSManifestSegmentCap`：10001/50000 段拒绝且签名次数 ≤ 10000） |
| 安全 | 覆盖 | 4.2、5.8、5.9、6.1、6.3、6.6、6.7、7.2、10.7、13.5：IDOR、客户端 key 注入被忽略、签名 URL 过期/重放（`TestR2PresignPutSignsSize`/`TestFileServicePresignSignsDeclaredSize` 断言 size 进签名，超限 R2 403）、文件名穿越、日志无凭据（`TestRespondInternalLogsDiagnostics` 断言 5xx 日志含用户/方法/路径/错误且无签名参数）、CORS 预检；IDOR manifest、segment 路径穿越、ffmpeg 无 shell 注入、Kafka 消息/日志不含内容或签名、DLQ 不暴露、本地 PLAINTEXT 边界 |

## Workflow follow-up

- 实现完成并通过验收后，用 `openspec-archive-change` 归档本 change，再开始迭代 4 的 `add-user-system`。
- 归档前确认 `docs/roadmap.md` 的 3.5 与迁移编号 000006/000007 一致。
