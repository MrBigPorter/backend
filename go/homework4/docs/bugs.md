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
