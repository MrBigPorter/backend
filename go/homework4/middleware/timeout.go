package middleware

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
)

// Timeout 给每个请求加一个处理时限（默认 3s，来自配置 REQUEST_TIMEOUT）。
//
// # 它到底做了什么
//
//  1. 用 context.WithTimeout 从「请求原来的 context」派生一个带 deadline 的 tctx。
//     3 秒一到，tctx.Done() 会被关闭，tctx.Err() 变成 context.DeadlineExceeded。
//  2. 把 tctx 塞回本请求的 c.Request（WithContext 返回浅拷贝，不影响其他请求）。
//     之后 handler、service、repository、GORM 只要层层传递 c.Request.Context()，
//     拿到的就是同一个 tctx。
//  3. c.Next() 跑完整条 handler 链后检查：如果超时了、而且 handler 还没写过响应，
//     就补一个 504/50400。这部分只负责「回响应」，不负责「让下游停手」。
//
// # 下游是怎么被取消的
//
// 取消不是中间件去杀 goroutine，而是 context 的 Done channel 广播：
// 定时器到点后 close(done)，所有持有这个 context 的组件都会同时收到信号。
//
//   - database/sql 的 QueryContext 内部同时等「查询结果」和「ctx.Done()」，
//     Done 先关闭就取消查询；pgx 驱动再向 PostgreSQL 发 CancelRequest。
//   - net/http 的 Transport、Redis 客户端等也遵守同一套约定。
//   - 自己写的长循环要手动检查 ctx.Done()/ctx.Err()，库替不了你。
//
// 所以 handler 里必须把 ctx 传下去，例如 db.WithContext(ctx).First(...)；
// 写成 db.First(...) 就会用后台默认 context，超时传不到数据库，查询照样跑完。
//
// # 两个容易误解的点
//
//   - 中间件不会「强杀」handler。Go 不能中断正在执行的 goroutine。
//     如果 handler 完全不看 ctx（例如 time.Sleep(5s)），c.Next() 会一直等到它返回，
//     504 也只能在 5 秒后才写，而不是 3 秒。能及时停，靠的是下游尊重 ctx。
//   - c.Writer.Written() 的判断是防双写：如果 handler 已经写了响应（比如自己把
//     DeadlineExceeded 映射成了 504），这里不能再写一遍，否则响应体会出现两段。
//     谁先写谁生效。
//
// 中间件位置：BodyLimit 之后、RequireAuth 之前。放在鉴权之前，鉴权查询也受超时保护。
func Timeout(d time.Duration) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		// 派生带 deadline 的 context；它内部有一个定时器，到点自动取消。
		tctx, cancel := context.WithTimeout(ctx.Request.Context(), d)
		// defer cancel 必须执行：即使请求很快正常结束，也要释放定时器等资源。
		// 正常完成时它设置的是 context.Canceled，不是 DeadlineExceeded。
		defer cancel()

		// 把 tctx 挂到本请求上。WithContext 返回浅拷贝：
		// 其他请求的 c.Request 各自独立，不受影响。
		ctx.Request = ctx.Request.WithContext(tctx)

		// 执行后续中间件和 handler。
		// 如果 handler 里的 DB 查询尊重 ctx，超时那一刻查询会被驱动取消并返回错误，
		// c.Next() 随后返回；如果 handler 忽略 ctx，这里就会一直等到它自己跑完。
		ctx.Next()

		// 只处理「超时」一种情况，并且确保响应还没被写过：
		//   - DeadlineExceeded：3 秒到点，回 504/50400
		//   - Canceled：客户端断开等，连接可能已经没了，不写响应，交给访问日志记录
		//   - Written()：handler 已经写过，直接跳过，避免双写
		if tctx.Err() == context.DeadlineExceeded && !ctx.Writer.Written() {
			ctx.AbortWithStatusJSON(504, gin.H{"code": 50400, "message": "请求超时"})
		}
	}
}
