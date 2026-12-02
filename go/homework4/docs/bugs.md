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
- **关联**：测试文件、提交或 OpenSpec 变更。
```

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

- **关联**：[internal/app/server.go](../internal/app/server.go)、[internal/app/app.go](../internal/app/app.go)；[test-report.md](test-report.md) 第十四节 14.3；`openspec/changes/archive/2026-12-02-add-comments-and-production-baseline/` 任务 8.1。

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
