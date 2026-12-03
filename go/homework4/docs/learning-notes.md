# 迭代 2 基础设施学习笔记

每个任务三行：**解决什么 / 怎么做 / 被问到怎么讲**。照着复习，不用重看代码。

## 5.1 浏览量计数器 `pkg/counter`

- **解决什么**：热点文章每次访问都 `UPDATE posts SET view_count = view_count + 1` 会抢同一行锁，并发一高就排队。先在内存里攒，再定时批量落库。
- **怎么做**：`map[uint]*atomic.Int64` 存每篇文章的待落库增量，`sync.RWMutex` 保护 map；`Inc` 查不到就新建；`Pending` 只读不扣；`TakeBatch` 用 `Swap(0)` 读出并清零、再删 key；`Add` 只接受正数，用于 flush 失败回加。
- **被问到怎么讲**：两级并发安全——map 结构用读写锁（读读并发、读写互斥），计数值用原子操作；flush 失败整批 `Add` 回去，所以不丢不重；进程被 `kill -9` 最多丢一个 flush 周期（≤5s），计数是近似值。
