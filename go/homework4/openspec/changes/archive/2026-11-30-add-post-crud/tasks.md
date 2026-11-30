# Tasks

> 分工：生产代码与测试由用户编写，助手负责文档、用例清单与 review；每个阶段验证通过再进入下一阶段。

## 1. 文档与规格

- [x] 1.1 完成 `proposal.md`、`specs/posts/spec.md`、`design.md`、`tasks.md`；验证方式：`openspec validate add-post-crud --strict` 通过
- [x] 1.2 更新 `docs/api.md`：5 个文章接口的请求/响应、字段规则、错误；验证方式：与 spec 场景逐条对照无矛盾
- [x] 1.3 更新 `docs/errors.md`：40300/40400 从“待使用”改为已使用，补文章错误矩阵；验证方式：每个 code 都能在 spec 找到触发场景
- [x] 1.4 更新 `docs/testing.md`：迭代 0 文章 CRUD 用例清单；验证方式：service/handler/冒烟三层都有条目

## 2. Service 层

- [x] 2.1 【用户】`service/errors.go` 增加 `ErrPostNotFound`、`ErrForbidden`；实现标题/内容校验（标题 trim + 1–200 rune，内容 TrimSpace 非空、原值存储）；验证方式：`go build ./...` 通过，校验用例覆盖边界
- [x] 2.2 【用户】实现 `PostService` 的 `Create`、`List`、`Get`：作者信息 `Preload("User")`，空列表返回 `[]`；验证方式：对应 service 测试通过
- [x] 2.3 【用户】实现 `Update`（`*string` 局部更新、404 优先、非作者 403）与 `Delete`（条件删除、重复删除 404）；验证方式：作者/非作者/不存在/重复删除测试通过
- [x] 2.4 【用户】补 service 测试：成功、校验、404/403、空列表、数据库故障；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./service` 全绿
- [x] 2.5 【助手】review service 实现与测试并核对覆盖率；验证方式：覆盖率 ≥ 70%，用例与 design §8 对齐（post.go 100%，service 包 97.2%）

## 3. Handler 与 DTO

- [x] 3.1 【用户】`handlers/post_dto.go`：`createPostRequest`、`updatePostRequest`（指针字段）、`postResponse`、`toPostResponse`；验证方式：JSON tag 与 spec 响应字段一致
- [x] 3.2 【用户】`handlers/post.go`：`PostHandler`、`PostRoutes(public, protected)`、创建/列表/详情 handler 与 id 解析（0/负数/非数字 → 400）；验证方式：handler 测试覆盖 201/200/400
- [x] 3.3 【用户】更新/删除 handler 与错误映射：`ErrInvalidInput`→400、`ErrForbidden`→403、`ErrPostNotFound`→404、其他→日志 +500；验证方式：状态码矩阵测试通过
- [x] 3.4 【用户】补 handler 测试：响应字段、`username`、伪造 `user_id` 被忽略、401/403/404/500、公开读忽略坏 token；验证方式：`go test -race -count=1 ./handlers` 全绿
- [x] 3.5 【助手】review handler 测试与 design §8 的对照；验证方式：无遗漏场景

## 4. Router 与鉴权挂载

- [x] 4.1 【用户】`router.New` 改为接收 `*gorm.DB` 与 JWT 密钥，划分公开组与 `RequireAuth` 保护组；`Handlers` 增加 `Post`；验证方式：`go build ./...` 通过
- [x] 4.2 【用户】`main.go` 构造 `PostService`/`PostHandler` 并传入 router；验证方式：启动日志出现 5 条文章路由，写路由在保护组内
- [x] 4.3 【用户】同步现有 handler 测试的 `router.New` 调用；验证方式：旧测试全绿
- [x] 4.4 【用户】补鉴权集成测试：无 token 401、旧 token 401、新 token 放行、公开读带坏 token 仍 200；验证方式：`go test -race ./...` 全绿
- [x] 4.5 【助手】全量回归；验证方式：`TEST_DATABASE_URL=... go test -race -count=1 ./...` 无失败、无 DATA RACE

## 5. 端到端冒烟

- [x] 5.1 【用户】`smoke/smoke_test.go` 补第 8 条文章流程：两用户、A 创建/列表/详情、B 403、A 局部更新、A 删除后 404、无 token 401、旧 token 401/新 token 201、2MB 400
- [x] 5.2 【用户】服务运行中执行冒烟；验证方式：`go test -tags smoke -count=1 -v ./smoke` 全 PASS
- [x] 5.3 【助手】把冒烟结果写入 `docs/test-report.md` 文章章节；验证方式：用例、实际输出、结论齐全

## 6. 收尾

- [x] 6.1 【助手】更新 `README.md`：迭代 0 清单第 7、10 项与实施状态；验证方式：清单无未解释的空项
- [x] 6.2 【助手】交叉检查 `docs/api.md`、`docs/errors.md`、`docs/testing.md` 与 spec/design 一致；验证方式：无矛盾、无“待定”（已修正 403/404 文案为「无权限」「资源不存在」并同步测试）
- [x] 6.3 【助手】`openspec validate add-post-crud --strict` 通过；验证方式：命令退出码 0

## Workflow follow-up

- [x] 全部任务完成、评审通过后执行 `openspec archive add-post-crud --yes`，把规格并入 `openspec/specs/posts/`。
- [x] 归档后运行 `openspec validate --specs` 确认结果（2 passed）。
