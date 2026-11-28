# Tasks

## 1. 接口文档对齐

- [x] 1.1 更新 `docs/api.md` 注册小节：字段规则、归一化、响应字段、统一 409 文案；验证方式：该小节与 `openspec/changes/add-user-registration/specs/user-auth/spec.md` 逐条对照，无矛盾
- [x] 1.2 更新 `docs/testing.md` 迭代 0 用例，补大小写、trim、非法字符、非法 JSON、23505 映射；验证方式：用例与 spec 场景一一对应

## 2. service 层

- [x] 2.1 定义哨兵错误与 `AuthService` 构造函数（注入 `*gorm.DB`、JWT 密钥）；验证方式：`go build ./...` 通过
- [x] 2.2 实现归一化与校验（trim/小写、username 正则、email 格式与 254 字节、password 6–72 字节）；验证方式：表驱动单测覆盖 spec 的校验场景全部通过
- [ ] 2.3 实现查重：`ErrRecordNotFound` 才继续，其他查询错误返回内部错误；验证方式：单测用关闭的 DB 或 mock 触发查询失败，断言不是「可注册」
- [x] 2.4 实现 bcrypt 哈希与插入；验证方式：单测断言库内 password 不等于明文且能通过 `bcrypt.CompareHashAndPassword`
- [ ] 2.5 实现 `23505` 按约束名映射 username/email，未知冲突返回内部错误；验证方式：单测覆盖两个约束名与未知约束
- [x] 2.6 补 service 单测：成功、用户名/邮箱重复、大小写变体、trim、非法字符、短密码、超 72 字节、非法邮箱、并发插入；验证方式：`go test ./service/...` 全部通过

## 3. handler 与路由

- [ ] 3.1 定义请求结构体，用 `ShouldBindJSON` 绑定，绑定失败返回统一 400；验证方式：httptest 发送非法 JSON，断言 `code=40000`
- [ ] 3.2 定义响应 DTO（id/username/email/created_at），把 `models.User` 转 DTO 后返回；验证方式：httptest 断言响应无 password、key 为 snake_case
- [ ] 3.3 实现 `POST /api/v1/register` 路由并注册到 `/api/v1`；验证方式：httptest 成功用例返回 201
- [ ] 3.4 实现哨兵错误到 `pkg/response` 的映射（400/409/500）；验证方式：httptest 覆盖三类错误码

## 4. 集成验收

- [ ] 4.1 跑通冒烟脚本：注册 201、重复 409、短密码/非法字符/非法 JSON 400；验证方式：`docs/api.md` 冒烟脚本输出符合预期
- [ ] 4.2 psql 检查 users 表：password 为 bcrypt 哈希，`Porter`/`porter` 只存在一条；验证方式：SQL 查询结果符合预期
- [ ] 4.3 全量检查：`go build ./... && go vet ./... && go test ./...` 全部通过

## Workflow follow-up

- 实现与验收完成后执行 `openspec archive add-user-registration`，把规格并入 `openspec/specs/user-auth/`。
- 归档后运行 `openspec validate --specs` 确认归档结果。
