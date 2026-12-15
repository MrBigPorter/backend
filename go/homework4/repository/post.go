package repository

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"blog/models"

	"gorm.io/gorm"
)

type PostListOptions struct {
	Query  string
	Tag    string
	Limit  int
	Offset int
}

// PostCacheMeta 是详情缓存命中后仍需实时读取的可变字段：
// 浏览数随时变化，作者资料可能被用户修改，都不能留在快照里。
type PostCacheMeta struct {
	ViewCount int64
	Username  string
	Nickname  string
	AvatarURL string
}

type postWithAuthorRow struct {
	ID        uint
	Title     string
	Content   string
	UserID    uint
	Status    string
	ViewCount int64
	CreatedAt time.Time
	UpdatedAt time.Time
	Username  string
	Nickname  string
	AvatarURL string
}

// PostRepository 收口 posts 表的读写。
type PostRepository interface {
	// Create 插入文章；成功后 GORM 会把自增 ID 回填到 post.ID。
	Create(ctx context.Context, post *models.Post) error

	// FindByID 查单篇文章并带作者（只含 id、username）。
	// 文章不存在返回 ErrNotFound。
	FindByID(ctx context.Context, id uint) (*models.Post, error)

	// ListPublished 返回全部已发布且未删除的文章，按创建时间倒序。
	ListPublished(ctx context.Context, ops PostListOptions) ([]models.Post, int64, error)

	//只查当前用户，包含 draft 和 published；不含他人文章。
	ListByAuthor(ctx context.Context, userID uint, limit, offset int) ([]models.Post, int64, error)

	// ListHot 返回浏览量最高的已发布文章，只含未软删。
	ListHot(ctx context.Context, limit int) ([]models.Post, error)

	//按id，user_id条件，草稿和已发布都能查到
	FindByIDForAuthor(ctx context.Context, usrID, postID uint) (*models.Post, error)

	// FindPublishedByID 只查已发布且未删除的文章；草稿/已删/不存在都返回 ErrNotFound。
	FindPublishedByID(ctx context.Context, id uint) (*models.Post, error)

	//把所有已发布文章的 id 一次列出来
	ListPublishedIDs(ctx context.Context) ([]uint, error)

	// FindPublishedMeta 查已发布文章的浏览数与作者公开资料，命中缓存时用；
	// 文章不可公开时返回 ErrNotFound。
	FindPublishedMeta(ctx context.Context, id uint) (*PostCacheMeta, error)

	// FindForAuth 只查 id、user_id，用于 404 和 403 判断。
	// 不加载作者，也不读正文，减少不必要的数据。
	FindForAuth(ctx context.Context, id uint) (*models.Post, error)

	FindPublishedWithAuthor(ctx context.Context, id uint) (*models.Post, error)

	FindPostTags(ctx context.Context, postID uint) ([]models.Tag, error)

	// UpdateFields 只更新 updates 里出现的列，返回影响行数。
	// WHERE 同时带 id 和 user_id，防止预查之后文章易主。
	UpdateFields(ctx context.Context, id, userID uint, updates map[string]any) (int64, error)

	// Delete 删除作者本人的文章，返回影响行数。
	Delete(ctx context.Context, id, userID uint) (int64, error)

	// Publish 发布作者本人的草稿，返回影响行数。
	Publish(ctx context.Context, id, userID uint) (int64, error)

	// UpdateFieldsAsAdmin 局部更新任意文章，WHERE 只带 id。
	// 管理员没有作者归属限制，但仍然不能改已软删除的文章。
	UpdateFieldsAsAdmin(ctx context.Context, id uint, updates map[string]any) (int64, error)

	// DeleteAsAdmin 软删除任意文章，WHERE 只带 id。
	DeleteAsAdmin(ctx context.Context, id uint) (int64, error)

	//浏览量批量落库:批量入库 = 不是每来一次浏览就写一次数据库，而是攒一批，用一条 SQL 一起写进去
	BatchIncrementViewCount(ctx context.Context, deltas map[uint]int64) error

	CreateWithTags(ctx context.Context, post *models.Post, tagNames []string) error

	UpdateFieldsWithTags(ctx context.Context, id, userID uint, updates map[string]any, tagNames *[]string) (int64, error)

	UpdateFieldsWithTagsAsAdmin(ctx context.Context, id uint, updates map[string]any, tagNames *[]string) (int64, error)
}

type postRepository struct {
	db *gorm.DB
}

func NewPostRepository(db *gorm.DB) PostRepository {
	return &postRepository{db: db}
}

func (r *postRepository) Create(ctx context.Context, post *models.Post) error {
	return r.db.WithContext(ctx).Create(post).Error
}

// FindByID 查文章详情，并 Preload 作者与标签。
// 先给 post.ID 赋值，是为了兼容测试里按 Dest.ID 判断目标的 GORM 回调。
func (r *postRepository) FindByID(ctx context.Context, id uint) (*models.Post, error) {
	post := models.Post{ID: id}

	err := r.db.WithContext(ctx).
		Preload("User", selectUserPublic).
		Preload("Tags").
		First(&post, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &post, nil
}

// ListPublished 分页查询公开文章（已发布、未删除），并返回过滤后的总条数。
//
// 两个返回值各管一件事：
//   - posts：当前页那几行，受 Limit/Offset 限制
//   - total：满足同一套过滤条件的全部条数，分页器用它算 total_pages/has_next
//
// 过滤条件只写一份，count 和列表各调用一次，避免两处条件不一致导致 total 错。
func (r *postRepository) ListPublished(ctx context.Context, ops PostListOptions) ([]models.Post, int64, error) {
	// applyFilters 只负责拼 WHERE 条件，不执行 SQL；每次调用都从一条新链开始。
	// 不复用同一个 *gorm.DB，是因为 Count() 会改写这条链的 SELECT 子句，
	// 复用会让后面的 Find 带上 count(*) 的残留。
	applyFilters := func(db *gorm.DB) *gorm.DB {
		// Model(&models.Post{})：指定查 posts 表，GORM 同时自动补 deleted_at IS NULL。
		db = db.Model(&models.Post{}).Where("status = ?", models.PostStatusPublished)
		// Query 为空表示不搜索；非空时按标题做字面量包含匹配：
		// 先转义 % _ \，再包上 %...%，交给 ILIKE 做不区分大小写的包含。
		if ops.Query != "" {
			db = db.Where(`title ILIKE ? ESCAPE '\'`, "%"+escapeLikePattern(ops.Query)+"%")
		}
		if ops.Tag != "" {
			// 显式两步 JOIN：post_tags 把文章和标签连起来，tags 用来按名字精确匹配。
			// 复合主键 (post_id, tag_id) 保证一篇文章对同一标签最多一行，count 不会重复。
			db = db.
				Joins("JOIN post_tags pt ON pt.post_id = posts.id").
				Joins("JOIN tags t ON t.id = pt.tag_id").
				Where("t.name = ?", ops.Tag)
		}
		return db
	}

	// 第一步：只查数量。条件必须和下面列表完全一致。
	var total int64
	if err := applyFilters(r.db.WithContext(ctx)).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// 第二步：取当前页。Select 只取列表要展示的列，不读正文 content。
	// 列名一律带 posts. 前缀：JOIN 之后 id 在 posts 和 tags 里都有，裸写会歧义。
	posts := []models.Post{} // 空结果也返回 []，不能是 nil
	err := applyFilters(r.db.WithContext(ctx)).
		Select("posts.id", "posts.title", "posts.user_id", "posts.status",
			"posts.view_count", "posts.created_at", "posts.updated_at").
		Preload("User", selectUserPublic).
		Preload("Tags").
		Order("posts.created_at DESC, posts.id DESC").
		Limit(ops.Limit).
		Offset(ops.Offset).
		Find(&posts).Error
	if err != nil {
		return nil, 0, err
	}
	return posts, total, nil
}

// FindPublishedByID 只查已发布且未删除的文章；草稿/已删/不存在都返回 ErrNotFound。
func (r *postRepository) FindPublishedByID(ctx context.Context, id uint) (*models.Post, error) {
	post := models.Post{}

	// 查作者，文章
	err := r.db.WithContext(ctx).
		Preload("User", selectUserPublic).
		Preload("Tags").
		Where("id = ? AND status = ?", id, models.PostStatusPublished).First(&post).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &post, nil
}

// 把所有已发布文章的 id 一次列出来
func (r *postRepository) ListPublishedIDs(ctx context.Context) ([]uint, error) {
	var ids []uint
	err := r.db.WithContext(ctx).
		Model(&models.Post{}).
		Where("status = ?", models.PostStatusPublished).
		Order("id").
		Pluck("id", &ids).Error
	return ids, err
}

// FindPublishedMeta 只查命中缓存后必须实时的列：view_count 与作者公开资料。
// 不读正文、不加载整行；文章不可公开时返回 ErrNotFound。
func (r *postRepository) FindPublishedMeta(ctx context.Context, id uint) (*PostCacheMeta, error) {
	var meta PostCacheMeta
	err := r.db.WithContext(ctx).
		Table("posts").
		Select("posts.view_count, users.username, users.nickname, users.avatar_url").
		Joins("JOIN users ON users.id = posts.user_id").
		Where("posts.id = ? AND posts.status = ? AND posts.deleted_at IS NULL", id, models.PostStatusPublished).
		Take(&meta).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &meta, nil
}
func (r *postRepository) ListByAuthor(ctx context.Context, userID uint, limit, offset int) ([]models.Post, int64, error) {

	// 同一个过滤条件给 count 和列表用，total 才和 items 对得上
	applyFilters := func(db *gorm.DB) *gorm.DB {
		// Model 自动带 deleted_at IS NULL
		return db.Model(&models.Post{}).Where("user_id = ?", userID)
	}

	var total int64
	if err := applyFilters(r.db.WithContext(ctx)).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	posts := []models.Post{}
	err := applyFilters(r.db.WithContext(ctx)).
		Select("id", "title", "user_id", "status", "view_count", "created_at", "updated_at").
		Preload("User", selectUserPublic).
		Preload("Tags").
		Order("created_at DESC,id DESC").
		Limit(limit).Offset(offset).Find(&posts).Error
	if err != nil {
		return nil, 0, err
	}
	return posts, total, nil

}

// ListHot 返回浏览量最高的已发布文章，只含未软删。
func (r *postRepository) ListHot(ctx context.Context, limit int) ([]models.Post, error) {
	posts := []models.Post{}
	err := r.db.WithContext(ctx).
		Model(&models.Post{}).
		Select("id", "title", "user_id", "status", "view_count", "created_at", "updated_at").
		Preload("User", selectUserPublic).
		Preload("Tags").
		Where("status = ?", models.PostStatusPublished).
		Order("view_count DESC,id DESC").
		Limit(limit).
		Find(&posts).Error
	if err != nil {
		return nil, err
	}

	return posts, err
}

// 按id，user_id条件查一条数据，草稿和已发布都能查到
func (r *postRepository) FindByIDForAuthor(ctx context.Context, id, userID uint) (*models.Post, error) {
	//初始化数据
	post := models.Post{}
	//查一条数据，包含作者，文章
	err := r.db.WithContext(ctx).Preload("User", selectUserPublic).Where("id = ? AND user_id = ?", id, userID).First(&post).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &post, nil
}

// FindForAuth 只取权限判断需要的两列。
func (r *postRepository) FindForAuth(ctx context.Context, id uint) (*models.Post, error) {
	post := models.Post{ID: id}

	err := r.db.WithContext(ctx).
		Select("id", "user_id", "status").
		First(&post, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &post, nil
}

// UpdateFields 局部更新。updates 里没有的列不会被写回，
// 避免并发更新不同字段时用旧值覆盖新值。
func (r *postRepository) UpdateFields(ctx context.Context, id, userID uint, updates map[string]any) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.Post{}).
		Where("id = ? AND user_id = ? AND deleted_at IS NULL ", id, userID).
		Updates(updates)
	return res.RowsAffected, res.Error
}

// Delete 删除文章。调用前 service 已经判断过作者，WHERE 再带一次 user_id
// 是为了防止判断之后文章易主。
func (r *postRepository) Delete(ctx context.Context, id, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Where("id = ? AND user_id = ? AND deleted_at IS NULL", id, userID).
		Delete(&models.Post{})
	return res.RowsAffected, res.Error
}

// UpdateFieldsAsAdmin 与 UpdateFields 的区别只有 WHERE：
// 管理员路径不校验 user_id，因此漏写这条条件就会变成越权入口，
// 单独的 AsAdmin 方法让调用点在代码里一眼可见，而不是靠 service 传 userID。
func (r *postRepository) UpdateFieldsAsAdmin(ctx context.Context, id uint, updates map[string]any) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.Post{}).
		Where("id = ? AND deleted_at IS NULL", id).
		Updates(updates)
	return res.RowsAffected, res.Error
}

// DeleteAsAdmin 软删除任意文章。RowsAffected=0 表示不存在或已删。
func (r *postRepository) DeleteAsAdmin(ctx context.Context, id uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Where("id = ? AND deleted_at IS NULL", id).
		Delete(&models.Post{})
	return res.RowsAffected, res.Error
}

// Publish 发布作者本人的草稿，返回影响行数。
func (r *postRepository) Publish(ctx context.Context, id, userID uint) (int64, error) {
	res := r.db.WithContext(ctx).
		Model(&models.Post{}).
		Where("id = ? AND user_id = ? AND status = ? AND deleted_at IS NULL", id, userID, models.PostStatusDraft).
		Updates(map[string]any{"status": models.PostStatusPublished})
	return res.RowsAffected, res.Error
}

// BatchIncrementViewCount 把内存里攒的一批浏览量增量，用一条 SQL 写进数据库。
//
// deltas 的 key 是文章 ID，value 是这一批要加的浏览数，例如：
//
//	deltas := map[uint]int64{1: 5, 2: 10}
//
// 生成的 SQL（以两个 ID 为例）：
//
//	UPDATE posts SET view_count = view_count + v.delta
//	FROM (VALUES ($1::bigint, $2::bigint), ($3::bigint, $4::bigint)) AS v(id, delta)
//	WHERE posts.id = v.id AND posts.deleted_at IS NULL
//
// 等价于分别执行：
//
//	UPDATE posts SET view_count = view_count + 5  WHERE id = 1 AND deleted_at IS NULL;
//	UPDATE posts SET view_count = view_count + 10 WHERE id = 2 AND deleted_at IS NULL;
//
// 但只发一条 SQL，减少网络往返和加锁次数。
// 已软删的文章被 WHERE 跳过（增量丢弃、不回加），不存在的 ID 无影响。
// deltas 为空时直接返回，不发 SQL。
func (r *postRepository) BatchIncrementViewCount(ctx context.Context, deltas map[uint]int64) error {
	if len(deltas) == 0 {
		return nil
	}

	//SQL 片段：[]string{"(?, ?)", "(?, ?)", "(?, ?)"}
	values := make([]string, 0, len(deltas))
	//文章 ID：这一批要增加的浏览量，即增量，不是总阅读量
	args := make([]any, 0, len(deltas)*2)
	// (?::bigint, ?::bigint) 里的 ::bigint 是 Postgres 的显式类型转换
	//第一个 ? 是文章 ID（uint 转成 int64），对应 id
	//第二个 ? 是增量 delta，对应 delta
	for id, delta := range deltas {
		values = append(values, "(?::bigint, ?::bigint)")
		args = append(args, int64(id), delta)
	}
	//拼 SQL 并执行
	sql := "UPDATE posts SET view_count = view_count + v.delta " +
		"FROM (VALUES " + strings.Join(values, ", ") + ") AS v(id, delta) " +
		"WHERE posts.id = v.id AND posts.deleted_at IS NULL"
	return r.db.WithContext(ctx).Exec(sql, args...).Error

}

func (r *postRepository) CreateWithTags(ctx context.Context, post *models.Post, tagNames []string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 创建文章；tx.Create 会把自增 id 回填到 post.ID
		if err := tx.Create(post).Error; err != nil {
			return err
		}
		// 2. 没有标签就结束（upsertTags 也能处理空，但提前返回省一次调用）
		if len(tagNames) == 0 {
			return nil
		}

		// 3. 建/复用标签（注意传 tx，不是 r.db）
		tags, err := upsertTags(tx, tagNames)
		if err != nil {
			return err
		}

		// 4. 写关联；按 tag_id 升序，降低并发死锁概率
		sort.Slice(tags, func(i, j int) bool {
			return tags[i].ID < tags[j].ID
		})
		//写关联
		for _, tag := range tags {
			if err := tx.Exec(
				"INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)", post.ID, tag.ID,
			).Error; err != nil {
				return err
			}
		}

		return nil

	})
}

// UpdateFieldsWithTags 作者本人更新文章字段与标签，返回文章的影响行数。
// tagNames 语义：nil = 不动标签；&[]string{} = 清空；非空 = 整体替换。
func (r *postRepository) UpdateFieldsWithTags(ctx context.Context, id, userID uint, updates map[string]any, tagNames *[]string) (int64, error) {
	return r.updateFieldsWithTags(ctx, id,
		"id = ? AND user_id = ? AND deleted_at IS NULL", []any{id, userID},
		updates, tagNames)
}

// UpdateFieldsWithTagsAsAdmin 与 UpdateFieldsWithTags 的唯一区别是不校验作者归属。
// 管理员身份由上层（middleware/service）保证；repository 只负责“文章存在且未删”。
func (r *postRepository) UpdateFieldsWithTagsAsAdmin(ctx context.Context, id uint, updates map[string]any, tagNames *[]string) (int64, error) {
	return r.updateFieldsWithTags(ctx, id,
		"id = ? AND deleted_at IS NULL", []any{id},
		updates, tagNames)
}

// updateFieldsWithTags 是两个对外方法的公共实现：字段更新与标签替换在同一事务里，
// 任一失败整体回滚，不会出现“标题改了、标签没换”的半成品。
//
// where 由调用方在代码里写死（只拼我们自己的条件），用户输入始终走 ? 占位符。
// 返回值 rows=0 表示文章不存在、已删除或无权限。
func (r *postRepository) updateFieldsWithTags(
	ctx context.Context, id uint, where string, whereArgs []any,
	updates map[string]any, tagNames *[]string,
) (int64, error) {
	var rows int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 先更新文章字段，确认这篇（且属于调用者的）文章确实存在。
		if len(updates) > 0 {
			// updates 非空时 RowsAffected==0 说明 WHERE 没匹配到行，标签一律不碰。
			res := tx.Model(&models.Post{}).
				Where(where, whereArgs...).
				Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			rows = res.RowsAffected
			if rows == 0 {
				return nil
			}
		} else {
			// updates 为空时 GORM 不生成 SQL，RowsAffected 恒为 0，不能拿它判断存在性。
			// 单独查一次；FOR UPDATE 行锁挡住并发删除，避免“查到存在”之后、写标签之前被删。
			var exists uint
			if err := tx.Raw(
				"SELECT id FROM posts WHERE "+where+" FOR UPDATE",
				whereArgs...,
			).Scan(&exists).Error; err != nil {
				return err
			}
			if exists == 0 {
				return nil
			}
			// 文章确认存在、只是没有字段要写；返回 1 让上层知道“成功且命中”。
			rows = 1
		}

		// 2. tagNames 为 nil：本次不涉及标签，文章字段已处理完，结束。
		if tagNames == nil {
			return nil
		}

		// 3. 确保标签在 tags 表里存在（新建或复用），拿到 id。
		tags, err := upsertTags(tx, *tagNames)
		if err != nil {
			return err
		}

		// 4. 全量替换：先拆旧关联，再按新集合插入。
		//    DELETE 只动 post_tags，不会删掉 tags 表里被其他文章共享的标签。
		if err := tx.Exec("DELETE FROM post_tags WHERE post_id = ?", id).Error; err != nil {
			return err
		}
		// 按 tag_id 升序插入：并发事务操作同一批标签时加锁顺序一致，降低死锁概率。
		sort.Slice(tags, func(i, j int) bool { return tags[i].ID < tags[j].ID })
		for _, tag := range tags {
			if err := tx.Exec(
				"INSERT INTO post_tags (post_id, tag_id) VALUES (?, ?)",
				id, tag.ID,
			).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return rows, err
}

// FindPublishedWithAuthor 一条 JOIN 查已发布文章 + 作者公开资料。
// 草稿、已软删除、不存在都返回 ErrNotFound。
func (r *postRepository) FindPublishedWithAuthor(ctx context.Context, id uint) (*models.Post, error) {
	row := postWithAuthorRow{}
	err := r.db.WithContext(ctx).
		Table("posts").
		Select("posts.id, posts.title, posts.content, posts.user_id, posts.status, posts.view_count, posts.created_at, posts.updated_at, users.username, users.nickname, users.avatar_url").
		Joins("JOIN users ON users.id = posts.user_id").
		Where("posts.id = ? AND posts.status = ? AND posts.deleted_at IS NULL", id, models.PostStatusPublished).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	return &models.Post{
		ID:        row.ID,
		Title:     row.Title,
		Content:   row.Content,
		UserID:    row.UserID,
		Status:    row.Status,
		ViewCount: row.ViewCount,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
		User: models.UserPublic{
			ID:        row.UserID,
			Username:  row.Username,
			Nickname:  row.Nickname,
			AvatarURL: row.AvatarURL,
		},
	}, nil
}

// FindPostTags 查一篇文章的标签，按名字升序；没有标签返回空切片。
func (r *postRepository) FindPostTags(ctx context.Context, postID uint) ([]models.Tag, error) {
	tags := make([]models.Tag, 0)
	err := r.db.WithContext(ctx).
		Table("tags").
		Select("tags.*").
		Joins("JOIN post_tags ON post_tags.tag_id = tags.id").
		Where("post_tags.post_id = ?", postID).
		Order("tags.name ASC").
		Find(&tags).Error
	if err != nil {
		return nil, err
	}
	return tags, nil
}

// LIKE / ILIKE 的模式串里，这三个字符有特殊含义；不转义，用户在搜索框输入的字面量就会被当成通配符
func escapeLikePattern(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`) // 1. 反斜杠先换
	s = strings.ReplaceAll(s, "%", `\%`) // 2. 百分号
	s = strings.ReplaceAll(s, "_", `\_`) // 3. 下划线
	return s
}
