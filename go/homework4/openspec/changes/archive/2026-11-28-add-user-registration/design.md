# Design

## Context

见 proposal.md 的 Why。当前迭代 0 已有 `models.User`（username/email 唯一索引、password `size:60`）、`pkg/response` 统一返回、Viper 配置、`db.New` 与 AutoMigrate；尚无 service、handler、路由。`docs/api.md` 已定义注册接口，但字段规则与错误文案需要与本次 spec 对齐。

## Goals / Non-Goals

**Goals:**

- 注册逻辑落在 service 层，handler 只做绑定、映射与返回
- 归一化、校验、查重、哈希、唯一冲突映射形成一条可测试的流程
- 响应结构显式，不泄露 password
- 数据库异常与未知约束冲突不被误判为用户错误

**Non-Goals:**

- 登录、JWT 签发、登录态
- 二次密码、邮箱验证、验证码
- 请求体大小限制、限流、防枚举静默返回
- 事务与仓储层抽象

## Decisions

### 1. 分层：handler → service → GORM

handler 负责 `ShouldBindJSON`、调用 service、用 `errors.Is` 映射哨兵错误；service 持有 `*gorm.DB` 与 JWT 密钥（本轮注册不用密钥，为登录预留）。不引入 repository：作业规模下 GORM 已是数据访问层，多一层只会增加转发代码。

### 2. 归一化在 service 入口统一做

username/email 先 `strings.TrimSpace` 再 `strings.ToLower`，之后才校验、查重、入库；password 原样保留（空格是合法密码字符）。

**为什么不用 `lower(email)` 函数索引或 `citext`**：迭代 0 已用普通唯一索引，归一化后普通索引即可实现大小写不敏感，不必改表；代价是 username 展示统一为小写，作业范围内可接受。迭代 4 若引入函数索引，只需处理历史数据，不改变本接口行为。

### 3. 响应 DTO 与请求结构体分开

请求结构体带 `binding` 校验；响应结构体只含 `id/username/email/created_at` 并带 snake_case json tag。**不直接返回 `models.User`**：否则 `Password` 会以 PascalCase 输出（Go 默认导出字段名），且模型会同时承担数据库与 API 契约。

备选：给 `models.User` 加 json tag、password 标 `json:"-"`。少一个类型，但模型与接口耦合，后续加字段容易误暴露；认证接口选 DTO。

### 4. 校验顺序与规则

绑定 → trim/小写 → 长度与格式 → 查重 → bcrypt → 插入。username 用正则 `^[a-z0-9_]{3,50}$`（归一化后按 rune 计数，Go 正则 `{3,50}` 对 rune 生效）；email 用轻量格式校验（`mail.ParseAddress` 或等价规则）并限制 ≤254 字节；password 按 `len()` 字节数限制 6–72。校验失败统一返回哨兵 `ErrInvalidInput`，由 handler 转 400。

**为什么 password 用字节**：bcrypt 只处理前 72 字节，按字节拒绝比截断更可预期。

### 5. 查重 + 唯一索引双保险

先 `WHERE username = ? OR email = ?` 查询：命中则返回 `ErrUsernameTaken`/`ErrEmailTaken`（handler 统一映射成同一条 409 文案）；`gorm.ErrRecordNotFound` 才继续；其他查询错误返回 500。

并发窗口由数据库唯一索引兜底：插入失败时用 `errors.As` 取 `*pgconn.PgError`，`Code == "23505"` 且 `ConstraintName` 含 `username` 或 `email` 才映射为 409；其他 23505 或未知错误记日志并返回 500。**不按错误文本猜字段**。

### 6. 重复提示统一，不区分字段

用户名与邮箱重复都返回 409 +「用户名或邮箱已被注册」。好处是不向调用方透露哪个字段已存在；代价是无法区分提示。接受「可通过 201/409 枚举账号」的风险，缓解放在迭代 3 限流；不做静默 201 + 邮件通知，也不做匀速哈希抹平时间差（成本高于作业收益）。

### 7. 密码哈希

`bcrypt.DefaultCost`，每次调用自带随机盐，不需要全局盐配置。哈希串长度 60，与 `models.User.Password` 的 `size:60` 一致。密码不写日志；日志只记录 user_id/username 和错误类型。

### 8. 不使用事务

注册只插入一条 user 记录，单条 INSERT 自带原子性；查重与插入之间的竞态由唯一索引处理，不需要显式事务。

### 9. 错误映射

service 暴露 `ErrInvalidInput`、`ErrUsernameTaken`、`ErrEmailTaken` 等哨兵错误；handler 用 `errors.Is` 映射到 `response.BadRequest/Conflict/Internal`。绑定失败（含非法 JSON）直接 `response.BadRequest`，不落到 Gin 默认 400。

## Risks / Trade-offs

- **账号枚举** → 接受；迭代 3 限流缓解，不在本轮做静默返回。
- **时间差**（查重命中比 bcrypt 快） → 接受；不为此增加匀速哈希复杂度。
- **username 统一小写** → 展示失去原始大小写；作业范围内可接受，文档注明。
- **查重与插入非原子** → 唯一索引兜底，最多一个成功；需按约束名映射，映射不到时返回 500 而非误报 409。
- **请求体无大小限制** → 大 body 可能消耗内存；迭代 1 中间件统一加 `MaxBytesReader`，本轮记录在 proposal。
- **无注册限流** → 可被脚本批量注册；迭代 3 处理。

## Migration Plan

无表结构变更：`users` 已有 username/email 唯一索引，AutoMigrate 不需要改动。上线即注册路由生效；回滚只需移除路由与 handler，已注册数据无需迁移。迭代 1 改为版本化迁移后再补索引变更流程。

## Open Questions

（无）
