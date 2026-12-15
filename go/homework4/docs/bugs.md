# 踩坑本

记录项目中遇到的、值得下次先查的 bug。按时间倒序，最新在最上面。

## 收录标准

- 排查超过 30 分钟，或根因反直觉；
- 与并发、环境、数据量相关，普通测试不容易发现；
- 容易复发，下次遇到类似现象时应该先翻这里。

普通拼写错误、一眼能看出的编译错误不记。团队式的 postmortem（影响范围、时间线、行动项）也不在这里写，那是另一套文档。

## 条目模板

```markdown
## YYYY-MM-DD 标题

- **现象**：报错或错误数据长什么样，附关键输出。
- **影响**：哪些请求、数据或用户受影响。
- **原因**：根因，必要时附最小代码 / SQL。
- **解法**：改了什么，为什么这样改。
- **怎么提前发现**：对应的测试、probe 或静态检查。
- **新增检查**：这次回灌新增的测试、门禁、清单项或启动断言；没有就写「无，原因：…」。
- **关联**：测试文件、提交或 OpenSpec 变更。
```

## 2026-12-15 Vector `docker_logs` 在容器退出时重复上报最后一行

- **现象**：D1 夹具校验失败：

  ```text
  verify_kafka[d1-fixture] FAIL: 请求 control-unknown-service seq 顺序/完整性不符: got [1, 1], want [1]
  ```

  topic 中该控制样本出现两条完全相同的记录，`timestamp` 也精确相同（`2026-12-15T07:16:09.949207Z`）。原始 `docker logs -f` 只输出一行；用带 `log_pipeline=drill` 标签的探测容器向 Vector console sink 验证：打印 1 行，Vector 收到 2 条完全相同的事件，发生在 `Stopped watching for container logs` 附近。

- **影响**：每个演练/业务容器退出、Vector 停止监听时，最后一行日志会被重复生产到 Kafka；靠“条数精确一致”的校验会失败，下游若不做幂等会看到重复日志。与 Kafka 重试、至少一次重放不是同一个重复来源。
- **原因**：Vector 0.64.0 `docker_logs` source 在容器停止监听时的生命周期行为：退出前已读出最后一行，停止时又重放/重新读取一次尾行；不是 Docker 日志本身重复，也不是 Kafka sink 重复。
- **解法**（已实现，四份 `deploy/log-pipeline/vector-shipper*.yaml`）：在 `docker_logs` 与 `parse` 之间加入 `dedupe` transform，严格按原始事件全字段匹配（`container_id`、`stream`、`message`、`timestamp`），`cache.num_events: 10000`、`time_settings.max_age_ms: 60000`，再把 `parse.inputs` 改为 `[dedupe]`。不同真实日志时间戳不同，不会误删；只抑制采集源的退出重复，不替代下游幂等。

  ```yaml
  transforms:
    dedupe:
      type: dedupe
      inputs: [docker_logs]
      fields:
        match: [container_id, stream, message, timestamp]
      cache:
        num_events: 10000
      time_settings:
        max_age_ms: 60000
    parse:
      type: remap
      inputs: [dedupe]
  ```

- **怎么提前发现**：D1 按 manifest 断言每个 `request_id` 的 `seq` 完整且无重复，重复记录会立即暴露；复跑 D1–D3 均 `duplicates=0`。`vector validate` 验证四份配置，Docker raw logs 与 Vector 探测对比确认根因。
- **新增检查**：`scripts/check-log-pipeline-config.sh` 静态检查 `dedupe` 类型、输入为 `docker_logs`、匹配字段集合完整、缓存配置为正数；`scripts/test-log-pipeline-config.sh` 新增 `missing_dedupe` 负例（只匹配 `message` 时非零退出）。
- **关联**：`deploy/log-pipeline/vector-shipper*.yaml`、`deploy/log-pipeline/README.md`、`openspec/changes/add-log-pipeline/design.md`、`docs/drills/2026-12-15-log-pipeline.md`、任务 1.3/2.1。

## 2026-12-15 Lima/Colima guest 时钟回退导致 `docker_logs` 静默丢弃约 0.1s 日志块

- **现象**：D3 吞吐校验间歇性少约 2080 条（约 0.1s 连续日志块），生成器 manifest 与实际 topic 条数不一致；Docker/Docker socket 自身跟随读取正常，`vector validate` 无配置错误。同一次 A/B 复跑时丢失位置与时间对应。
- **影响**：演练数据出现“看似管道丢日志”，但实际是采集源时间戳异常；在真实 Docker 环境中如果宿主机/VM 时钟被硬跳回退，Vector `docker_logs` 可能静默跳过一段日志，造成不可见的数据缺口。
- **原因**：Lima hostagent 每 10s 检查 guest 与 host 时钟漂移，超过 100ms 会用 `unix.Settimeofday` 把 guest 时钟硬跳到 host 时间（可能回退）。本机 macOS host 与 NTP 偏差约 +113ms，而 guest 内 `systemd-timesyncd` 跟 NTP 走，导致 hostagent 周期性把 guest 往回跳约 100–125ms；`/Users/porter/.colima/_lima/colima/ha.stderr.log` 有对应 `guest clock adjusted (was ...ms off)`。Docker json-file 时间戳随之非单调，Vector 0.64.0 `docker_logs` 按事件时间戳递增处理，丢弃时间戳早于上一条的记录。
- **解法**：确认根因并取得用户明确同意后，演练期间临时在 Colima VM 内停止 `systemd-timesyncd`（`colima ssh -- sudo systemctl stop systemd-timesyncd`），演练完成后恢复 `start` 并确认 `active`、`System clock synchronized: yes`；演练脚本不自动改 VM 时钟。文档将“时钟稳定”列为演练前置条件，并明确时间戳回退属于采集源环境异常，不纳入管道“不丢”承诺。
- **怎么提前发现**：宿主机/guest 时钟漂移检查（ha.stderr.log 是否频繁 `guest clock adjusted`）与 D3 manifest 精确条数比对；出现成块、约 0.1s 的缺失且 Docker 原始日志存在时优先怀疑时钟回退。
- **新增检查**：无自动化测试（依赖共享 VM 时钟环境）；新增 `deploy/log-pipeline/README.md` 前置条件与 `openspec/changes/add-log-pipeline/design.md` 限制记录，演练报告记录根因与恢复验证。
- **关联**：`deploy/log-pipeline/README.md`、`openspec/changes/add-log-pipeline/design.md`、`docs/drills/2026-12-15-log-pipeline.md`、任务 4.4/4.6。

## 2026-12-13 GORM 日志脱敏只对占位符生效，`Raw().Scan` 把邮箱和 bcrypt 明文写进日志

- **现象**：开发环境 info 级别的 GORM 日志里出现完整收件邮箱和密码哈希：

  ```text
  SQL executed  duration=0.42ms  sql="SELECT 'alice@example.com'::text"
  SQL executed  duration=0.38ms  sql="SELECT '$2a$10$AxxNvADpy/HDexVfDzB7Cu5U8QFd0VVMgOS43/vXO1VkLlGo2M8ka'::text"
  ```

  常规 `Where("email = ?", ...)` 生成的日志只显示 `$1`，看起来一直是安全的。

- **影响**：任何用 `db.Raw(...).Scan(...)` 的查询都会把参数拼进日志。本次踩到的是 `recipient_email`（收件人邮箱）和 bcrypt 哈希；其他 raw SQL（审计、统计、人工排障脚本）同样会带出参数。日志会被采集、落盘、转发，邮箱属于个人信息，哈希则可离线暴力破解，违反「日志 MUST 对收件邮箱脱敏」的规格。

- **原因**：两条路径的 SQL 文本来源不同。

  - GORM 链式 API 走 `ParamsFilter`，在 `Trace` 之前把参数替换成 `$1` 占位符，所以日志里本来就没有值。
  - `Raw(...).Scan(...)` 走 `Row()`，内部用 `traceRecorder` 作为 logger，它的 `fc` 直接返回**已经插值好的** SQL 字符串；`traceRecorder` 自己处理 `ParamsFilter`，再回调外层 logger 的 `Trace`，外层拿到的文本已经没有占位符，脱敏钩子形同虚设。

  ```go
  // 外层 ctxLogger 只包了 Trace，但 fc 返回的文本早就是拼好的
  func (l ctxLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
      // 旧实现直接转交，fc() 里带完整参数
  }
  ```

- **解法**（已实现，`db/db.go`）：在 `ctxLogger.Trace` 里把 `fc` 包一层，所有发给下游 logger 的 SQL 都过 `redactSQL`，覆盖链式 API 与 `Raw().Scan` 两条路径：

  ```go
  var emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
  var bcryptPattern = regexp.MustCompile(`\$2[aby]\$\d{2}\$[./A-Za-z0-9]{53}`)

  func redactSQL(sql string) string {
      sql = emailPattern.ReplaceAllStringFunc(sql, func(email string) string {
          at := strings.IndexByte(email, '@')
          if at <= 0 { return "***" }
          return email[:1] + "***" + email[at:]   // a***@example.com
      })
      return bcryptPattern.ReplaceAllStringFunc(sql, func(hash string) string {
          return hash[:7] + "***"                  // 保留 $2a$10$ 前缀便于排障
      })
  }
  ```

  只改日志文本，不触碰真正执行的 SQL 与参数。`token_hash` 是 32 字节随机的 SHA-256，反推不出明文，不额外处理。

- **怎么提前发现**：`TestWithSlogLoggerRedactsEmailInRawSQL` 与 `TestWithSlogLoggerRedactsBcryptHash`（[db/db_test.go](../db/db_test.go)）都用 `conn.Raw("SELECT ?::text", value).Scan(&got)` 复现 `Row()` 的插值路径，断言原始值不在日志里、脱敏形式存在。原则：**日志脱敏要落在 Trace 的最终文本上，而不是只依赖参数过滤器**；凡是绕过 GORM 链式 API 的 raw SQL，都要单独验一遍日志。

- **关联**：[db/db.go](../db/db.go) 的 `redactSQL`、`ctxLogger.Trace`；[db/db_test.go](../db/db_test.go)；[docs/testing.md](testing.md) 的 GORM 日志说明；[docs/test-report.md](test-report.md) §18「日志脱敏（db）」；`add-email-verification` 任务 8.9。

## 2026-12-08 SIGTERM 后进程卡住，最多等 30s 才退出

- **现象**：`SIGTERM` 后进程迟迟不退出，`janitorWG.Wait()` 卡住。按代码路径推演：若信号恰好落在某一轮 `RunOnce` 执行中，要等这轮自己返回（最坏 30s）才会命中 `case <-stop`。测试里用阻塞 fake 复现了等价场景：取消父 ctx 后，旧实现仍要求等满该轮超时。

- **影响**：停机时间被单轮 30s 超时放大；`janitorWG.Wait()` 不返回，后面的连接池也无法关闭。滚动发布时新实例起不来、旧实例不退，端口和连接都要多占一份。

- **原因**：[internal/app/app.go](../internal/app/app.go) 的 `runFileJanitor` 每轮用 `context.WithTimeout(context.Background(), 30*time.Second)` 的 ctx，和停机信号完全无关。`case <-stop: return` 只在**两轮之间**才被看到；`stop` 关闭时如果 goroutine 已进入 `RunOnce`，必须等它自己返回（最坏 30s）。

  ```go
  case <-ticker.C:
      ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // 外部取消不了
      n, err := j.RunOnce(ctx, time.Now())
  ```

- **解法**：`runFileJanitor` 参数改为 `ctx context.Context`，调用处用 `context.WithCancel` 创建、停机 `defer` 里 `janitorCancel()`；每轮 `roundCtx` 从该 ctx 派生，停机取消会顺着 `ctx.Done()` 传进 `ClaimExpiredPending` 和 `store.Delete`。`ctx.Err() != nil` 时直接返回，不把停机取消记成失败日志。`janitorCancel` 的声明放在 `if d.janitor != nil` 内，避免上传关闭时 cancel 无人调用（`go vet` lostcancel 会报）。

- **怎么提前发现**：`TestRunFileJanitorCancelsInFlightRound` 用阻塞到 `<-ctx.Done()` 的 fake，断言取消后 1s 内返回、`RunOnce` 收到 `ctx.Err()`、日志无「清理过期上传失败」；停机路径的静态检查是 `go vet ./internal/app`（lostcancel）。

- **关联**：[internal/app/app.go](../internal/app/app.go)、`internal/app/janitor_test.go`、`add-file-upload` 任务 8.4、测试报告 §14。

## 2026-12-08 预签名 PUT 不限大小，声明 1 KB 可实传 10 GB

- **现象**：`POST /files/presign` 声明 `size_bytes=1024` 后拿到的 URL 长这样：

  ```text
  PUT https://<bucket>/incoming/7/42?X-Amz-Signature=...&X-Amz-SignedHeaders=content-type%3Bhost
  ```

  签名只覆盖方法、路径、`content-type` 头和过期时间，body 大小不在签名里。拿同一个 URL PUT 10 GB，R2 照收；甚至不调 complete，对象也已经占了存储和流量。

- **影响**：配额只按声明的 1 KB 记账，`pending` 名额 × 任意大文件 = 配额形同虚设；任何人拿到一张 URL 就能把你的 bucket 当免费网盘。janitor 要等 pending 过期才尽力删 `incoming/`，这期间的存储费和出口流量已经产生，删除失败还会留下孤儿对象。
- **原因**：[pkg/storage/r2.go](../pkg/storage/r2.go) 的 `PresignPut` 只签 `PutObjectInput{Bucket, Key, ContentType}`。[service/file.go](../service/file.go) 的 `size_bytes` 只用于配额 SQL 和 complete 时的 HEAD 校验，上传阶段没有任何强制。
- **解法**：把 `size` 放进 `PutObjectInput.ContentLength` 一起签名（`PresignPut(..., sizeBytes, ttl)`）。R2 校验 `X-Amz-SignedHeaders` 里的 `content-length`：实际字节数不符就返回 `403 SignatureDoesNotMatch`。complete 仍按 HEAD 复核，两层一致。
- **走过的弯路**：先按 S3 POST policy（`content-length-range`）实现，真实 R2 直接回：

  ```text
  HTTP 501 NotImplemented
  Presigned post requests are not yet implemented
  ```

  所以 POST 方案在 R2 上不可用；改成签名 Content-Length 后实测：声明 1024 传 2048 → `403`，传 1024 → `200`，`SignedHeaders` 为 `Content-Length:[1024]; Content-Type:[image/png]; Host:...`。

- **怎么提前发现**：`TestR2PresignPutSignsSize` 断言 `X-Amz-SignedHeaders` 含 `content-length` 与 `content-type`，且不同 size 生成不同签名；`TestFileServicePresignSignsDeclaredSize` 用同一类型三个声明值断言传给存储层的 size 跟声明走（不退化成类型上限）；真实 R2 上验证超限 403、恰好等于上限 200。
- **关联**：[pkg/storage/storage.go](../pkg/storage/storage.go)、[pkg/storage/r2.go](../pkg/storage/r2.go)、[service/file.go](../service/file.go)、[docs/api.md](api.md)、`add-file-upload` 任务 5.8。

## 2026-12-08 5xx 日志只有状态码，定位不到用户和原始错误

- **现象**：访问日志只有 `method/path/status/latency/client_ip`，`respondInternal` 直接写 500 响应，不打原始 `err`。线上出现 500 时只能按时间窗翻别的日志，`request_id` 有而 `user_id` 没有，不知道是谁触发的、错在哪一步。

  ```text
  level=INFO msg=http_request request_id=... method=POST path=/api/v1/files ... status=500
  ```

- **影响**：5xx 排查从「一条日志」变成「多份日志对时间」；存储/数据库错误的原始信息（bucket、key、SQL 片段）只存在于响应之外的某处，用户报障时无法复现。访问日志也回答不了「这个用户今天失败了多少次」。
- **原因**：[handlers/errors.go](../handlers/errors.go) 的 `respondInternal` 只负责映射响应码；[middleware/accesslog.go](../middleware/accesslog.go) 的 `attrs` 没有 `user_id`。两者都缺少「服务端错误要能自证」这一层。
- **解法**：`respondInternal` 在 500 分支写一条 `internal_error`，带 `user_id/method/path/err`；`request_id` 已在 AccessLog 挂到 logger 的 base attrs，不重复加。访问日志 `attrs` 增加 `user_id`，匿名记为 `0`（用户 ID 从 1 起），字段始终存在便于检索。签名参数与 R2 凭据不进入日志。
- **怎么提前发现**：`TestRespondInternalLogsDiagnostics` 注入存储错误后断言日志含四个定位字段与原始错误，并断言不含 `X-Amz-Signature`/`X-Amz-Credential`/secret；`TestAccessLogUserID` 覆盖已登录与匿名两种取值。
- **关联**：[handlers/errors.go](../handlers/errors.go)、[middleware/accesslog.go](../middleware/accesslog.go)、`handlers/errors_test.go`、`middleware/accesslog_test.go`、`add-file-upload` 任务 6.6。504 在超时分支提前返回，但日志写在分支之前，因此同样记录（`TestRespondInternalLogsDeadline`）。

## 2026-12-08 同一个存储接口，404 只有部分方法翻译成哨兵错误

- **现象**：数据库里文件 `status=ready`、`playlist_key` 有值，但 R2 里的 manifest 已被删。请求 `GET /files/:id/hls/index.m3u8` 返回 **500**，日志里是：

  ```text
  storage: get private/hls/7/index.m3u8: operation error S3: GetObject,
  https response error StatusCode: 404 ... NoSuchKey: NoSuchKey
  ```

  而同一个服务里 `Head` 拿到 404 会返回 `ErrObjectMissing`（404）。同样是「对象不存在」，两个入口给出不同结果。

- **影响**：用户看到 500 而不是 404，客户端会当成服务故障重试；worker 下载源文件时 `GetObject` 返回原始错误，`errors.Is(err, storage.ErrNotFound)` 为假，分不出「对象永久没了」和「网络抖动」，只能按普通失败重试 3 次后落 `failed`。监控上这两种情况的指标也混在一起。

- **原因**：[pkg/storage/r2.go](../pkg/storage/r2.go) 里 `Head` 和 `GetRange` 的错误经过 `mapS3Error`（把 SDK 的 `*awshttp.ResponseError` 且状态 404 翻译成 `ErrNotFound`），但 `GetObject` 和 `Copy` 直接 `fmt.Errorf(... %w, err)` 原样上抛：

  ```go
  // GetObject（旧）
  return nil, fmt.Errorf("storage: get %s/%s: %w", bucket, key, err) // 没有 ErrNotFound
  ```

  SDK 的 404 信息一直都在（`ResponseError.HTTPStatusCode()`），只是没人翻译。上层只看哨兵错误，所以「认不出来」。

- **解法**（5.11，已实现，提交 `bd205e1`）：`GetObject` 改成 `mapS3Error(err, "get", bucket, key)`，`Copy` 改成 `mapS3Error(err, "copy", srcBucket, srcKey)`；`GetObjectText` 走 `GetObject` 自动跟随。`PutObject` 不改——写入失败没有「对象不存在」语义。

- **怎么提前发现**：`TestR2ErrorMapping` 用 httptest 假 S3，分别返回 404、500、连接中断（hijack 后直接断开），断言 404 能被 `errors.Is(err, storage.ErrNotFound)` 识别、5xx 与中断不被误判，覆盖 Head/GetObject/GetObjectText/Copy。原则：**同一个接口的多个方法要共用同一套错误翻译**，不能按方法各写各的；新增方法时对照兄弟方法抄错误处理。

- **关联**：[pkg/storage/r2.go](../pkg/storage/r2.go) 的 `mapS3Error`、`GetObject`、`Copy`；[pkg/storage/r2_test.go](../pkg/storage/r2_test.go) 的 `TestR2ErrorMapping`；`openspec/changes/archive/2026-12-08-add-file-upload/tasks.md` 的 5.11；[test-report.md](test-report.md) §11。

## 2026-12-08 只认 ftyp 就判视频，m4a/HEIC 混进转码队列

- **现象**：上传一个 m4a（纯音频）并声明 `video/mp4`：presign 和 PUT 的 Content-Type 都是 `video/mp4`，HEAD 返回的类型也一致，`detectMIME` 看到 offset 4 的 `ftyp` 就返回 `video/mp4`，complete 返回 200 并把任务写进 `video_transcodes`。worker 下载后 ffprobe 发现没有视频流：

  ```text
  msg=开始转码任务 job_id=7 file_id=42 attempt=1
  msg=转码失败，安排重试 ... error_code=no_video_stream backoff=1s
  ... attempt=3 → 进入终态
  ```

  用户等了 3 次重试才拿到失败，文件从头到尾不可能是视频。

- **影响**：纯音频（m4a/m4b）、图片（HEIC/AVIF）都能走完整条上传链路并占用转码队列；每次都消耗下载、ffprobe、重试与磁盘，最终落到 `failed` 并污染 DLQ 统计。由于错误码是 `no_video_stream`，排查时看起来像「视频损坏」，掩盖了真正原因（上传类型判断错误）。

- **原因**：`ftyp` 是 ISO-BMFF 容器的公共 box，MP4、M4A、HEIC、AVIF 都有；真正区分格式的是 `ftyp` 之后的 4 字节 major brand（文件偏移 8–12）。旧实现只检查前 8 字节：

  ```go
  // service/file.go（旧）
  if len(prefix) >= 12 && string(prefix[4:8]) == "ftyp" {
      return "video/mp4"
  }
  ```

  校验链路上另外两道检查（HEAD 的 `Content-Type`、声明的 `Content-Type`）都只证明「客户端说是 mp4」，不证明「里面有视频流」，所以三道检查全部放行。

- **解法**（5.9，已实现，提交 `99370a7`）：读 major brand 分流，`M4A `/`M4B `/`M4P ` → `audio/mp4`，`heic`/`heix`/`heim`/`heis`/`hevc`/`hevx`/`mif1` → `image/heic`，`avif`/`avis` → `image/avif`；未知 brand 仍按 `video/mp4`，避免误伤 3gp 等合法容器。complete 侧不改协议：探测结果与声明不一致就走已有的 415（`error_code=magic`），任务不会入队。

  ```go
  if len(prefix) >= 12 && string(prefix[4:8]) == "ftyp" {
      switch string(prefix[8:12]) {
      case "M4A ", "M4B ", "M4P ":
          return "audio/mp4"
      case "heic", "heix", "heim", "heis", "hevc", "hevx", "mif1":
          return "image/heic"
      case "avif", "avis":
          return "image/avif"
      }
      return "video/mp4"
  }
  ```

  不变量：**入队前，容器 brand 必须与「有视频流」一致**；不能把判断推给下游 ffprobe。

- **怎么提前发现**：`TestDetectMIME` 增加了 m4a/m4b/HEIC/heix/AVIF 与 mp42/avc1/未知 brand 的样本；`TestFileServiceCompleteRejectsAudioOnlyContainer` 在 complete 层断言 m4a 冒充 mp4、HEIC 冒充 png 都返回 415、`error_code=magic`、不写转码行、不复制正式对象。原则：**容器魔数只能证明「是这类容器」，不能证明「有需要的流」**；凡是靠下游解析器（ffprobe/ffmpeg、图片解码器）才能发现的问题，尽量在入口用同一维度先挡，否则错误会晚到、且分类失真。

- **关联**：[service/file.go](../service/file.go) 的 `detectMIME`、`Complete`；[service/file_test.go](../service/file_test.go) 的 `TestDetectMIME`、`TestFileServiceCompleteRejectsAudioOnlyContainer`；`openspec/changes/archive/2026-12-08-add-file-upload/tasks.md` 的 5.9；[test-report.md](test-report.md) §10。

## 2026-12-08 complete 与 delete 竞态，R2 留下无主正式文件（跨系统无补偿）

- **现象**：同一个 pending 文件，`complete` 和 `DELETE /files/:id` 并发。两边都不报错，但数据库行被删了，R2 里却多出一个正式文件，永远没人清理。

  ```text
  文件 42：incoming/1/42（临时）、files/1/42（正式）；数据库第 42 行 status=pending

  complete：校验通过 → Copy incoming/1/42 → files/1/42   （R2 有正式文件，DB 仍 pending）
  delete  ：读快照 status=pending → UPDATE 第 42 行为 deleted → 删 incoming/1/42
  complete：UPDATE ... WHERE status='pending' → 命中 0 行 → 重查 ErrNotFound → 返回失败

  最终：DB 无第 42 行；R2 仍有 files/1/42        ← 残留
  ```

  `complete` 对用户返回冲突/失败，`delete` 返回成功；日志里只有一次正常的 complete 失败，看不出有对象泄漏。

- **影响**：R2 存储只增不减，按量计费；这个对象既不在数据库里，也不计入用户配额，成为黑账。头像的正式对象在**公开桶**，key 规则固定为 `avatars/{userID}/{fileID}`、ID 可猜，数据库删了记录后仍可能被直接访问（取决于桶策略）；私有桶的附件只是空间浪费。每次「上传完成与删除恰好重叠」漏一个，长期累积。

- **原因**：`complete` 的最后一步是条件更新：

  ```go
  // repository/file.go
  UPDATE files SET status='ready', ... WHERE id=? AND user_id=? AND status='pending'
  ```

  并发 delete 已把行改成 `deleted`（GORM 软删还会再过滤 `deleted_at IS NULL`），所以命中 0 行。此时 [service/file.go](../service/file.go) 的 `rows != 1` 分支只做一件事——重查是不是已经 `ready`（另一个 complete 赢了）；不是就返回失败，**不会删掉自己刚复制的正式文件**。代码默认「输给的是另一个 complete，final key 属于赢家，不能删」，但无法区分对手其实是 delete；delete 侧读到快照仍是 pending，也只删临时文件。根因是 `Copy`（改 R2）和 `UPDATE`（改数据库）跨两个系统，没有事务能包住，中间的失败没人补偿。

  为什么不直接禁止删除 pending：pending 是用户取消/失败重试的唯一清理入口，也是 janitor 过期回收的对象；禁止后竞态只是换成「janitor vs complete」，而进程在复制后、改库前崩溃时根本没有任何对手，正式文件照样残留。问题不在某个入口，而在缺失补偿。

- **解法**（3.7，已实现，提交 `3c14957`）：`rows != 1` 分支重查后按结果处理——`ready` 说明对手是另一个 complete，保留；其余（`ErrNotFound` 记录被删、或被 janitor 标成终态）没有记录会指向这个 key，删掉自己刚复制的 `FinalBucket/FinalKey`：

  ```go
  if rows != 1 {
      if f2, e2 := s.files.FindByIDAndUser(ctx, file.ID, userID); e2 == nil &&
          f2.Status == models.FileStatusReady {
          return completeResult(f2), nil
      }
      _ = s.store.Delete(ctx, file.FinalBucket, file.FinalKey) // 清理无主正式对象
      return nil, ErrInvalidStatus
  }
  ```

  同时 `repository.DeleteIfUnused` 增加 `status IN ('pending','ready')` 条件，删除只作用于这两种正常状态。不变量：**数据库里没有的行，R2 里不能留下对应的 `files/`/`avatars/` 对象**。`err != nil` 分支已有同样的补偿，本次只补 0 行分支。

  2026-12-08 落地：`DeleteIfUnused` 条件已加，原失败用例 `TestFileRepositoryDeleteIfUnused/rejected_不可删` 转 PASS；迟到 complete 的三条分支（被删、被 janitor 置 rejected、对方已 ready）全部通过。

  进程在复制后、改库前崩溃仍会残留，属于看门狗/生命周期清理范畴（R2 前缀过期规则或定期对账），不在 3.7 验收内。

- **怎么提前发现**：单线程测试永远发现不了，必须真库并发交替跑 complete/delete。task 3.7 的验收用例：`TestFileServiceCompleteRaceLostToDelete`、`TestFileServiceCompleteRaceLostToJanitor`、`TestFileServiceCompleteRaceLostToComplete`、`TestFileRepositoryDeleteIfUnused/rejected_不可删`，断言「DB 无行时桶里没有 `files/`/`avatars/` 残留」。检查思路：凡是「改数据库 + 改 R2/Kafka/文件」的多步操作，问一句「中间失败或被杀，谁来收尾」；没有答案就按补偿处理。

- **关联**：[service/file.go](../service/file.go) 的 `Complete`/`Delete`；[repository/file.go](../repository/file.go) 的 `CompleteIfPending`、`DeleteIfUnused`；`openspec/changes/archive/2026-12-08-add-file-upload/tasks.md` 的 3.7；上文「2026-12-08 并发 presign 绕过上传配额」中的跨系统/收尾讨论。

## 2026-12-08 janitor 领取与标记分两步，两个实例会重复处理同一批 pending（锁只在事务内有效）

- **现象**：两个 janitor 同时跑 `RunOnce`，同一批过期 pending 被两边都领到；`incoming/` 对象被删两次（R2 幂等，不报错），`RejectIfPending` 只有一方更新成功，另一方逐行打「标记过期上传失败」告警，`cleaned` 计数也只算到一次。没有用户可见错误，测试里也只表现为日志噪音和计数偏小。

  ```text
  janitor A：SELECT ... FOR UPDATE SKIP LOCKED → 领到 [7,8,9]（语句结束，锁释放）
  janitor B：SELECT ... FOR UPDATE SKIP LOCKED → 同样领到 [7,8,9]
  A：Delete incoming/7..9；RejectIfPending(7/8/9) → 9 行
  B：Delete incoming/7..9（重复）；RejectIfPending(7/8/9) → 0 行，逐行告警
  ```

- **影响**：重复删除对象浪费 R2 请求与费用；`cleaned` 返回值偏小，监控看不出实际清理量；每轮刷一批无意义的「标记失败」日志，掩盖真正的失败。单行处理本身不会把 `complete` 抢走的文件误标（条件更新会返回 0），所以没有数据错误，但批量领取失去意义，扩容多个 janitor 只会放大重复。

- **原因**：[repository/file.go](../repository/file.go) 的旧 `ClaimExpiredPending` 只有一条 `SELECT ... FOR UPDATE SKIP LOCKED`，没有事务包裹：

  ```go
  // 旧实现：单条 SELECT，语句结束锁就释放
  err := r.db.WithContext(ctx).
      Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
      Where("status = ? AND expires_at <= ?", pending, now).
      Find(&files).Error
  ```

  PostgreSQL 的行锁只在事务内有效，自动提交模式下 `SELECT` 一结束锁就没了，所以 `SKIP LOCKED` 只对「同一瞬间正在执行 SELECT 的另一方」生效，对随后逐行 `RejectIfPending` 的一方完全不设防。领取与标记是两次独立写操作，中间没有原子性。

- **解法**（3.8，已实现，提交 `3c02061`）：把领取与标记收进同一个事务——`SELECT ... FOR UPDATE SKIP LOCKED` 选行后，立即在**同一事务**里批量 `UPDATE ... SET status='rejected', expires_at=NULL WHERE id IN (...)`，提交前锁不释放，另一个 janitor 的 `SKIP LOCKED` 会直接跳过这些行；`janitor.RunOnce` 改为只删除已领取行的 `incoming/` 对象，不再逐行调用 `RejectIfPending`。

  ```go
  err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
      tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
          Where("status = ? AND expires_at IS NOT NULL AND expires_at <= ?", pending, now).
          Order("expires_at,id").Limit(limit).Find(&files)
      return tx.Model(&models.File{}).Where("id IN ?", ids).Updates(map[string]any{
          "status": rejected, "expires_at": nil,
      }).Error
  })
  ```

  不变量：**被领取的行在提交时已经是 `rejected`，别的 janitor 不可能再领到同一行**。

- **怎么提前发现**：`TestFileRepositoryClaimExpiredPending` 断言领取后行已是 `rejected`、`expires_at` 清零，且第二次领取为空；`TestFileRepositoryClaimExpiredPendingConcurrent` 用两个 goroutine 各循环领取 20 行，断言每个 ID 只出现一次、最终全部 `rejected`；`TestFileJanitorRunOnceCleansExpiredPending` 断言每行只删一次对象。旧实现下并发用例会稳定失败（行不被标记，反复领到）。原则：看到 `FOR UPDATE`/`SKIP LOCKED` 先问一句「这条语句在事务里吗」，不在事务里就只是一次性快照锁。

- **关联**：[repository/file.go](../repository/file.go) 的 `ClaimExpiredPending`；[service/janitor.go](../service/janitor.go) 的 `RunOnce`；[repository/file_test.go](../repository/file_test.go)、[service/janitor_test.go](../service/janitor_test.go)；`openspec/changes/archive/2026-12-08-add-file-upload/tasks.md` 的 3.8；上文 3.6/3.7 条目。

## 2026-12-08 并发 presign 绕过上传配额（check-then-act）

- **现象**：同一个用户并发发起 presign，每个请求都读到相同的旧计数，都判断「没超」，然后全部插入。没有报错，接口全部返回成功并各给一个预签名 URL。

  ```text
  上限：pending 5 条 / 10240 字节；已有 4 条
  请求 A：COUNT=4 → 通过 → INSERT → 5 条
  请求 B：COUNT=4 → 通过 → INSERT → 6 条   ← 超限，但没有任何错误
  ```

  50 个并发同时抢时，可能多出几十条 pending，数量上限和字节配额都被突破。

- **影响**：每条多余的 pending 记录都是一张可用的上传通行证，用户可以真的把声明的字节数传进 R2，绕过配额；pending 过期后 janitor 会清理，但只要用户调用 complete，就变成正式文件永久超限。多出来的 pending 还会被 `SumQuotaBytes` 计入已用配额，导致该用户之后的正常 presign 更早被拒。全程静默，日志和响应都看不出异常。

- **原因**：[service/file.go](../service/file.go) 的 `Presign` 把检查与写入拆成三条独立语句，各自自动提交，中间没有任何事务或锁：

  ```go
  pending, _ := s.files.CountPending(ctx, userID)    // 语句 1
  used, _ := s.files.SumQuotaBytes(ctx, userID)      // 语句 2
  if pending < max && used+size <= quota {           // 应用层判断
      s.files.CreatePending(ctx, &file)              // 语句 3
  }
  ```

  数据库只保证单条语句原子，不知道这三条是一组的；普通 `SELECT` 走 MVCC 快照、不加锁，所以两个请求都能读到「插入前」的计数。数据库也没有「每用户总量」约束（`CHECK` 无法跨行求和），配额规则完全活在应用代码里，所以超出时不会有任何 DB 错误。即使把三条语句包进同一个事务也不够：`READ COMMITTED` 下两个事务仍会各自读到旧值再插入（写偏斜）。

- **解法**（3.6，已实现）：把「检查 + 插入」收进仓储的同一个事务，并先锁住用户行：

  ```go
  // repository/file.go
  // CreatePendingWithinQuota 在事务内先 SELECT id FROM users WHERE id=? FOR UPDATE，
  // 再统计 pending 数与 pending+ready 字节，未超限才 INSERT；超限返回 ErrQuotaExceeded。
  func (r *fileRepository) CreatePendingWithinQuota(ctx context.Context, file *models.File, maxPending, maxQuotaBytes int64) error
  ```

  锁对象选 `users` 行而不是 pending 行：pending 行是已存在的数据，锁不住「即将插入的新行」，PostgreSQL 也没有 MySQL 的间隙锁。后到的请求会阻塞在锁查询上，等前一个事务提交后重新统计，看到新值才会被拒。service 侧把 `CountPending`/`SumQuotaBytes`/`CreatePending` 三次调用换成一次新方法，`ErrQuotaExceeded` 再映射成现有的 429/42900。

  同类的「读后写」问题还有 3.7（complete vs delete 的跨系统残留）和 3.8（janitor 并发领取同一批），处理方式分别是收尾补偿与 `FOR UPDATE SKIP LOCKED`。

- **怎么提前发现**：`TestFileRepositoryCreatePendingWithinQuota` 覆盖数量上限与字节配额边界；`TestFileRepositoryPresignQuotaConcurrent` 用 50 个 goroutine 同时调用，两个子用例分别卡数量（期望恰好 5 次成功）和字节（恰好 3 次成功），并断言最终 `CountPending`/`SumQuotaBytes` 不超限。修复前该测试编译失败（方法不存在），补上后已通过：

  ```bash
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
    go test -race ./repository -run 'TestFileRepository(CreatePendingWithinQuota|PresignQuotaConcurrent)'
  ```

  原则：只要看到「先 SELECT 再根据结果 INSERT/UPDATE」，就按 `docs/adversarial-checklist.md` 的并发项做多轮压测；`-race` 检测不到这种数据库层竞态。

- **关联**：[repository/file_quota_test.go](../repository/file_quota_test.go)；[service/file.go](../service/file.go) 的 `Presign`；[repository/file.go](../repository/file.go)；`openspec/changes/archive/2026-12-08-add-file-upload/tasks.md` 的 3.6–3.8；上文「2026-12-02 UPDATE 影响行数为 0」的 TOCTOU 讨论。

## 2026-12-05 负缓存挡住重复 ID，挡不住并发首访和随机 ID

- **现象**：同一套负缓存下，两个并发用例给出不同结果：

  ```text
  不同 ID 并发穿透：1000 个请求，数据库 posts 查询 1000 次
  同 ID 并发穿透：    50 个请求，数据库 posts 查询 50 次
  ```

  第一个是缓存的结构性边界；第二个是缺陷——50 个请求同时访问同一个不存在的 id，负缓存还没写进去，全部落到数据库。顺序重复访问则是正常的：`TestCachePenetration` 200 次只查库 1 次。

- **影响**：刷接口时每次换一个不存在的 id，就能完全绕过负缓存，把压力直接打到数据库；热点文章 key 过期的一瞬间，同 key 的并发首访也会全部查库（缓存击穿）。负缓存只记「不存在」，对已发布文章不生效。

- **原因**：负缓存是「查库确认不存在之后」才写，从第一个请求 miss 到 miss key 落盘之间有一个时间窗，窗口内的并发请求都会查库。不同 id 各自都是首次访问，本来就全部 miss。负缓存解决的是「同一个 id 的重复访问」，不是并发首访或随机 id。

- **解法**：

  1. **同 ID 并发用 singleflight 合并**。只包 `Get` 的查库段，缓存命中的快速路径保持在外层（命中路径每次都要单独查 `view_count`，合并没有意义）。等待者共享赢家的结果，避免重复查库和重复写缓存：

     ```go
     v, err, _ := s.sf.Do(strconv.FormatUint(uint64(postID), 10), func() (any, error) {
         post, err := s.posts.FindPublishedByID(ctx, postID)
         if errors.Is(err, repository.ErrNotFound) {
             if err := s.cache.Set(ctx, cache.PostMissKey(postID), []byte{1}, missTTL); err != nil {
                 s.warnCache("set", postID, err)
             }
             return nil, ErrPostNotFound
         }
         if err != nil {
             return nil, err
         }
         if data, err := json.Marshal(newPostSnapshot(post)); err == nil {
             if err := s.cache.Set(ctx, cache.PostDetailKey(postID), data, detailTTL()); err != nil {
                 s.warnCache("set", postID, err)
             }
         }
         return post, nil
     })
     if err != nil {
         return nil, err
     }
     // 关键：Do 把同一个 *models.Post 发给所有等待者，
     // applyViewCount 会改 ViewCount —— 每个调用方必须拿副本，否则 -race 报竞争。
     post := *v.(*models.Post)
     return s.applyViewCount(ctx, &post), nil
     ```

     `golang.org/x/sync` 已在 `go.mod` 中（indirect），import 后 `go mod tidy` 会转成直接依赖。

  2. **不同 ID 只能靠入口防护**。缓存结构本身挡不住随机 id：布隆过滤器可以提前挡掉不存在的 id，但位不可删除、多实例需同步；已排期 6.11 作为练习引入进程内实现（单实例），设计见 `openspec/changes/add-scale-and-query/design.md` §11。部署层仍建议 IP/账号限流兜底。

- **怎么提前发现**：`TestCachePenetrationConcurrentSameID`（当前红，修后应 DB 查询 1 次）、`TestCachePenetrationManyDistinctIDs`（固定「不同 ID 挡不住」的现状，避免误以为负缓存是万能的）、`TestCachePenetration`（顺序重复访问）。

  ```bash
  TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
    go test -race ./service -run 'TestCachePenetration' -v -count=1
  ```

- **关联**：[post_cache_penetration_burst_test.go](../service/post_cache_penetration_burst_test.go)；[post.go](../service/post.go) 的 `Get`；下一条「缓存五坑」表的击穿行；`openspec/changes/add-scale-and-query/tasks.md` 任务组 6。

## 2026-12-05 缓存五坑：先复现再修（任务组 6 实验清单）

这篇是**预演**，不是已经踩到的坑：先写一个「裸缓存」版本（查库、回填、命中直接返回，不加任何防护），让下面五个问题真实出现，再逐项修复。每个实验都要先看到「修前」的数字，修完再看「修后」。

| 实验 | 怎么复现 | 修前 | 修复 | 修后 |
|---|---|---|---|---|
| 穿透 | 500 并发请求不存在的 `id=999999` | DB 查 500 次 | 查库确认不存在后写 miss key，TTL 10s | DB 查 1 次 |
| 击穿 | 50 并发请求同一个不存在的 `id`（或同一热点 key 刚过期） | DB 查 50 次 | `singleflight` 合并同 key，详见上一条「负缓存挡住重复 ID」 | DB 查 1 次（测试已写好，待实现） |
| 雪崩 | 100 个 key 同一时刻写入、TTL 都是 60s | 同一秒 100 个 key 集体过期 | 实际 TTL = 60s + 0–15s 随机抖动 | 过期分散到 60–75s |
| 脏读 | 读一次 → 改标题 → 再读 | TTL 到期前一直返回旧标题 | Update/Publish/Delete 成功后删 detail 和 miss key | 写后第一次读就是新值 |
| 故障/慢响应 | `docker compose stop redis`；fake store 延迟 200ms | 500，或请求卡 200ms+ | 启动 Ping 失败注入 Noop；50ms 超时、不重试、错误当 miss | 仍 200，额外延迟 ≤50ms |

**复现夹具**

- fake `cache.Store`：记录 `Get/Set/Del` 次数，支持注入错误和延迟；记录每个 key 的 `expireAt`，可在不真等 60s 的情况下验证抖动。
- 查库次数：GORM 查询回调 `atomic.AddInt64`，或在 service 测试里用计数版 repository fake。口径只数文章详情/浏览量查询，不数夹具 setup。

**跑法**

```bash
TEST_DATABASE_URL='postgres://blog:blog@localhost:5433/blog_test?sslmode=disable' \
  go test ./service -run 'TestCache' -v -count=1

docker compose up -d --wait redis && docker compose exec redis redis-cli ping   # PONG
docker compose stop redis                                                        # 再跑接口，仍应 200
```

**怎么提前发现**

建议测试名：`TestCachePenetration`、`TestCachePenetrationConcurrentSameID`（击穿/并发首访）、`TestCachePenetrationManyDistinctIDs`（随机 ID 边界）、`TestDetailTTLRange`、`TestInvalidationDeletesBothKeys`、`TestCacheErrorDegradesToDatabase`、`TestCacheDownDegradesToDatabase`。先确认修前指标（50 次、旧标题）真实出现，再写修复。

**关联**

`openspec/changes/add-scale-and-query/tasks.md` 6.1–6.9；[adversarial-checklist.md](adversarial-checklist.md) 的并发、异常故障、生命周期项。

## 2026-12-04 驱动超时错误不包 DeadlineExceeded，慢请求被报成 500

- **现象**：6.8 观测探针用事务锁住 `posts` 表，让 INSERT 卡住，3 秒后请求返回 `500/50000` 而不是 `504/50400`：

  ```text
  SQL executed  duration=2999.877ms  INSERT INTO "posts" ...
  create post failed  err="timeout: context deadline exceeded; sql: transaction has already been committed or rolled back"
  http_request  status=500  latency=3001.86ms
  ```

- **影响**：数据库慢查询、锁等待等超时场景会被客户端当成 500 服务端错误；监控里 504 指标失真，访问日志也记成 500。

- **原因**：pgx 超时后返回的是拼接出来的错误字符串，不满足 `errors.Is(err, context.DeadlineExceeded)`，`respondInternal` 落到 500；timeout 中间件在 `c.Next()` 返回后想补 504，又发现 `Written()==true`，只能跳过。

- **解法**：`respondInternal` 同时检查请求上下文：

  ```go
  if errors.Is(err, context.DeadlineExceeded) ||
      errors.Is(c.Request.Context().Err(), context.DeadlineExceeded) {
      response.Timeout(c, "请求超时")
      return
  }
  ```

  即使驱动错误没包 `DeadlineExceeded`，只要 ctx 已超时就统一 504。

- **怎么提前发现**：`TestRespondInternalMapsDeadlineFromRequestContext` 用「驱动风格错误 + 已过期 ctx」复现；6.8 的锁表探针能稳定触发真实链路。

- **关联**：`handlers/errors.go`、`handlers/errors_test.go`、tasks 6.8。

## 2026-12-04 装配漏字段：deps.postSvc 为 nil，服务活不过 5 秒

- **现象**：SIGTERM 探针里服务 22ms 就退出，退出码 2，20 次浏览一条都没落库（`view_count=0`）：

  ```text
  panic: runtime error: invalid memory address or nil pointer dereference
  service.(*PostService).FlushViews(...)      service/post.go:286
  service.(*PostService).FlushAllViews(0x0, ...)   ← 接收者是 nil
  internal/app.Run.func2()                    app.go:70
  ```

  另外单独起进程实测：不发任何请求，7 秒内也会崩——ticker 第一次触发（5s）调 `FlushViews` 就 panic。

- **影响**：任何用 `build()` 装配起来的实例都活不过第一个落库周期；停机时 `FlushAllViews` 同样 panic，内存里的浏览量全部丢失。单测全绿，因为 service 测试传的是真实例，而装配层没人检查。

- **原因**：`build()` 里创建了 `postSvc`，但 `deps` 字面量漏了这个字段，`d.postSvc` 保持零值 `nil`。Go 允许带字段名的结构体字面量省略字段，方法调用 `d.postSvc.FlushAllViews(...)` 也能编译，直到方法体读 `s.counter` 才在运行时报空指针。

- **解法**：把同一个实例装进 deps：`d.postSvc = postSvc`。不能为了填字段再 `NewPostService` 一次——handler 和后台落库必须共享同一个 `counter.Counter`。

- **怎么提前发现**：`TestBuildWiresDependencies` 增加 `d.postSvc != nil` 断言；进程级探针（起服务 → 20 次详情 → SIGTERM）能同时看到 5s ticker、停机 FlushAll、日志排空三件事。

- **关联**：提交 `12d52e3`（5.2 引入字段但漏装配）、tasks 5.3、`internal/app/build_test.go`。

## 2026-12-02 连接池无上限：1000 并发开始报错，10000 压垮 Docker 运行时

- **现象**：用 100 / 1000 / 10000 并发压 publish、get、list 三个路径。100 全部成功；1000 开始出现连接失败；10000 直接把本地 colima 里的 dockerd 压垮，之后所有请求都是 `connection refused`，只能 `colima restart` 恢复。

  ```text
  publish n=1000   ok=939   fail=61
  get     n=1000   ok=976   fail=24
  list    n=1000   ok=885   fail=115
  firstErr: failed to connect to `user=blog database=blog_test`:
            127.0.0.1:5433: connect: connection refused
  ```

  同一台机器把池上限设为 20 后，10000 并发三个路径全部成功（publish 424ms、get 798ms、list 986ms），代价是请求排队。

- **影响**：并发上来后客户端看到 500，而不是「等一会儿成功」；极端情况下数据库守护进程被连接风暴拖垮，同机其他容器一起受影响。100 的余量看起来很大，但 PG `max_connections=100`、`superuser_reserved_connections=3`，留给我们的大约只有 87 个槽位。

- **原因**：`db.New` 没有设置连接池参数，`database/sql` 默认 `MaxOpenConns=0`（不限制）、`MaxIdleConns=2`。需要连接时它不停新建，超过 PG 上限后直接返回错误；并发越高，dial 风暴越猛。

  ```go
  // 旧写法：只有 gorm.Open，没有任何池参数
  conn, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{Logger: gormLog})
  ```

  测试侧还有一个放大因素：`newTestPostService` 的 cleanup 只 `TRUNCATE`，不关闭 `sql.DB`，同一个进程里串行跑多个测试时，前一个池的空闲连接会一直占着 PG 槽位，失败率被抬高。

- **解法**（已实施，对应任务 5.10）：给连接池加上限并走配置：

  ```go
  // db.WithPool 在 gorm.Open 之后作用于底层 sql.DB
  sqlDB.SetMaxOpenConns(25)        // 默认值；PG max_connections=100，多实例按实例数分摊
  sqlDB.SetMaxIdleConns(10)
  sqlDB.SetConnMaxLifetime(30 * time.Minute)
  sqlDB.SetConnMaxIdleTime(10 * time.Minute) // 空闲连接到期归还 PG 槽位
  ```

  参数通过 `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` / `DB_CONN_MAX_LIFETIME` / `DB_CONN_MAX_IDLE_TIME` 覆盖，启动时校验 `0 <= idle <= open`、`lifetime > 0`、`idle_time > 0`。测试 helper 的 cleanup 补了 `sqlDB.Close()`。压测时用 `STRESS_POOL` 对比「无上限失败」与「有上限排队」，不要长期留在仓库里。

- **怎么提前发现**：压测至少覆盖 100 / 1000 两级，断言 0 失败；池命中上限时应表现为 `WaitCount` 增加、请求变慢，而不是返回错误。单测 `TestWithPoolSetsLimit`、`TestWithPoolQueuesConcurrentQueries` 覆盖上限生效与排队，`TestWithPoolStatsTrace`（`go test -v` 运行）直接打印 `Open/InUse/Idle/WaitCount` 的变化；配置侧由 `TestLoadPoolDefaults`、`TestLoadPoolEnvOverride` 与 `TestLoadValidation` 的非法值用例守门。同时观察 `pg_stat_activity` 连接数是否贴近 `max_connections`。

- **关联**：[db/db.go](../db/db.go) 的 `WithPool`；[config/config.go](../config/config.go)；[service/post_test.go](../service/post_test.go) 的 `newTestPostService`；`openspec/changes/add-post-lifecycle/tasks.md` 的 5.10、6.1；[adversarial-checklist.md](adversarial-checklist.md) 的并发项。

### 附：连接池是什么（第一次接触时的笔记）

- **不是缓存**：缓存存查询结果，连接池存可复用的数据库连接；借到连接后仍然要执行 SQL。
- **为什么建连接贵**：TCP 三次握手 + 数据库认证；PostgreSQL 每条连接还对应一个服务端后端进程，占几 MB 内存和进程槽位。每个请求都重建的话，100 QPS 就是每秒上百次握手和认证。
- **一条因果链**：建连接贵 → 复用连接 → 必须有上限（否则并发把 PG 的 `max_connections` 打满）→ 上限满了排队 → 对外表现为延迟升高，而不是 503 雪崩。
- **两量两时**：

  | 参数 | 值 | 记法 | 理由 |
  |---|---|---|---|
  | `MaxOpenConns` | 25 | 最多几条 | PG 全局 100，按实例数分摊，留迁移/运维余量；`0` 表示无限制 |
  | `MaxIdleConns` | 10 | 闲时留几条 | 保留热连接，避免用完就关、下次重连 |
  | `ConnMaxLifetime` | 30m | 总寿命 | 链路上的空闲超时可能单方面断开连接，主动换掉 |
  | `ConnMaxIdleTime` | 10m | 空闲寿命 | 空闲连接到期关闭，归还 PG 槽位 |

- **池满与观测**：请求在池里排队，`WaitCount` 只增不减、`WaitDuration` 累计增长；采样能看到 `Open=3 InUse=3 Idle=0 WaitCount=6`（上限 3、9 个并发），活干完后收敛到 `Open=1 Idle=1`（只留 `MaxIdleConns` 条）。等太久由请求超时截成 504。
- **事务与连接**：`Begin` 借走一条，`Commit`/`Rollback` 才归还；漏 rollback、`rows` 没 `Close` 都会一直占着连接。
- **30 秒口述版**：`sql.DB` 本身就是连接池。建连接要握手、认证，PG 还要为每条连接起后端进程，所以请求借连接、用完归还。我们设了最多 25、闲时留 10、寿命 30 分钟、空闲 10 分钟回收；25 是按 PG 的 100 个全局连接除以实例数留余量算的。池满时请求排队，超过请求超时返回 504，而不是把数据库打崩。观测看 `Stats()` 的 `Open/InUse/Idle/WaitCount`。

## 2026-12-02 非作者访问一律 403，泄漏草稿存在性

- **现象**：非作者对一篇 `draft` 调用发布、更新或删除接口时返回 403；对不存在的 id 返回 404。攻击者可以据此枚举出哪些 id 是草稿。

  ```text
  PATCH /posts/7/publish  (B 的 token，7 是 A 的草稿)  -> 403 code=40300
  PATCH /posts/99999/publish                           -> 404 code=40400
  ```

- **影响**：草稿的「存在性」被泄露。按规格，草稿对非作者应该伪装成 404；403 等于告诉对方「这篇存在，只是不给你看」。

- **原因**：发布功能的预查询只取了 `id`、`user_id`，没有 `status`，无法区分「他人的已发布文章」和「他人的草稿」，于是所有非作者都被统一判成 403：

  ```go
  // 旧写法：预查询拿不到状态，只能一刀切
  err := r.db.WithContext(ctx).
      Select("id", "user_id").
      First(&post, "id = ?", id).Error
  ```

  更新和删除也各写了一份 `if existing.UserID != userID { return ErrForbidden }`，三处规则不一致。

- **解法**：预查询补上 `status`，抽出 `checkAuthor` 统一定义：

  ```go
  func (s *PostService) checkAuthor(post *models.Post, userID uint) error {
      if post.UserID == userID {
          return nil
      }
      if post.Status == models.PostStatusPublished {
          return ErrForbidden // 已发布本来公开，403 不泄露额外信息
      }
      return ErrPostNotFound // 草稿/已删除一律 404，不暴露存在
  }
  ```

  Update、Delete、Publish 三处都改为调用它，规则只有一份。

  顺带一个易错点：`FindByIDForAuthor(ctx, postID, userID)` 两个参数都是 `uint`，调用时写成 `(ctx, userID, postID)` 编译不会报错，只会稳定返回 404。接口注释里的参数名当时也是反的。

- **怎么提前发现**：可见性矩阵，逐行断言状态码：非作者读/改/删草稿 → 404，非作者改/删已发布 → 403，作者操作自己的草稿 → 200，已删除文章 → 404。

- **关联**：[service/post.go](../service/post.go) 的 `checkAuthor`、`loadPublishTarget`；[repository/post.go](../repository/post.go) 的 `FindForAuth`；[service/post_test.go](../service/post_test.go) 的 `TestPublishPost`、`TestUpdatePostVisibility`、`TestDeletePostVisibility`；提交 `07e810a`、`df996dc`。

## 2026-12-02 UPDATE 影响行数为 0 ≠ 没有变化

- **现象**：更新接口偶尔返回 404，作者确认自己没删过文章；也有人以为「提交的值和数据库一样，所以影响 0 行」。两种理解都不对。

- **影响**：如果按「0 行 = 值没变，可以当成功」处理，会把并发软删后的更新伪装成 200；如果按「0 行 = 数据库故障」处理，又会返回 500。状态码和实际结果对不上。

- **原因**：PostgreSQL 的 `UPDATE` 返回的是**匹配到的行数**，即使新旧值完全相同也会写一个新版本并计 1（MySQL 默认才是 changed rows 语义）。影响 0 行只说明预查询之后这一行不再满足 `WHERE`：

  ```sql
  -- 0 行意味着：行不存在、已软删，或 user_id 已经不是当前用户（预查询之后的 TOCTOU）
  UPDATE posts SET title = $1
  WHERE id = $2 AND user_id = $3 AND deleted_at IS NULL;
  ```

- **解法**：`WHERE` 里的所有权/删除条件是并发正确性的真正防线；预查询只负责给出友好状态码。0 行按上下文处理：

  - 更新/删除：直接 `ErrPostNotFound`（文章已被并发删除或易主）；
  - 发布：重读一次，若已 `published` 视为幂等成功（别人先发布了），否则 404（被删了）。

  ```go
  rows, err := s.posts.Publish(ctx, postID, userID)
  if err != nil {
      return err
  }
  if rows == 1 {
      return nil
  }
  // rows == 0：重读判断是「别人先发布」还是「文章被删」
  post, err = s.loadPublishTarget(ctx, postID, userID)
  ```

  另外，本项目没有转让作者的接口，「易主」只是防御性考虑；真正会发生的竞争是并发软删。

- **怎么提前发现**：并发测试必须循环多轮，并在查询和写入之间用另一条连接制造删除（GORM 查询回调），断言 `RowsAffected == 0` 的分支返回 404 而不是 500。

- **关联**：上文「2026-12-01 并发更新丢字段（lost update）」——同一段更新逻辑的另一个坑（整行写回）；[service/post_test.go](../service/post_test.go) 的 `TestUpdatePostConcurrent`、`TestDeletePostConcurrentDelete`、`TestPublishPostConcurrent`；[adversarial-checklist.md](adversarial-checklist.md) 的并发项。

## 2026-12-02 公开读路径未收口：草稿可读、列表全量拉 content

- **现象**：公开列表 `GET /posts` 能返回 `draft`；列表每条都带完整 `content`，数据量大时响应体线性膨胀。收紧成只读 published 后，10 个 service 测试和 11 个 handler 测试集体失败——它们的夹具默认创建的是草稿。

  ```text
  # 收紧前：列表里的 status 可能是 draft
  {"id":3,"title":"草稿","content":"..."}

  # 收紧后：列表八字段摘要，不含 content
  {"id":3,"title":"...","status":"published","view_count":12,...}
  ```

- **影响**：草稿内容泄露给匿名用户；列表响应随正文大小和条数线性增长，10 万行时既占带宽又占内存。

- **原因**：handler 一直复用「查全部」的 repository 方法，没有 `status` 过滤；查询用 `Select *`，把正文也读了出来。测试夹具沿用迭代 1 的「创建即草稿」假设，没有随可见性规则更新。

- **解法**：公开入口统一走 repository 的公开方法，列表只取摘要列：

  ```go
  // repository：公开读
  r.db.WithContext(ctx).
      Where("status = ?", models.PostStatusPublished).
      Preload("User", selectUserPublic).
      Find(&posts)

  // 列表只 Select 摘要列，不读 content
  Select("id", "title", "user_id", "status", "view_count", "created_at", "updated_at")
  ```

  响应改用八字段 `postSummaryResponse`（id/title/user_id/username/status/view_count/created_at/updated_at），详情接口才返回 `content`。评论的存在性检查也从「任何文章」改为 `FindPublishedByID`。夹具统一改为创建后置为 `published`。

- **怎么提前发现**：列表测试断言响应不含 `content`、只含 published；repository 测试断言摘要字段为空、`User` 只加载 id/username；数据量验收时用 `EXPLAIN (ANALYZE, BUFFERS)` 和响应字节数观察。

- **关联**：[repository/post.go](../repository/post.go) 的 `ListPublished`、`FindPublishedByID`；[handlers/post_dto.go](../handlers/post_dto.go) 的 `postSummaryResponse`；[repository/post_test.go](../repository/post_test.go) 的 `TestPostRepositoryListPublished`、`TestPostRepositoryListByAuthor`；[handlers/post_test.go](../handlers/post_test.go) 的 `TestListPostHandler`；提交 `c1f38f4`。

## 2026-12-02 批量 UPDATE ... FROM (VALUES ...) 的占位符类型推断

- **现象**：批量增加浏览量的 SQL 报类型错误；即使类型对了，拼出来的语句也可能是非法的：

  ```text
  ERROR: operator does not exist: bigint + text
  UPDATE posts SET view_count = view_count + v.deltaFROM (VALUES ...) AS v(id, delta)WHERE ...
  ```

- **影响**：浏览量 flush 整批失败，计数无法落库；拼接错误会直接变成 500。

- **原因**：`VALUES` 里不带类型标注的占位符被 PostgreSQL 推断成 `text`，`view_count + text` 没有对应运算符。字符串拼接又容易漏空格（`v.deltaFROM`、`IS NUL`）。此外空 map 没有提前返回，会拼出 `VALUES )` 这种非法 SQL。

- **解法**：每个占位符显式 `?::bigint`，空 map 提前返回，SQL 常量分段拼接并保留空格：

  ```go
  if len(deltas) == 0 {
      return nil
  }

  for id, delta := range deltas {
      values = append(values, "(?::bigint, ?::bigint)")
      args = append(args, int64(id), delta)
  }

  sql := "UPDATE posts SET view_count = view_count + v.delta " +
      "FROM (VALUES " + strings.Join(values, ", ") + ") AS v(id, delta) " +
      "WHERE posts.id = v.id AND posts.deleted_at IS NULL"
  ```

  这样一条语句更新全部文章，已删除的文章被 `deleted_at IS NULL` 自然跳过。

- **怎么提前发现**：repository 集成测试覆盖三 ID 各自累加、第二批累加而非覆盖、软删跳过、不存在的 ID 忽略、空 map 不发 SQL、context 取消、连接池关闭。

- **关联**：[repository/post.go](../repository/post.go) 的 `BatchIncrementViewCount`；[repository/post_test.go](../repository/post_test.go) 的 `TestPostRepositoryBatchIncrementViewCount`；提交 `c1f38f4`。

## 2026-12-02 可选枚举字段：缺失 / null / 空串不是一回事

- **现象**：创建文章时 `status` 默认为 `draft`，但最初实现用了评论的状态常量 `models.CommentStatusPending`，被 posts 表的 CHECK 约束拒绝；handler 也没映射新增的 `ErrInvalidStatus`，错误最终变成 500。同时 `status` 缺失、`"status":null`、`"status":""` 三种输入无法区分。

  ```text
  # 期望：缺失/null -> 201 draft；空串/未知值 -> 400 code=40001
  ```

- **影响**：合法请求可能被 `binding:"required"` 误挡；非法值落库失败返回 500；空串被当成「没传」静默变成 draft，掩盖客户端错误。

- **原因**：可选字段用 `string` 表达不了「没传」，零值和显式空串混在一起；`binding:"required"` 又会把合法的缺省值挡掉。枚举常量直接复制粘贴自评论模块，没有对照 posts 的 CHECK。

- **解法**：请求字段用 `*string`，nil 表示缺失或显式 null，指针指向 `""` 表示显式空串；service 统一校验：

  ```go
  postStatus := models.PostStatusDraft
  if status != nil {
      if *status != models.PostStatusDraft && *status != models.PostStatusPublished {
          return nil, ErrInvalidStatus
      }
      postStatus = *status
  }
  ```

  handler 补两个分支：`ErrInvalidInput -> 400/40000`，`ErrInvalidStatus -> 400/40001`（新增 `response.BusinessBadRequest`）。

- **怎么提前发现**：表驱动测试覆盖缺失/null/draft/published 成功，空串/`archived`/`DRAFT` 返回 40001；handler 测试直接查库确认落库状态。

- **关联**：[service/post.go](../service/post.go) 的 `Create`；[service/errors.go](../service/errors.go) 的 `ErrInvalidStatus`；[handlers/post.go](../handlers/post.go)；[handlers/post_dto.go](../handlers/post_dto.go)；[pkg/response/response.go](../pkg/response/response.go)；[service/post_test.go](../service/post_test.go) 的 `TestCreatePostStatus`；[handlers/post_test.go](../handlers/post_test.go) 的 `TestCreatePostHandlerStatus`。

  同类的错误映射问题：`Create` 创建后的回查曾把 `repository.ErrNotFound` 误映射成 `ErrCommentNotFound`（评论错误跑进文章 service），handler 认不出来会落到 500。修复后由 `TestCreatePostRequeryNotFound` 用 GORM 查询回调模拟回查 miss 来兜底。

## 2026-12-02 SIGTERM 直接切断在途请求（无优雅关闭）

- **现象**：一个 900KB 的慢上传还在进行时对进程执行 `kill -TERM`，客户端立刻报错，进程被信号直接终止：

  ```text
  curl: (55) Send failure: Broken pipe
  慢请求结束后 http=000
  app 退出码=143（128+15）
  日志里没有任何关闭记录
  ```

- **影响**：发布、滚动重启、`docker stop`、K8s 删除 Pod 都会发 SIGTERM；每次都会把在途请求硬切断，客户端看到连接重置或半截响应。请求可能已经写了一半数据库，也可能完全没执行，行为不可预期。

- **原因**：`main` 直接阻塞在 `http.ListenAndServe`，没有注册信号处理。Go 进程对 SIGTERM 的默认行为是立即退出，监听套接字和在途连接随进程一起消失，`defer` 和清理逻辑都不会执行。

  ```go
  // 旧写法：进程收到 SIGTERM 时没有任何机会收尾
  if err := r.Run(fmt.Sprintf(":%d", cfg.Port)); err != nil {
      log.Fatal(err)
  }
  ```

- **解法**：改用 `http.Server`，用 `signal.NotifyContext` 把 SIGINT/SIGTERM 转成 context 取消；`ListenAndServe` 放进 goroutine，主流程用 `select` 等「服务器报错」或「收到信号」；收到信号后调用 `Shutdown`（最多 10 秒）停止接收新请求并等待在途请求，返回后再关闭数据库连接池。`http.ErrServerClosed` 视为正常关闭。

  ```go
  ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
  defer stop()

  serveErr := make(chan error, 1)
  go func() { serveErr <- srv.ListenAndServe() }()

  select {
  case err := <-serveErr:
      if !errors.Is(err, http.ErrServerClosed) { /* 启动失败，退出 */ }
  case <-ctx.Done():
      // 收到信号，走 Shutdown
  }

  shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
  defer cancel()
  _ = srv.Shutdown(shutdownCtx)
  _ = sqlDB.Close()
  ```

  修复后同一场景：请求正常完成（HTTP 201）、进程退出码 0，日志出现「收到退出信号，开始优雅关闭」→「server 已退出」。

- **怎么提前发现**：按 [adversarial-checklist.md](adversarial-checklist.md) 的「生命周期」项做 probe：发一个限速的慢请求，在请求进行中 `kill -TERM`，断言在途请求完成且退出码为 0。普通单元测试覆盖不到，必须真起进程。演示脚本与二进制放在 `/tmp`，不入库；现已抽成 `internal/app/server.go` 的 `serve(ctx, srv, ln, ...)`，由 `internal/app/server_test.go` 覆盖取消与在途请求。

- **关联**：[internal/app/server.go](../internal/app/server.go)、[internal/app/app.go](../internal/app/app.go)；`TestDepsCloseStopsBackgroundGoroutines`、`TestDepsCloseTwiceNoPanic`（`internal/app`）；`openspec/changes/archive/2026-12-02-add-comments-and-production-baseline/` 任务 8.1。

## 2026-12-01 并发更新丢字段（lost update）

- **现象**：两个请求同时更新同一篇文章，一个只改 `title`，一个只改 `content`。50 轮里有 27 轮 title 丢失、22 轮 content 丢失，最终总是一个字段新、一个字段旧。两个请求都返回 200，没有报错。

  ```text
  第 1 轮丢字段: title="新标题" content="旧内容", 期望 "新标题"/"新内容"
  ```

- **影响**：用户的修改看起来保存成功，实际被另一个请求覆盖；错误静默发生，不会自动恢复。

- **原因**：`PostService.Update` 先 `First` 查出整行，改动内存中的字段，再用 `Save()` 写回整行。两个请求的「读 → 改 → 写」交错时，后写的请求把自己读到的旧快照写回，覆盖了对方刚改的列。

  ```go
  // 旧写法：整行写回，content 即使是旧值也会被写入
  if title != nil {
      post.Title = newTitle
  }
  if content != nil {
      post.Content = *content
  }
  if err := s.db.Omit("User").Save(&post).Error; err != nil {
      return nil, err
  }
  ```

- **解法**：只把本次传入的字段放进 `map`，用 `Updates(map[string]any{...})` 生成只含这些列的 `UPDATE`；`WHERE` 带上 `user_id`；`RowsAffected == 0` 按 404 处理；更新后重新查询再返回。

  ```go
  updates := map[string]any{}
  if title != nil {
      updates["title"] = newTitle
  }
  if content != nil {
      updates["content"] = *content
  }

  res := s.db.Model(&models.Post{}).
      Where("id = ? AND user_id = ?", postID, userID).
      Updates(updates)
  ```

- **怎么提前发现**：写并发测试，两个 goroutine 用 `start` channel 同时放行，循环 50 轮，每轮断言两个字段都是新值。单轮测试不够，必须循环统计。对应 [adversarial-checklist.md](adversarial-checklist.md) 里「并发 100 个会怎样」。

- **关联**：[service/post_test.go](../service/post_test.go) 的 `TestUpdatePostConcurrent`；`openspec/changes/fix-audit-findings/`。
