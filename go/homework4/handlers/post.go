package handlers

import (
	"blog/pkg/logger"
	"blog/pkg/pagination"
	"blog/pkg/response"
	"blog/service"
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
)

// 定义结构体,有service依赖
type PostHandler struct {
	//字段类型，指向service的指针
	post *service.PostService
}

// 创建构造函数，接收service
func NewPostHandler(post *service.PostService) *PostHandler {
	return &PostHandler{post: post}
}

// 设置路由
func (h *PostHandler) PostRoutes(public, protected *gin.RouterGroup) {
	protected.POST("/posts", h.Create)
	protected.PUT("/posts/:id", h.Update)
	protected.DELETE("/posts/:id", h.Delete)
	protected.PATCH("posts/:id/publish", h.Publish)
	protected.GET("/users/me/posts", h.ListMine)
	protected.GET("/users/me/posts/:id", h.GetMine)
	public.GET("/posts/hot", h.Hot)
	public.GET("/posts/:id", h.Get)
	public.GET("/posts", h.List)
}

// 创建文章，*gin.Context：一次请求的上下文对象
func (h *PostHandler) Create(c *gin.Context) {
	//检验参数 req
	var req createPostRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	//调用service
	userID := c.GetUint("user_id")
	if userID == 0 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return
	}
	//创建文章（含可选标签）
	post, err := h.post.CreateWithTags(c.Request.Context(), userID, req.Title, req.Content, req.Status, req.Tags)
	//判断错误类型
	if err != nil {
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法") // 400/40000
			return
		}
		if errors.Is(err, service.ErrInvalidStatus) {
			response.BusinessBadRequest(c, "状态不合法") // 400/40001
			return
		}
		// 标签数量是业务规则（每篇最多 5 个），复用 40001
		if errors.Is(err, service.ErrTooManyTags) {
			response.BusinessBadRequest(c, "标签最多 5 个") // 400/40001
			return
		}
		logger.FromContext(c.Request.Context()).Error("create post failed", "err", err)
		//内部报错
		respondInternal(c, err, "服务器内部错误")
		return

	}
	//返回信息
	response.Created(c, toPostResponse(post))
}

// 获取文章详情
func (h *PostHandler) Get(c *gin.Context) {
	//检查参数合法性,strconv.Atoi自动转换10进制
	id, err := strconv.Atoi(c.Param("id"))

	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}

	//检查文章ID -> 不存在 -> 404，内部报错
	post, err := h.post.Get(c.Request.Context(), uint(id))
	if err != nil {
		//文章不存在
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "资源不存在")
			return
		}
		logger.FromContext(c.Request.Context()).Error("get post failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	//返回信息
	response.Ok(c, toPostResponse(post))
}

// 获取列表
func (h *PostHandler) List(c *gin.Context) {
	// 1. 先解析 page/size；非法直接 400，不碰数据库
	params, err := parsePage(c)
	if err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}

	// 2. q 与 tag 原样传，trim/长度校验在 service 里
	page, err := h.post.ListWithTag(c.Request.Context(), c.Query("q"), c.Query("tag"), params)
	if err != nil {
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}
		logger.FromContext(c.Request.Context()).Error("get post list failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}

	// 3. 摘要 DTO 装回 page，再套六字段信封
	response.Ok(c, newPageResponse(pagination.Page[postSummaryResponse]{
		Items: toPostResponses(page.Items),
		Total: page.Total,
		Page:  page.Page,
		Size:  page.Size,
	}))
}

// 更新文章
func (h *PostHandler) Update(c *gin.Context) {
	//1.从body拿到参数，检验->参数不合法
	var req updatePostRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	//判断文章ID
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}
	//2.获取用户ID
	userID := c.GetUint("user_id")
	if userID == 0 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return
	}
	//2.调用service，判断报错类型
	post, err := h.post.UpdateWithTags(c.Request.Context(), currentIsAdmin(c), userID, uint(id), req.Title, req.Content, req.Tags)
	if err != nil {
		//参数不合法
		if errors.Is(err, service.ErrInvalidInput) {
			response.BadRequest(c, "参数不合法")
			return
		}
		// 标签数量是业务规则（每篇最多 5 个），复用 40001
		if errors.Is(err, service.ErrTooManyTags) {
			response.BusinessBadRequest(c, "标签最多 5 个")
			return
		}
		//文章不存在
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "资源不存在")
			return
		}
		//无权操作
		if errors.Is(err, service.ErrForbidden) {
			response.Forbidden(c, "无权限")
			return
		}
		logger.FromContext(c.Request.Context()).Error("update post failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	//3.返回文章信息
	response.Ok(c, toPostResponse(post))
}

// delete 文章
func (h *PostHandler) Delete(c *gin.Context) {
	// c.Param("id") 拿到ID
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return
	}
	//获取userID：登陆失败失效
	userID := c.GetUint("user_id")
	if userID == 0 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return
	}
	//调用service：文章不存在，无权操作，系统报错
	err = h.post.Delete(c.Request.Context(), currentIsAdmin(c), userID, uint(id))
	if err != nil {
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "资源不存在")
			return
		}
		if errors.Is(err, service.ErrForbidden) {
			response.Forbidden(c, "无权限")
			return
		}
		logger.FromContext(c.Request.Context()).Error("删除post失败", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	//返回 nil
	response.Ok(c, nil)
}

// Publish 文章
func (h *PostHandler) Publish(c *gin.Context) {
	//校验postID
	id, ok := pathID(c)
	if !ok {
		return
	}

	userID, ok := currentUserID(c)
	if !ok {
		return
	}

	if err := h.post.Publish(c, userID, id); err != nil {
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "资源不存在")
			return
		}
		if errors.Is(err, service.ErrForbidden) {
			response.Forbidden(c, "无权限")
			return
		}
		logger.FromContext(c.Request.Context()).Error("更新post失败", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	response.Ok(c, nil)
}

// ListMine自己的文章列
func (h *PostHandler) ListMine(c *gin.Context) {
	// 1. 登录用户（中间件已拦 401，这里保持原样兜底）
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	// 2. 分页参数：非法直接 400，不查库
	params, err := parsePage(c)
	if err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	// 3. 调 service
	page, err := h.post.ListMine(c.Request.Context(), userID, params)
	if err != nil {
		logger.FromContext(c.Request.Context()).Error("获取我的文章列表失败", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	// 4. 八字段摘要 + 六字段信封
	response.Ok(c, newPageResponse(pagination.Page[postSummaryResponse]{
		Items: toPostResponses(page.Items),
		Total: page.Total,
		Page:  page.Page,
		Size:  page.Size,
	}))
}

// GetMine自己的某一篇文章
func (h *PostHandler) GetMine(c *gin.Context) {
	//获取ID
	id, ok := pathID(c)
	if !ok {
		return
	}
	//获取userID
	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	post, err := h.post.GetMine(c, userID, id)
	if err != nil {
		if errors.Is(err, service.ErrPostNotFound) {
			response.NotFound(c, "资源不存在")
			return
		}
		logger.FromContext(c.Request.Context()).Error("获取我的文章失败", "err", err)
		respondInternal(c, err, "服务器报错")
		return
	}
	response.Ok(c, toPostResponse(post))
}

// 热门文章
func (h *PostHandler) Hot(c *gin.Context) {
	limit, err := parseLimit(c)
	if err != nil {
		response.BadRequest(c, "参数不合法")
		return
	}
	posts, err := h.post.Hot(c.Request.Context(), limit)
	if err != nil {
		logger.FromContext(c.Request.Context()).Error("get hot posts failed", "err", err)
		respondInternal(c, err, "服务器内部错误")
		return
	}
	response.Ok(c, hotResponse{
		Items: toPostResponses(posts),
		Limit: limit,
	})
}

// parseLimit：空 → 10；非整数 → 错误；<1 → 10；>50 → 50。
func parseLimit(c *gin.Context) (int, error) {
	raw := c.Query("limit")
	if raw == "" {
		return 10, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, err
	}
	if n < 1 {
		return 10, nil
	}
	if n > 50 {
		return 50, nil
	}
	return n, nil
}
