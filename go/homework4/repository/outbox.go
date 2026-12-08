package repository

import (
	"blog/models"
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OutboxPublisher 由 relay 提供：把一行 outbox 发到 Kafka。
// 返回 error 表示这次发布失败，行保持未发布，记 attempts/last_error。
//
// 为什么用回调而不是让 repository 直接依赖 Kafka 客户端：
//   - repository 层只写 SQL，不知道 Kafka 的存在；
//   - 测试时传一个内存函数就能验证领行/标记逻辑，不需要起 broker；
//   - 以后 outbox 里不止转码（邮件、领域事件），发布方式变了也不用改仓库。
type OutboxPublisher func(ctx context.Context, row models.Outbox) error

// OutboxRepository 只负责 outbox 表的领取与状态回写。
type OutboxRepository interface {
	// ProcessPending 在一个事务里完成：领一批到点未发布的行 → 逐条发布 → 回写结果。
	// 返回本轮领取的行数；调用方据此判断是否还有积压（< batch 表示领完了）。
	//
	// 完整流程：
	//   BEGIN
	//     SELECT ... WHERE published_at IS NULL AND available_at <= now()
	//       FOR UPDATE SKIP LOCKED LIMIT batch      -- 锁住这一批行
	//     对每行：publish(...)                       -- 发 Kafka
	//             成功 → UPDATE published_at = now()
	//             失败 → UPDATE attempts=attempts+1, last_error=...
	//   COMMIT                                        -- 行锁到这里才释放
	//
	// 为什么发布必须和 SELECT 在同一个事务里：
	// 行锁（FOR UPDATE）只在事务结束前有效。如果先开事务 SELECT、提交，
	// 再回去发布，锁在提交那一刻就放了，另一个 relay 实例立刻能领到同一批行，
	// 变成「两个 relay 抢着发同一行」。把发布留在事务内，锁才真正起到
	// 「这一批现在归我」的作用，SKIP LOCKED 也让别的实例直接跳过、去领下一批。
	//
	// 代价与取舍：
	//   - 事务持续时间 = 发布耗时。batch 要小（默认 100），避免长事务。
	//   - 发布成功但 COMMIT 失败时，下次会重复发布同一行 —— at-least-once。
	//     消费端用数据库条件更新做幂等，重复消息被吞掉，不会重复干活。
	//   - 反过来「先标记后发布」会在发布失败时丢消息，不可取。
	ProcessPending(ctx context.Context, batch int, publish OutboxPublisher) (int, error)

	// DeletePublishedBefore 删除 published_at 早于 cutoff 的已发布行，
	// 每次最多删 batch 条；未发布的行不动。返回本批删除行数。
	DeletePublishedBefore(ctx context.Context, cutoff time.Time, batch int) (int, error)
}

// outboxRepository 是 OutboxRepository 的 GORM 实现。
type outboxRepository struct {
	db *gorm.DB
}

// 编译期检查：实现漏写方法时这里会直接报错。
var _ OutboxRepository = (*outboxRepository)(nil)

// NewOutboxRepository 创建 outbox 仓库。
func NewOutboxRepository(db *gorm.DB) OutboxRepository {
	return &outboxRepository{db: db}
}

func (r *outboxRepository) ProcessPending(ctx context.Context, batch int, publish OutboxPublisher) (int, error) {
	// batch 是 LIMIT 的值，0 或负数会让 SQL 行为不可预期，直接拒绝。
	if batch <= 0 {
		return 0, fmt.Errorf("outbox batch 必须大于 0")
	}

	// claimed 要在事务外声明：闭包内赋值，事务结束后调用方还要读它。
	var claimed int
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 领取本批待发布的行。
		//
		// FOR UPDATE：给查出来的行加行级排他锁，别人（其他 relay）不能同时改或再锁它们。
		// SKIP LOCKED：遇到已被别人锁住的行直接跳过，不去等锁。
		//   这样多个 relay 实例可以同时跑：A 锁住 1–100 行，B 自动去处理 101 行往后，
		//   谁也不会阻塞谁，也不会重复领到同一行。
		//   （若不用 SKIP LOCKED，B 会一直卡在等 A 提交，吞吐退化成串行。）
		//
		// 条件里的 now() 是数据库时间，和 published_at 的写入用同一个时钟。
		var rows []models.Outbox
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("published_at IS NULL AND available_at <= now()").
			Order("available_at").
			Order("id").
			Limit(batch).
			Find(&rows).Error; err != nil {
			return fmt.Errorf("领取 outbox: %w", err)
		}
		claimed = len(rows)

		// 逐条发布。一条失败不打断整批：失败的记账后继续发下一条，
		// 否则一条坏消息会把同批其他正常消息一起卡住。
		for _, row := range rows {
			if err := publish(ctx, row); err != nil {
				// ctx 已取消（SIGTERM 优雅关闭 / 超时）时，失败不是 Kafka 的问题，
				// 不要累加 attempts；整个事务回滚，行保持未发布，下次启动重发。
				// 否则每次正常停机都会把 attempts 加一，重试次数被白白吃掉。
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				// 真正的发布失败：记 attempts + last_error，行保持未发布，下一轮再试。
				if err := markOutboxFailed(tx, row.ID, err.Error()); err != nil {
					return err
				}
				continue
			}
			//到达kafka后就标记完成已经发布
			if err := markOutboxPublished(tx, row.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return claimed, err
}

func (r *outboxRepository) DeletePublishedBefore(ctx context.Context, cutoff time.Time, batch int) (int, error) {
	// cutoff 为零值等于删所有已发布行，必须拒绝
	if cutoff.IsZero() {
		return 0, fmt.Errorf("cutoff 不能为零值")
	}
	if batch <= 0 {
		return 0, fmt.Errorf("batch 必须大于 0")
	}
	// 先选出这一批 id；ORDER BY + LIMIT 都在子查询里。
	sub := r.db.WithContext(ctx).
		Model(&models.Outbox{}).
		Select("id").
		Where("published_at IS NOT NULL AND published_at < ?", cutoff).
		Order("published_at").
		Order("id").
		Limit(batch)

	// 外层按 id 删，Postgres 不支持 DELETE ... LIMIT。
	res := r.db.WithContext(ctx).Where("id IN (?)", sub).Delete(&models.Outbox{})
	if res.Error != nil {
		return 0, fmt.Errorf("删除过期 outbox: %w", res.Error)
	}
	return int(res.RowsAffected), nil
}

// markOutboxPublished 标记发布成功。条件 published_at IS NULL 防止重复覆盖；
// 失败次数 attempts 只在发布失败时累加。
func markOutboxPublished(tx *gorm.DB, id uint) error {
	// gorm.Expr("now()") 让数据库用自己的时钟写时间：
	// 领取条件用的是数据库 now()，两边同一个时钟，不受 relay 机器时间偏差影响。
	//
	// WHERE published_at IS NULL 是防御：如果同一行被并发标记（正常流程不该发生，
	// 但多实例或人工操作时可能），只有第一次生效，不会把已发布时间改来改去。
	res := tx.Model(&models.Outbox{}).
		Where("id = ? AND published_at IS NULL", id).
		Updates(map[string]any{"published_at": gorm.Expr("now()")})
	if res.Error != nil {
		return fmt.Errorf("标记 outbox %d 已发布: %w", id, res.Error)
	}
	return nil
}

// markOutboxFailed 记录发布失败：attempts+1、last_error，下一轮继续重试。
func markOutboxFailed(tx *gorm.DB, id uint, msg string) error {
	// gorm.Expr("attempts + 1") 拼成 SQL 的 attempts = attempts + 1：
	// 由数据库用「这一行此刻的值」加一，不是 Go 先读出来算好再写。
	// 好处是不会丢更新：即使两次失败交错，也不会把 2 次记成 1 次。
	// 注意 Expr 是原样拼 SQL 的，只能放固定表达式，绝不能塞用户输入。
	//
	// last_error 给运维排查用：为什么一直发布不出去。
	res := tx.Model(&models.Outbox{}).
		Where("id = ? AND published_at IS NULL", id).
		Updates(map[string]any{
			"attempts":   gorm.Expr("attempts + 1"),
			"last_error": msg,
		})
	if res.Error != nil {
		return fmt.Errorf("记录 outbox %d 发布失败: %w", id, res.Error)
	}
	return nil
}
