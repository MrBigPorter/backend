// Package router 负责 HTTP 层装配：创建 gin.Engine、挂中间件、注册路由。
// 它不负责启动服务，启动和生命周期由 main 管理。
package router

import (
	"blog/middleware"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AuthRouter 是 auth 模块必须满足的路由契约：
// 登陆注册路由
type AuthRouter interface {
	AuthRoutes(*gin.RouterGroup)
}

// 文章路由
type PostRouter interface {
	PostRoutes(public, protected *gin.RouterGroup)
}

// 评论路由
type CommentRouter interface {
	CommentRoutes(public, protected *gin.RouterGroup)
}

// Handlers 汇总所有 HTTP handler。
// 新增业务时加字段即可，New 的签名不用改。
type Handlers struct {
	Auth    AuthRouter
	Post    PostRouter
	Comment CommentRouter
}

// New 创建并配置 gin.Engine，供 main 启动，测试时也可以直接拿来起 httptest。
func New(h Handlers, db *gorm.DB, jwtSecret string) *gin.Engine {
	// gin.New 创建空引擎，中间件显式注册，顺序一目了然。
	r := gin.New()
	// Logger 记录请求；Recovery 把 panic 转成 500，避免整个进程退出。
	r.Use(gin.Logger(), gin.Recovery())
	// 全局限制请求体为 1MB（1 << 20 字节），登录/注册共用。
	r.Use(middleware.BodyLimit(1 << 20))

	// 所有业务接口统一挂在 /api/v1 下，handler 内只写相对路径。
	v1 := r.Group("/api/v1")
	// 公开组：就是 v1 本身，不加额外中间件
	public := v1

	// 受保护组：前缀还是 /api/v1，但额外挂上鉴权中间件
	protected := v1.Group("", middleware.RequireAuth(db, jwtSecret))

	// 路由由各 handler 自己声明，router 只负责分组和中间件。
	h.Auth.AuthRoutes(v1)
	h.Post.PostRoutes(public, protected)
	h.Comment.CommentRoutes(public, protected)

	return r
}
