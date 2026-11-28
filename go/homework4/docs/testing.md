# 测试方案

## 一、测试分层

| 层 | 工具 | 测什么 | 何时写 |
|---|---|---|---|
| 单元 | testify + 表驱动 | service 业务规则 | 写 service 时 |
| 集成 | httptest + 测试库 | 路由、中间件、状态码 | 每个接口 |
| 迁移 | golang-migrate + information_schema | up/down/回填/索引 | 每个迁移文件 |
| 并发 | `go test -race` + 多 goroutine | 计数器、日志队列、缓存 | 并发代码 |
| 冒烟 | curl 脚本 / Postman | 端到端业务流 | 每轮结束 |

## 二、测试环境

- 独立库 `blog_test`，通过 `TEST_DATABASE_URL` 指定
- `go test ./...` 会并行跑各包，因此每个测试包用独立 schema：service 用 `public`，handler 用 `handlers_test`，互不干扰
- 每个测试前 TRUNCATE 相关表，`t.Cleanup` 清理
- 默认命令：`go test ./... -race`；带测试库的完整命令、跳过与排错见 [runbook.md](runbook.md) 测试节
- 每轮实际执行结果（用例、请求、响应、结论）记录在 `docs/test-report.md`
- service 覆盖率目标 ≥ 70%
- Redis 不可用时必须走"降级直查 DB"分支，并有测试覆盖

## 三、各迭代测试用例

### 迭代 0 — MVP

- auth：注册成功；重复用户名/邮箱 409（统一文案）；大小写变体 409；trim 后入库；用户名非法字符 400；密码 <6 或 >72 字节 400；邮箱格式错误 400；非法 JSON 400；密码入库是 bcrypt；查询错误不当成可注册；未知唯一冲突 500；响应不含 password；登录成功返回 token；错密码 401；用户不存在 401
- post：创建/列表/详情；更新作者 200、非作者 403、无 token 401、不存在 404；删除同理
- handler：非法 JSON 400；缺必填字段 400
- 冒烟：`docs/api.md` 的 curl 脚本

### 迭代 1 — 评论 + 生产基线

- 评论：创建成功；文章不存在 404；未登录 401；空内容 400；列表按时间排序
- 迁移：空库 up 后表/外键/索引齐全；down 1 可回退；再 up 一致
- request-id：响应头存在，且与日志字段一致
- 探针：DB 正常时 healthz/readyz 200；停 DB 后 readyz 503
- 回归：迭代 0 全部用例

### 迭代 2 — 文章生命周期

- 状态机：draft 仅作者可见；发布后公开；非法 status 400；草稿不可评论
- 软删除：删除后列表/详情不可见；作者不能更新已删文章；恢复流程（如实现）
- 浏览量：100 个 goroutine 并发 +1 最终为 100（`-race`）；Ticker 落库正确；退出前 flush
- 异步日志：投递条数 = 文件条数；队列满丢弃计数增长；close 后 worker 退出
- 超时：慢接口 504；正常请求不受影响
- 迁移：老数据 status 回填 published；down 删列（测试库）后再 up

### 迭代 3 — 规模与查询

- 分页：page=0/负数/size>100 归一化；total 正确；空页返回 `[]`
- 搜索：命中/不命中/大小写/`%` `_` 转义/SQL 注入串不报错
- 缓存：首次 miss、第二次 hit；更新/删除失效；Redis 不可用降级不 500
- 限流：第 N+1 次 429，窗口过后恢复
- 索引：`EXPLAIN ANALYZE` 结果记录进文档（不自动断言）

### 迭代 4 — 用户体系

- 资料：更新昵称/头像；空昵称 400
- 改密码：旧密码错 400；新密码可登录、旧密码失败
- RBAC：user 删他人 403；admin 删他人 200；无 role 旧 token 按 user 处理
- 邮箱唯一：`Test@A.com` 与 `test@a.com` 冲突
- 迁移：老用户回填 nickname=username、role=user；重复邮箱查重步骤生效

### 迭代 5 — 标签

- 标签：创建文章带新/旧标签；重复标签去重；按 tag 筛选；未知 tag 空
- 并发建同名标签：唯一冲突后 upsert 成功（`-race`）
- 级联：删文章后 post_tags 清理
- 迁移：up/down 后关联表结构正确

### 迭代 6 — 生产化

- 全量回归：迭代 0–5 所有用例
- 指标：请求后 `/metrics` 增长
- Swagger：`swag init` 无错，UI 可访问
- CI：`go test -race` + golangci-lint 通过
- 覆盖率：service ≥ 70%
- 发布演练：迁移后跑旧版本接口用例，验证向后兼容

## 四、命名规范

`TestRegister_DuplicateUsername`、`TestUpdatePost_NonAuthor_403`：场景 + 期望。
