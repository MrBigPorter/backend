// Package router 负责 HTTP 层装配：创建 gin.Engine、挂中间件、注册路由。
// 它不负责启动服务，启动和生命周期由 internal/app 管理。
package router

import (
	"fmt"
	"log/slog"
	"time"

	_ "blog/docs/swagger" // 注册 swag 生成的文档到全局注册表
	"blog/middleware"
	"blog/pkg/logqueue"
	"blog/pkg/response"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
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
	CommentRoutes(public, protected, admin *gin.RouterGroup)
}

// 上传路由（presign/complete/files），全部需要登录。
type UploadRouter interface {
	UploadRoutes(*gin.RouterGroup)
}

// 健康监测路由
type HealthRouter interface {
	HealthRoutes(*gin.Engine)
}

// UserRouter 是用户资料路由契约：读取资料、改昵称、改密码。
type UserRouter interface {
	UserRoutes(*gin.RouterGroup)
}

// TagRouter 是标签只读路由契约：GET /tags。
type TagRouter interface {
	TagRoutes(*gin.RouterGroup)
}

// LikeRouter 是文章点赞路由契约：POST /posts/:id/like。
type LikeRouter interface {
	LikeRoutes(*gin.RouterGroup)
}

// Handlers 汇总所有 HTTP handler。
// 新增业务时加字段即可，New 的签名不用改。
type Handlers struct {
	Auth    AuthRouter
	Post    PostRouter
	Comment CommentRouter
	Upload  UploadRouter
	Health  HealthRouter
	User    UserRouter
	Tag     TagRouter
	Like    LikeRouter
}

// Option 配置 router 的行为。
type Option func(*options)

type options struct {
	logger            *slog.Logger
	env               string
	timeout           time.Duration
	uploadTimeout     time.Duration
	logQueue          *logqueue.Queue
	rateLimiter       *middleware.RateLimiter
	uploadRateLimiter *middleware.RateLimiter
	trustedProxies    []string
	swaggerEnabled    bool
	corsOrigins       []string
	metrics           middleware.MetricsRecorder
}

// WithLogger 指定访问日志和 panic 日志使用的 logger。
// 不传时用 slog.Default()；测试可传 logger.Discard() 关掉输出。
func WithLogger(l *slog.Logger) Option {
	return func(o *options) {
		o.logger = l
	}
}

func WithEnv(env string) Option {
	return func(o *options) {
		o.env = env
	}
}

// WithLogQueue 指定访问日志的异步队列；不传则访问日志同步写。
func WithLogQueue(q *logqueue.Queue) Option {
	return func(o *options) {
		o.logQueue = q
	}
}

// WithMetrics 挂上指标中间件；不传则不采集 HTTP 请求指标。
func WithMetrics(rec middleware.MetricsRecorder) Option {
	return func(o *options) {
		o.metrics = rec
	}
}

// WithRequestTimeout 指定单个请求的处理时限，默认 3s。
// handler、service、repository 通过 c.Request.Context() 继承同一个 deadline。
func WithRequestTimeout(d time.Duration) Option {
	return func(o *options) {
		o.timeout = d
	}
}

// WithUploadTimeout 指定上传组（presign/complete/files）的处理时限，默认 30s。
func WithUploadTimeout(d time.Duration) Option {
	return func(o *options) {
		o.uploadTimeout = d
	}
}

// WithRateLimiter 只给公开读接口与登录/注册挂限流；不传则不限流。
func WithRateLimiter(rl *middleware.RateLimiter) Option {
	return func(o *options) {
		o.rateLimiter = rl
	}
}

// WithUploadRateLimiter 给上传组挂按用户限流；不传则不限流。
func WithUploadRateLimiter(rl *middleware.RateLimiter) Option {
	return func(o *options) {
		o.uploadRateLimiter = rl
	}
}

func WithTrustedProxies(proxies []string) Option {
	return func(o *options) {
		o.trustedProxies = proxies
	}
}

func WithSwagger(enabled bool) Option {
	return func(o *options) {
		o.swaggerEnabled = enabled
	}
}

// WithCORS 指定允许跨域的完整 origin 列表；空列表等于不启用跨域。
func WithCORS(origins []string) Option {
	return func(o *options) {
		o.corsOrigins = origins
	}
}

// New 创建并配置 gin.Engine，供 internal/app 启动，测试时也可以直接拿来起 httptest。
func New(h Handlers, db *gorm.DB, jwtSecret string, opts ...Option) *gin.Engine {
	o := options{logger: slog.Default(), timeout: 3 * time.Second, uploadTimeout: 30 * time.Second}
	for _, opt := range opts {
		opt(&o)
	}

	// gin 的 mode 是全局状态，必须在 gin.New() 之前设置。
	// 只处理明确的环境值；没有传 WithEnv（比如测试已设 TestMode）时保持原样。
	switch o.env {
	case "prod":
		gin.SetMode(gin.ReleaseMode)
	case "dev", "test":
		gin.SetMode(gin.DebugMode)
	}

	// gin.New 创建空引擎，中间件显式注册，顺序一目了然。
	r := gin.New()
	// 未传 WithTrustedProxies 时为 nil，保持不信任任何代理。
	if err := r.SetTrustedProxies(o.trustedProxies); err != nil {
		// 配置层已校验；这里兜底回退不信任任何代理。
		_ = r.SetTrustedProxies(nil)
	}

	// 打开后 Gin 才会对「路径存在、方法不对」返回 405；默认是 404。
	r.HandleMethodNotAllowed = true
	// 未知路由和错误方法也走统一 JSON，而不是 Gin 默认的纯文本。
	r.NoRoute(func(c *gin.Context) { response.NotFound(c, "资源不存在") })
	r.NoMethod(func(c *gin.Context) { response.MethodNotAllowed(c, "方法不允许") })
	// 文档默认关闭；未开启时不注册路由，请求由 NoRoute 返回 404 JSON。
	if o.swaggerEnabled {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	}
	// 全局请求 ID：每个请求生成一个唯一 ID，写入响应头，日志里也带上。
	//RequestID 必须是第一个,BodyLimit 遇到超大请求体会直接中断
	r.Use(middleware.RequestID())
	if o.metrics != nil {
		r.Use(middleware.Metrics(o.metrics))
	}
	// AccessLog 记录结构化访问日志；Recovery 把 panic 转成 500，避免进程退出。
	// AccessLog 必须在 Recovery 外层，才能记录 panic 后的 500。
	r.Use(middleware.AccessLog(o.logger, o.logQueue))

	r.Use(middleware.Recovery())
	// 全局限制请求体为 1MB（1 << 20 字节），登录/注册共用。
	r.Use(middleware.BodyLimit(1 << 20))
	// CORS 必须在鉴权与限流之前：预检 OPTIONS 要在这里直接 204，
	// 不能落到后面的 401/429。空列表时中间件不做任何事。
	r.Use(middleware.CORS(o.corsOrigins))

	// 所有业务接口统一挂在 /api/v1 下，handler 内只写相对路径。
	v1 := r.Group("/api/v1")
	// 公开组：公开读接口与登录/注册，3s + IP 限流。
	public := v1.Group("", middleware.Timeout(o.timeout))
	if o.rateLimiter != nil {
		public = v1.Group("", middleware.Timeout(o.timeout), o.rateLimiter.Middleware())
	}

	// 受保护组：3s + 鉴权；受保护写接口不挂限流，避免已登录用户被误伤。
	protected := v1.Group("",
		middleware.Timeout(o.timeout),
		middleware.RequireAuth(db, jwtSecret),
	)

	// 管理组：在鉴权之上再要求 admin 角色。role 每次请求从数据库读，
	// 用户被提权/降权后旧 token 立即按新角色处理。
	admin := protected.Group("/admin", middleware.RequireAdmin())

	// 上传组：鉴权 → 30s → 按用户限流。超时必须由本组自己挂，
	// 全局 3s 无法通过子组延长。
	uploadMW := []gin.HandlerFunc{
		middleware.RequireAuth(db, jwtSecret),
		middleware.Timeout(o.uploadTimeout),
	}
	if o.uploadRateLimiter != nil {
		uploadMW = append(uploadMW, o.uploadRateLimiter.MiddlewareWithKey(func(c *gin.Context) string {
			id, _ := c.Get("user_id")
			return fmt.Sprintf("user:%v", id)

		}))
	}
	upload := v1.Group("", uploadMW...)
	// 路由由各 handler 自己声明，router 只负责分组和中间件。
	// 健康检查在根路径，免鉴权、不限流。
	h.Health.HealthRoutes(r)
	h.Auth.AuthRoutes(public)
	h.Post.PostRoutes(public, protected)
	h.Comment.CommentRoutes(public, protected, admin)
	// 上传全部走受保护组：presign/complete/files 都要求登录。
	if h.Upload != nil {
		h.Upload.UploadRoutes(upload)
	}
	// user 相关路由；测试构造 Handlers 时可以不注入 User。
	if h.User != nil {
		h.User.UserRoutes(protected)
	}
	// 标签只读接口走公开组；未注入时跳过，老测试不用改 Handlers 字面量。
	if h.Tag != nil {
		h.Tag.TagRoutes(public)
	}
	// 点赞需要登录，走受保护组；未注入时跳过。
	if h.Like != nil {
		h.Like.LikeRoutes(protected)
	}

	return r
}
