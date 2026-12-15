package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"golang.org/x/sync/singleflight"

	"log/slog"
	"math/rand/v2"
	"sort"
	"sync/atomic"
	"time"

	"blog/models"
	"blog/pkg/cache"
	"blog/pkg/counter"
	"blog/pkg/logger"
	"blog/pkg/pagination"
	"blog/repository"
)

// missTTL 是负缓存的存活时间。要短：这期间该 id 一律 404，
// 万一文章刚创建还查不到，最多 10 秒后恢复。
const missTTL = 10 * time.Second
const (
	detailTTLBase   = 60 * time.Second
	detailTTLJitter = 15 * time.Second
)

// PostFilter 是存在性过滤器：Test 返回 false 表示一定不存在。
type PostFilter interface {
	Test(id uint) bool
	Add(id uint)
}

// PostService 承载文章业务：入参校验、作者判断与数据读写。
// 读写全部通过 PostRepository，service 不再直接持有 *gorm.DB。
type PostService struct {
	// lastCacheWarn 放在开头保证 64 位对齐（atomic 要求）。
	// 缓存故障时每 30s 最多告警一次，避免 Redis 挂掉后每条请求刷一行日志。
	lastCacheWarn atomic.Int64

	posts    repository.PostRepository
	views    *counter.Counter // 可选依赖：启动时未接计数器则为 nil，Get 里判空
	cache    cache.Store
	cacheTTL time.Duration      // 详情缓存基础 TTL，默认 detailTTLBase
	filter   PostFilter         // 可选依赖：nil 时跳过存在性过滤
	log      *slog.Logger       // 可选依赖：为 nil 时不记录缓存故障
	sf       singleflight.Group // 同 ID 并发请求合并为一次查库

	cacheMu    sync.Mutex // 保护 cacheEpoch
	cacheEpoch uint64     // 写操作成功后递增；读回填据它判断期间有没有被改
}

type postSnapshot struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	UserID    uint      `json:"user_id"`
	Username  string    `json:"username"`
	Status    string    `json:"status"`
	Tags      []string  `json:"tags"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NewPostService 注入文章 repository。
func NewPostService(posts repository.PostRepository) *PostService {
	return &PostService{
		posts:    posts,
		cache:    cache.Noop{}, // 默认空实现，Get 里不用判空
		cacheTTL: detailTTLBase,
	}
}

// snapshotCacheEpoch 返回当前缓存版本号。
func (s *PostService) snapshotCacheEpoch() uint64 {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	return s.cacheEpoch
}

// deleteIfEpochChanged：回填后如果发现期间有写操作，就删掉刚写的 key。
func (s *PostService) deleteIfEpochChanged(ctx context.Context, postID uint, key string, epoch uint64) {
	if s.snapshotCacheEpoch() == epoch {
		return
	}
	if err := s.cache.Del(ctx, key); err != nil {
		s.warnCache(ctx, "del", postID, err)
	}
}

// Create 校验并创建文章（不带标签），返回带作者信息的文章。
func (s *PostService) Create(ctx context.Context, userID uint, title, content string, status *string) (*models.Post, error) {
	return s.CreateWithTags(ctx, userID, title, content, status, nil)
}

// CreateWithTags 校验并创建文章，文章与标签在同一 repository 事务里写入。
// tags 为空/nil 表示不挂标签；标签先归一化，非法返回 ErrInvalidInput，
// 超过 5 个返回 ErrTooManyTags。
func (s *PostService) CreateWithTags(ctx context.Context, userID uint, title, content string, status *string, tags []string) (*models.Post, error) {
	// 标题 trim 后按字符计 1–200，校验函数返回 trim 后的值
	newTitle, err := validatePostTitle(title)
	if err != nil {
		return nil, err
	}
	// 内容只检查 trim 后非空，入库保留原文
	if err := validatePostContent(content); err != nil {
		return nil, err
	}

	//校验状态
	postStatus := models.PostStatusDraft
	if status != nil {
		if *status != models.PostStatusDraft && *status != models.PostStatusPublished {
			return nil, ErrInvalidStatus
		}
		postStatus = *status
	}

	//标签归一化：入库只接受清洗后的名字
	tagNames, err := normalizeTagNames(tags)
	if err != nil {
		return nil, err
	}

	// 作者只取自鉴权上下文，不读请求体
	post := models.Post{
		UserID:  userID,
		Title:   newTitle,
		Content: content,
		Status:  postStatus,
	}
	// 写库：文章、标签、关联同一事务，GORM 会回填 ID 与创建/更新时间
	if err := s.posts.CreateWithTags(ctx, &post, tagNames); err != nil {
		return nil, err
	}
	// 再查一次以加载作者与标签，响应里需要 username 和 tags
	created, err := s.posts.FindByID(ctx, post.ID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrPostNotFound
		}
		return nil, err
	}
	if created.Status == models.PostStatusPublished {
		s.addToFilter(created.ID)
	}
	return created, nil
}

// List 返回全部文章，最新在前；无数据时返回空切片而不是 nil。
func (s *PostService) List(ctx context.Context, query string, params pagination.Params) (pagination.Page[models.Post], error) {
	return s.ListWithTag(ctx, query, "", params)
}

// ListWithTag 在 List 基础上按标签精确筛选；tag 为空表示不筛选。
// 标签参数先归一化，非法值返回 ErrInvalidInput（不查库）。
func (s *PostService) ListWithTag(ctx context.Context, query, tag string, params pagination.Params) (pagination.Page[models.Post], error) {
	//1.校验搜索词
	q, err := validateSearchQuery(query)
	if err != nil {
		return pagination.Page[models.Post]{}, err
	}
	//2.校验标签参数
	t, err := normalizeTagFilter(tag)
	if err != nil {
		return pagination.Page[models.Post]{}, err
	}
	// 3. 调 repository，参数原样传
	posts, total, err := s.posts.ListPublished(ctx, repository.PostListOptions{
		Query:  q,
		Tag:    t,
		Limit:  params.Limit,
		Offset: params.Offset,
	})
	if err != nil {
		return pagination.Page[models.Post]{}, err
	}
	//装进page
	return pagination.Page[models.Post]{
		Items: posts,
		Total: total,
		Page:  params.Page,
		Size:  params.Size,
	}, nil
}

// ListMine 返回当前作者的未删除文章（含草稿）。
func (s *PostService) ListMine(ctx context.Context, userID uint, params pagination.Params) (pagination.Page[models.Post], error) {
	//拿到limit，offset的分页
	posts, total, err := s.posts.ListByAuthor(ctx, userID, params.Limit, params.Offset)
	if err != nil {
		return pagination.Page[models.Post]{}, err
	}
	return pagination.Page[models.Post]{
		Items: posts,
		Total: total,
		Page:  params.Page,
		Size:  params.Size,
	}, err
}

// Hot 返回浏览量最高的已发布文章（近似排名，view_count 每 5s 批量落库）。
func (s *PostService) Hot(ctx context.Context, limit int) ([]models.Post, error) {
	return s.posts.ListHot(ctx, limit)
}

// GetMine 作者查自己的文章；他人或已删一律 ErrPostNotFound。
func (s *PostService) GetMine(ctx context.Context, userID, postID uint) (*models.Post, error) {
	// 单条必须判断：0 行意味着「这一篇不存在/不属于我/已删除」，
	// repository 已把 gorm.ErrRecordNotFound 转成 ErrNotFound，
	// 这里再转成业务错误，handler 才能映射 404。
	post, err := s.posts.FindByIDForAuthor(ctx, postID, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	return post, err
}

// Get 公开查询单篇文章；文章不存在返回 ErrPostNotFound。
func (s *PostService) Get(ctx context.Context, postID uint) (*models.Post, error) {
	// 布隆过滤器：false 一定不存在，缓存和数据库都不用碰。
	if s.filter != nil && !s.filter.Test(postID) {
		return nil, ErrPostNotFound
	}

	// ── 第一段：读缓存 ──
	data, err := s.cache.Get(ctx, cache.PostDetailKey(postID))
	if err == nil {
		// key 存在
		var snap postSnapshot
		if json.Unmarshal(data, &snap) == nil {
			// JSON 解析成功
			meta, err := s.posts.FindPublishedMeta(ctx, postID)
			if err == nil {
				// 文章还在：浏览数与作者资料都以这次查询为准，
				// 快照里只放不常变的正文信息，避免资料改完仍读旧值。
				post := snap.toPost()
				post.ViewCount = meta.ViewCount
				post.User.Username = meta.Username
				post.User.Nickname = meta.Nickname
				post.User.AvatarURL = meta.AvatarURL
				// 直接返回
				return s.applyViewCount(ctx, post), nil
			}
		}
		// 解析失败 / 文章已删：落到下面查库
	} else if !errors.Is(err, cache.ErrMiss) {
		s.warnCache(ctx, "get", postID, err) // Redis 报错才记日志
	}

	// ── 第二段之前：负缓存 ──
	// 10 秒内刚确认过这个 id 不存在，直接 404，不穿到数据库。
	_, missErr := s.cache.Get(ctx, cache.PostMissKey(postID))
	// ① 负缓存命中
	if missErr == nil {
		// 命中：10 秒内刚确认过"没有"，直接 404
		return nil, ErrPostNotFound
	}
	if !errors.Is(missErr, cache.ErrMiss) {
		// Redis 报错：记 warn，继续查库
		s.warnCache(ctx, "get", postID, missErr)
	}

	// ── 第二段：查库（同 ID 并发合并为一次）──
	// 同一个 postID 的并发请求只有一个进闭包查库，其余等待共享结果。
	result, err, _ := s.sf.Do(cache.PostDetailKey(postID), func() (any, error) {
		// 查库前记下版本；回填后若版本变了，说明期间有写操作，要删掉刚写的 key。
		epoch := s.snapshotCacheEpoch()
		var (
			post *models.Post
			tags []models.Tag
		)
		// 文章+作者、标签是两个独立查询，并发执行；整体 300ms 超时。
		err := runParallelTasks(ctx, detailQueryTimeout,
			parallelTask{run: func(taskCtx context.Context) error {
				p, err := s.posts.FindPublishedWithAuthor(taskCtx, postID)
				if err != nil {
					return err
				}
				post = p
				return nil
			}},
			parallelTask{run: func(taskCtx context.Context) error {
				t, err := s.posts.FindPostTags(taskCtx, postID)
				if err != nil {
					return err
				}
				tags = t
				return nil
			}},
		)
		if errors.Is(err, repository.ErrNotFound) {
			// 写负缓存挡住后续请求；写失败不影响本次响应
			if err := s.cache.Set(ctx, cache.PostMissKey(postID), []byte{1}, missTTL); err != nil {
				s.warnCache(ctx, "set", postID, err)
			} else {
				s.deleteIfEpochChanged(ctx, postID, cache.PostMissKey(postID), epoch)
			}
			return nil, ErrPostNotFound
		}
		if err != nil {
			return nil, err
		}
		post.Tags = tags
		// ── 第三段：回填缓存，失败不影响响应 ──
		if data, err := json.Marshal(newPostSnapshot(post)); err == nil {
			if err := s.cache.Set(ctx, cache.PostDetailKey(postID), data, s.detailTTL()); err != nil {
				s.warnCache(ctx, "set", postID, err)
			} else {
				s.deleteIfEpochChanged(ctx, postID, cache.PostDetailKey(postID), epoch)
			}
		}
		return post, nil
	})
	if err != nil {
		return nil, err
	}

	// 等待者共享同一个 *models.Post；applyViewCount 会改 ViewCount，
	// 先拷贝再用，避免并发改同一个对象。
	post := *(result.(*models.Post))
	// 只有公开详情走到这里才会计数；GetMine 和列表都不经过这段。
	return s.applyViewCount(ctx, &post), nil
}

// applyViewCount 给公开详情计数：先内存 +1，再把 DB 值与未落库增量相加。
// counter 是可选依赖：没接（nil）时跳过，接口照常返回。
func (s *PostService) applyViewCount(_ context.Context, post *models.Post) *models.Post {
	if s.views == nil {
		return post
	}
	// 先给内存 +1（不碰数据库，所以详情接口不会被写库拖慢）。
	s.views.Inc(post.ID)
	// 响应值 = DB 值 + 还没落库的增量。
	// 此时 Pending 已经包含刚 Inc 的 1，所以第一次访问看到的就是 1，
	// 不会出现「先显示旧值、下次再跳」的回退。
	post.ViewCount += s.views.Pending(post.ID)
	return post
}

// Update 局部更新文章（不动标签）；判断顺序固定为 400 → 404 → 403。
func (s *PostService) Update(ctx context.Context, isAdmin bool, userID, postID uint, title, content *string) (*models.Post, error) {
	return s.UpdateWithTags(ctx, isAdmin, userID, postID, title, content, nil)
}

// UpdateWithTags 局部更新文章与标签。
// tags 三态：nil 不动标签；&[]string{} 清空；非空整体替换（归一化后写入）。
// 判断顺序固定为 400 → 404 → 403，字段与标签在同一 repository 事务里落库。
func (s *PostService) UpdateWithTags(ctx context.Context, isAdmin bool, userID, postID uint, title, content *string, tags *[]string) (*models.Post, error) {
	// 1. 没有任何字段/标签要改视为参数错误；传了的必须合法
	// *string/*[]string 才能区分“没传”（nil）和“传了空值”
	if title == nil && content == nil && tags == nil {
		return nil, ErrInvalidInput
	}

	var newTitle string
	if title != nil {
		t, err := validatePostTitle(*title)
		if err != nil {
			return nil, err
		}
		newTitle = t
	}

	if content != nil {
		if err := validatePostContent(*content); err != nil {
			return nil, err
		}
	}

	// 标签归一化；nil 保持 nil（不动），空切片保持空（清空）
	var tagNames *[]string
	if tags != nil {
		normalized, err := normalizeTagNames(*tags)
		if err != nil {
			return nil, err
		}
		tagNames = &normalized
	}

	// 2. 先查文章：不存在返回 404，优先于作者判断。
	//    FindForAuth 只取 id、user_id、status，权限判断不需要正文和作者详情。
	existing, err := s.posts.FindForAuth(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	if !isAdmin {
		// 3. 再判作者：草稿对非作者 404，已发布对非作者 403。
		if err := s.checkAuthor(existing, userID); err != nil {
			return nil, err
		}
	}

	// 4. 只把本次传入的字段放进 map：Updates(map) 生成的 SQL 只包含这些列，
	//    不会像 Save 那样整行写回，避免并发更新不同字段时互相覆盖。
	updates := map[string]any{}
	if title != nil {
		updates["title"] = newTitle
	}
	if content != nil {
		updates["content"] = *content
	}
	// 5. 字段与标签同一事务；updates 为空时 repository 会先确认文章存在。
	//    WHERE 里再带一次 user_id，防止预查之后文章易主；
	//    文章若已被并发删除，RowsAffected 为 0，按 404 处理。
	var rows int64
	if isAdmin {
		rows, err = s.posts.UpdateFieldsWithTagsAsAdmin(ctx, postID, updates, tagNames)
	} else {
		rows, err = s.posts.UpdateFieldsWithTags(ctx, postID, userID, updates, tagNames)
	}

	if err != nil {
		return nil, err
	}
	if rows == 0 {
		return nil, ErrPostNotFound
	}
	// 写成功才失效：下一次公开详情回库读到新内容和新标签。
	s.invalidatePostCache(ctx, postID)
	// 6. 重新查询，返回更新后的字段、作者与标签
	updated, err := s.posts.FindByID(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// Delete 删除作者本人的文章；文章不存在或已被删除返回 ErrPostNotFound。
func (s *PostService) Delete(ctx context.Context, isAdmin bool, userID, postID uint) error {
	// 1. 查文章：不存在 404，数据库错误原样返回
	existing, err := s.posts.FindForAuth(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrPostNotFound
	}
	if err != nil {
		return err
	}
	if !isAdmin {
		// 2. 非作者：草稿 404，已发布 403。
		if err := s.checkAuthor(existing, userID); err != nil {
			return err
		}
	}

	// 3. 条件删除：WHERE 再带一次 user_id，防止判断之后文章易主；
	//    并发删除导致 RowsAffected 为 0 时按 404 处理。'
	var rows int64
	if isAdmin {
		rows, err = s.posts.DeleteAsAdmin(ctx, postID)
	} else {
		rows, err = s.posts.Delete(ctx, postID, userID)
	}

	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrPostNotFound
	}
	// 删除后公开详情不能再命中旧快照。
	s.invalidatePostCache(ctx, postID)
	return nil
}

// 查 → 幂等判断 → 更新 → 0 行重读
func (s *PostService) Publish(ctx context.Context, userID, postID uint) error {
	post, err := s.loadPublishTarget(ctx, postID, userID)
	if err != nil {
		return err
	}
	if post.Status == models.PostStatusPublished {
		// 幂等返回前也清一次：可能残留草稿期的负缓存。
		s.invalidatePostCache(ctx, postID)
		s.addToFilter(postID)
		return nil // 幂等
	}
	rows, err := s.posts.Publish(ctx, postID, userID)
	if err != nil {
		return err
	}
	//发布成功,不往下走
	if rows == 1 {
		s.invalidatePostCache(ctx, postID)
		s.addToFilter(postID)
		return nil
	}

	//rows == 0 → 没改成，重查后判断是「别人先发布了」还是「文章被删了」
	// 并发下别人先发布或文章被删：重读一次再判断
	post, err = s.loadPublishTarget(ctx, postID, userID)
	if err != nil {
		return err
	}
	if post.Status == models.PostStatusPublished {
		s.invalidatePostCache(ctx, postID)
		s.addToFilter(postID)
		return nil
	}
	return ErrPostNotFound

}

// loadPublishTarget 查文章并校验发布权限。
// 404：不存在/已删除；403：非作者的已发布文章；草稿非作者按 404 处理。
func (s *PostService) loadPublishTarget(ctx context.Context, postID, userID uint) (*models.Post, error) {
	post, err := s.posts.FindForAuth(ctx, postID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrPostNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.checkAuthor(post, userID); err != nil {
		return nil, err
	}
	return post, nil
}

// checkAuthor 校验请求者是否是文章作者。
// 非作者对草稿返回 404（不泄露文章存在），对已发布返回 403。
func (s *PostService) checkAuthor(post *models.Post, userID uint) error {
	if post.UserID == userID {
		return nil
	}
	if post.Status == models.PostStatusPublished {
		return ErrForbidden
	}
	return ErrPostNotFound
}

// WithCounter 在启动装配阶段把浏览量计数器接入 service。
// 不放进构造函数：counter 是可选依赖，没有它文章的增删改查照常工作。
// 必须在开始处理请求之前调用一次；之后 views 只读，不再修改。
// 返回自身是为了链式写法：NewPostService(repo).WithCounter(c)。
func (s *PostService) WithCounter(c *counter.Counter) *PostService {
	s.views = c
	return s
}

// WithCache 在启动装配阶段接入缓存；传 nil 时保留默认的 Noop。
func (s *PostService) WithCache(c cache.Store) *PostService {
	if c != nil {
		s.cache = c
	}
	return s
}

// WithCacheTTL 设置详情缓存的基础 TTL；<=0 时保留默认 60s。
// 实际写入还会加 0–15s 随机抖动，避免同一批 key 同时过期。
// 与 WithCache 一样，必须在开始处理请求之前调用。
func (s *PostService) WithCacheTTL(d time.Duration) *PostService {
	if d > 0 {
		s.cacheTTL = d
	}
	return s
}

// WithFilter 在启动装配阶段接入存在性过滤器；传 nil 时保持关闭。
func (s *PostService) WithFilter(f PostFilter) *PostService {
	if f != nil {
		s.filter = f
	}
	return s
}

// addToFilter 把新发布的文章 ID 加入过滤器；未启用时直接跳过。
func (s *PostService) addToFilter(id uint) {
	if s.filter != nil {
		s.filter.Add(id)
	}
}

// invalidatePostCache 清掉文章详情快照和负缓存。
// 写操作成功后才调用；删除失败只影响下一次读的实时性，
// 不影响本次写结果，所以错误只记日志。
func (s *PostService) invalidatePostCache(ctx context.Context, postID uint) {
	s.cacheMu.Lock()
	s.cacheEpoch++
	s.cacheMu.Unlock()

	if err := s.cache.Del(ctx, cache.PostDetailKey(postID)); err != nil {
		s.warnCache(ctx, "del", postID, err)
	}
	if err := s.cache.Del(ctx, cache.PostMissKey(postID)); err != nil {
		s.warnCache(ctx, "del", postID, err)
	}
}

// WithLogger 接入启动时的 slog logger，用于记录缓存故障。
// 不传时静默降级；日志只带操作名、文章 ID 和错误，不写缓存内容。
func (s *PostService) WithLogger(l *slog.Logger) *PostService {
	s.log = l
	return s
}

// warnCache 记录一次缓存故障，30 秒内最多一条。
// Redis 挂掉时每条请求都会失败，不限流会把日志刷满。
func (s *PostService) warnCache(ctx context.Context, op string, postID uint, err error) {
	// 优先用请求级 logger：AccessLog 已把 request_id 放进 context，
	// 这样缓存告警能和同一次请求的访问日志、SQL 日志串起来。
	log := s.log
	if reqLog := logger.FromContextIfPresent(ctx); reqLog != nil {
		log = reqLog
	}
	if log == nil {
		return
	}
	now := time.Now().Unix()
	last := s.lastCacheWarn.Load()
	if now-last < 30 {
		return
	}
	if !s.lastCacheWarn.CompareAndSwap(last, now) {
		return
	}
	log.Warn("缓存操作失败，降级处理", "op", op, "post_id", postID, "err", err)
}

// FlushViews 把内存里攒的浏览量批量写进数据库。
// 这是 ticker 每 5s 调用一次的动作，流程三步：
//
//	TakeBatch 取走并清空 → 一条批量 UPDATE 落库 → 失败则整批 Add 回内存
//
// 成功返回落库的文章数（不是浏览量总数）；失败返回 0 和错误，下一轮重试。
func (s *PostService) FlushViews(ctx context.Context, limit int) (int, error) {

	//没接计数器（测试/旧装配），没有要落库的东西
	if s.views == nil {
		return 0, nil
	}
	//原子地取出并清空最多 limit 篇文章的增量，返回 map[文章ID]增量
	batch := s.views.TakeBatch(limit)
	//本轮没数据，直接返回，避免空 UPDATE
	if len(batch) == 0 {
		return 0, nil
	}

	//repository 的方法，一条 SQL 批量加
	if err := s.posts.BatchIncrementViewCount(ctx, batch); err != nil {
		// TakeBatch 已经把内存清零并删了 key；落库失败必须加回去，
		// 否则这一批浏览数据就永久丢了。
		for id, delta := range batch {
			s.views.Add(id, delta)
		}
		return 0, err
	}
	return len(batch), nil
}

// FlushAllViews 反复调用 FlushViews 直到取空，用于停机收尾。
// 调用前提：ticker 已停、不再有新请求，所以可以放心循环。
// 一次最多处理 limit 篇，所以要循环；返回累计落库的文章数。
// 中途失败返回已经成功的部分和错误（失败那批已由 FlushViews 加回内存）。
func (s *PostService) FlushAllViews(ctx context.Context, limit int) (int, error) {
	total := 0
	for {
		n, err := s.FlushViews(ctx, limit)
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, nil
		}
	}
}

// newPostSnapshot 把文章压成缓存快照。标签只存名字并按字典序排好，
// 命中缓存时输出顺序与查库路径一致。
func newPostSnapshot(p *models.Post) postSnapshot {
	names := make([]string, len(p.Tags))
	for i, tag := range p.Tags {
		names[i] = tag.Name
	}
	sort.Strings(names)

	return postSnapshot{
		ID: p.ID, Title: p.Title, Content: p.Content,
		UserID: p.UserID, Username: p.User.Username, Status: p.Status,
		Tags:      names,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func (s postSnapshot) toPost() *models.Post {
	tags := make([]models.Tag, len(s.Tags))
	for i, name := range s.Tags {
		tags[i] = models.Tag{Name: name}
	}

	return &models.Post{
		ID: s.ID, Title: s.Title, Content: s.Content,
		UserID: s.UserID,
		User:   models.UserPublic{ID: s.UserID, Username: s.Username},
		Status: s.Status, Tags: tags, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
	}
}

// detailTTL 每次写入随机 base~base+15 秒，避免一批 key 同时过期。
func (s *PostService) detailTTL() time.Duration {
	return s.cacheTTL + time.Duration(rand.IntN(16))*time.Second
}
