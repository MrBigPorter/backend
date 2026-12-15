## MODIFIED Requirements

### Requirement: 文章浏览量

公开详情成功返回时，文章 `view_count` MUST 增加 1；草稿预览、作者入口、404 响应 MUST NOT 计数。计数 MAY 在进程内按文章分片聚合后批量写入；高并发访问同一篇文章 MUST 不丢计数；同一 flush 周期内的多次浏览 MUST 合并为批量写入，落库次数不得随请求次数线性增长。进程正常关闭前 MUST 尝试落库，响应中的 `view_count` MUST 反映当前已知值。

#### Scenario: 公开详情增加浏览量

- **WHEN** 未登录用户成功请求一篇已发布文章的详情
- **THEN** 返回的 `view_count` 比请求前增加 1

#### Scenario: 草稿预览不计数

- **WHEN** 作者通过作者入口查看自己的草稿
- **THEN** `view_count` 不增加

#### Scenario: 并发访问计数不丢

- **WHEN** 100 个并发请求同时访问同一篇已发布文章
- **THEN** 最终累计增加 100，不出现负数或丢失更新

#### Scenario: 万级并发计数精确

- **WHEN** 1 万个 goroutine 同时对同一篇文章各增加 1 次浏览量
- **THEN** 内存待落库计数精确等于 10000，批量落库后数据库恰好增加 10000，不重不漏

#### Scenario: 批量落库不随请求数放大

- **WHEN** 同一 flush 周期内同一篇文章累计 1000 次浏览量，随后执行一次批量落库
- **THEN** 只调用一次批量写库，数据库 `view_count` 增加 1000；再次落库不重复累加

#### Scenario: 响应包含进程内待落库计数

- **WHEN** 数据库 `view_count=5`、进程内尚未落库的计数为 3 时成功读取公开详情
- **THEN** 响应中的 `view_count=8`；下一次 flush 后数据库为 8，不得重复累加

#### Scenario: flush 跳过已删除文章

- **WHEN** 某文章有尚未落库的计数，但在 flush 前被软删除
- **THEN** flush 不增加已删除行，pending 被消费且不重复回加，无 500、不出现负数，文章不会重新公开

#### Scenario: SIGKILL 最多丢失一个 flush 周期

- **WHEN** 进程在 flush 周期内被 `kill -9`
- **THEN** 重启后 `view_count` 为最后一次成功 flush 的值，丢失不超过一个周期（≤5s），且永不为负

#### Scenario: 关闭前落库

- **WHEN** 服务收到 SIGTERM 并正常关闭
- **THEN** 进程内尚未落库的浏览量在关闭前写入数据库，重启后不丢失
