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

// Create 处理 POST /api/v1/posts。
//
// @Summary 创建文章
// @Description 登录用户创建文章；status 缺省为草稿（draft），可选可选标签（最多 5 个）。管理员可为他人文章创建但归属当前登录用户。
// @Tags posts
// @Security Bearer
// @Accept json
// @Produce json
// @Param request body createPostRequest true "创建文章请求体"
// @Success 201 {object} response.Response{data=postResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）或状态不合法/标签超过 5 个（40001）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts [post]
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

// Get 处理 GET /api/v1/posts/{id}。
//
// @Summary 获取文章详情
// @Description 公开接口；草稿仅作者本人或管理员可见，其他情况按 404 处理。
// @Tags posts
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Success 200 {object} response.Response{data=postResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 404 {object} response.Response "资源不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/{id} [get]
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

// List 处理 GET /api/v1/posts。
//
// @Summary 文章列表
// @Description 公开接口，只返回已发布文章；支持关键字 q 与标签 tag 过滤，分页信封共六个字段。
// @Tags posts
// @Produce json
// @Param page query int false "页码，从 1 开始" default(1)
// @Param size query int false "每页条数" default(10)
// @Param q query string false "标题/内容关键字"
// @Param tag query string false "标签名"
// @Success 200 {object} response.Response{data=pageResponse[postSummaryResponse]}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts [get]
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

// Update 处理 PUT /api/v1/posts/{id}。
//
// @Summary 更新文章
// @Description 仅作者本人或管理员可更新；title/content/tags 未传则不修改，tags 传空数组表示清空标签。
// @Tags posts
// @Security Bearer
// @Accept json
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Param request body updatePostRequest true "更新文章请求体"
// @Success 200 {object} response.Response{data=postResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）或标签超过 5 个（40001）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 403 {object} response.Response "无权限（40300）"
// @Failure 404 {object} response.Response "资源不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/{id} [put]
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

// Delete 处理 DELETE /api/v1/posts/{id}。
//
// @Summary 删除文章
// @Description 仅作者本人或管理员可删除；删除后文章不可见。
// @Tags posts
// @Security Bearer
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 403 {object} response.Response "无权限（40300）"
// @Failure 404 {object} response.Response "资源不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/{id} [delete]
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

// Publish 处理 PATCH /api/v1/posts/{id}/publish。
//
// @Summary 发布文章
// @Description 仅作者本人可将草稿发布为已发布状态。
// @Tags posts
// @Security Bearer
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Success 200 {object} response.Response
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 403 {object} response.Response "无权限（40300）"
// @Failure 404 {object} response.Response "资源不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/{id}/publish [patch]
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

// ListMine 处理 GET /api/v1/users/me/posts。
//
// @Summary 我的文章列表
// @Description 返回当前登录用户的全部文章（含草稿），分页信封共六个字段。
// @Tags posts
// @Security Bearer
// @Produce json
// @Param page query int false "页码，从 1 开始" default(1)
// @Param size query int false "每页条数" default(10)
// @Success 200 {object} response.Response{data=pageResponse[postSummaryResponse]}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/users/me/posts [get]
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

// GetMine 处理 GET /api/v1/users/me/posts/{id}。
//
// @Summary 获取我的文章详情
// @Description 仅返回当前登录用户自己的文章（含草稿）；他人文章按 404 处理。
// @Tags posts
// @Security Bearer
// @Produce json
// @Param id path int true "文章 ID" minimum(1)
// @Success 200 {object} response.Response{data=postResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 401 {object} response.Response "未登录或 token 失效（40100）"
// @Failure 404 {object} response.Response "资源不存在（40400）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/users/me/posts/{id} [get]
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

// Hot 处理 GET /api/v1/posts/hot。
//
// @Summary 热门文章
// @Description 按浏览量返回已发布文章；limit 缺省 10，小于 1 按 10，大于 50 按 50。
// @Tags posts
// @Produce json
// @Param limit query int false "返回条数（1–50）" default(10)
// @Success 200 {object} response.Response{data=hotResponse}
// @Failure 400 {object} response.Response "参数不合法（40000）"
// @Failure 500 {object} response.Response "服务器内部错误（50000）"
// @Router /api/v1/posts/hot [get]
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
