package service

import (
	"context"
	"errors"
	"log/slog"

	"blog/models"
	"blog/pkg/logger"
	"blog/pkg/storage"
	"blog/repository"
)

// UserService 承载「用户资料」相关的业务规则。
// 涉及文件字段时，它只做「该文件能不能当头像」的校验，
// 真正的多表原子写入（users + files.attached_at）交给 repository 的一个事务完成。
type UserService struct {
	users         repository.UserRepository
	files         repository.FileRepository
	store         storage.Store
	publicBucket  string // 头像对象所在桶
	publicBaseURL string
	filesEnabled  bool         // 上传/文件服务是否启用；关闭时不允许绑定新头像
	log           *slog.Logger // 可选依赖：为 nil 时旧头像清理失败静默降级
}

func NewUserService(
	users repository.UserRepository,
	files repository.FileRepository,
	store storage.Store,
	publicBucket string,
	publicBaseURL string,
) *UserService {
	return &UserService{
		users:         users,
		files:         files,
		store:         store,
		publicBucket:  publicBucket,
		publicBaseURL: publicBaseURL,
		filesEnabled:  true, // 默认启用，保持既有调用方行为
	}
}

// WithFileServiceEnabled 声明文件服务是否启用（对应配置 upload_enabled）。
// 关闭时绑定新头像返回 ErrFileServiceUnavailable；改昵称、解绑头像不受影响，
// 因为这两件事不依赖对象存储。
func (s *UserService) WithFileServiceEnabled(enabled bool) *UserService {
	s.filesEnabled = enabled
	return s
}

// WithLogger 接入启动时的 slog logger，用于记录旧头像清理失败。
// 不传时静默降级；日志只带文件 ID 和错误，不写文件内容。
func (s *UserService) WithLogger(l *slog.Logger) *UserService {
	s.log = l
	return s
}

// BindAvatar 把 userID 的头像切换为 fileID 指向的文件，并返回最新的八字段资料。
//
// 前置校验（不满足则不进入事务）：
//   - 文件服务已关闭 → ErrFileServiceUnavailable（对调用方即 503）
//   - 文件必须属于当前用户；他人文件、文件不存在、已软删 → repository.ErrNotFound（对调用方即 404）
//   - 文件 purpose 必须是 avatar、status 必须是 ready → ErrAvatarFileInvalid（对调用方即 400/code=40001）
//
// 校验通过后，调用 users.BindAvatar 的单个事务完成「新文件标记占用、旧文件释放、
// users 换指针」三步，再重读 profile 返回；事务提交后 best-effort 清理旧文件。
func (s *UserService) BindAvatar(ctx context.Context, userID, fileID uint) (*ProfileResult, error) {
	if !s.filesEnabled {
		return nil, ErrFileServiceUnavailable
	}
	url, err := s.avatarURL(ctx, userID, fileID)
	if err != nil {
		return nil, err
	}
	// 事务内部会再次校验文件状态（防并发窗口内被改），此处失败同样映射为 404。
	oldFileID, err := s.users.BindAvatar(ctx, userID, fileID, url)
	if err != nil {
		return nil, err
	}
	profile, err := s.loadProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	// 事务已提交：旧文件的 attached_at 已清空，此时才能软删并删对象。
	s.cleanupOldAvatar(ctx, userID, oldFileID, fileID)
	return profile, nil
}

func (s *UserService) DeleteAvatar(ctx context.Context, userID uint) (*ProfileResult, error) {
	// 1. 先解绑：清 users 两列 + 清 attached_at，同时拿到旧文件 ID
	oldFileID, err := s.users.ClearAvatar(ctx, userID)
	if err != nil {
		return nil, err
	}
	// 2. 本来就没头像：幂等成功
	if oldFileID == nil {
		return s.loadProfile(ctx, userID)
	}
	// 3. 拍快照拿 FinalKey（文件还在，只是 attached_at 已清）
	file, err := s.files.FindByIDAndUser(ctx, *oldFileID, userID)
	if err != nil {
		if !errors.Is(err, repository.ErrNotFound) {
			return nil, err // 真正的数据库故障，往上抛
		}
		// 文件记录已经不存在（比如被手动清理）：解绑已完成，没什么可删
		return s.loadProfile(ctx, userID)
	}

	// 4. 软删文件记录
	err = s.files.DeleteFile(ctx, *oldFileID, userID)
	if err != nil {
		return nil, err
	}
	// 5. best-effort 删公共桶对象
	if file != nil {
		_ = s.store.Delete(ctx, s.publicBucket, file.FinalKey)
	}
	return s.loadProfile(ctx, userID)
}

// UpdateProfile 是 PUT /users/me 的业务入口：昵称和头像可以只改一个，也可以一起改。
//
//   - nickname == nil 表示不改昵称；fileID == nil 表示不改头像
//   - 两个都不传 → ErrInvalidInput（handler 映射 400）
//   - 传了 fileID 但文件服务已关闭 → ErrFileServiceUnavailable（handler 映射 503）
//   - 头像校验规则与 BindAvatar 相同（他人/不存在/已软删 → 404；非头像或非 ready → 400/40001）
//
// 昵称和头像写入 repository 的同一个事务，任何一步失败都不会留下半截更新。
func (s *UserService) UpdateProfile(ctx context.Context, userID uint, nickname *string, fileID *uint) (*ProfileResult, error) {
	if nickname == nil && fileID == nil {
		return nil, ErrInvalidInput
	}

	// 昵称校验规则和原来改昵称接口一致：trim 后 1-50 个 rune，控制字符拒绝。
	if nickname != nil {
		normalized, ok := normalizeNickname(*nickname)
		if !ok {
			return nil, ErrInvalidInput
		}
		nickname = &normalized
	}

	// 传了头像才查文件并拼 URL；只改昵称时保持空串，repository 也不会写 avatar_url。
	var url string
	if fileID != nil {
		if !s.filesEnabled {
			return nil, ErrFileServiceUnavailable
		}
		var err error
		url, err = s.avatarURL(ctx, userID, *fileID)
		if err != nil {
			return nil, err
		}
	}

	oldFileID, err := s.users.UpdateProfile(ctx, userID, fileID, nickname, url)
	if err != nil {
		return nil, err
	}
	profile, err := s.loadProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	// 只有真的换了头像才清理旧文件；只改昵称时 fileID 为 nil。
	if fileID != nil {
		s.cleanupOldAvatar(ctx, userID, oldFileID, *fileID)
	}
	return profile, nil
}

// cleanupOldAvatar 在事务提交后 best-effort 清理被换下的旧头像：
// 软删文件记录，再删公共桶对象。任何一步失败只记 warn，不影响本次换头像的结果。
// 重新绑定同一个文件时 oldFileID == newFileID，必须跳过，否则会删掉刚绑上的文件。
func (s *UserService) cleanupOldAvatar(ctx context.Context, userID uint, oldFileID *uint, newFileID uint) {
	if oldFileID == nil || *oldFileID == newFileID {
		return
	}
	file, err := s.files.FindByIDAndUser(ctx, *oldFileID, userID)
	if err != nil {
		// 文件行可能已被别处删除；查不到没什么可清理，其他错误才值得告警。
		if !errors.Is(err, repository.ErrNotFound) {
			s.warnCleanup(ctx, *oldFileID, err)
		}
		return
	}
	if err := s.files.DeleteFile(ctx, *oldFileID, userID); err != nil {
		s.warnCleanup(ctx, *oldFileID, err)
		return
	}
	if file != nil {
		if err := s.store.Delete(ctx, s.publicBucket, file.FinalKey); err != nil {
			s.warnCleanup(ctx, *oldFileID, err)
		}
	}
}

// warnCleanup 记录一次旧头像清理失败。优先用请求级 logger，
// 让告警能和同一次请求的访问日志、SQL 日志串起来。
func (s *UserService) warnCleanup(ctx context.Context, fileID uint, err error) {
	log := s.log
	if reqLog := logger.FromContextIfPresent(ctx); reqLog != nil {
		log = reqLog
	}
	if log == nil {
		return
	}
	log.WarnContext(ctx, "cleanup old avatar failed", "file_id", fileID, "err", err)
}

// avatarURL 校验 fileID 能不能当当前用户的头像，并返回公共桶地址。
// 先做只读预查，是为了把「不是自己的/不存在（404）」和「用途或状态不对（400/40001）」
// 分开，而不是送进事务后统一变成 404。
func (s *UserService) avatarURL(ctx context.Context, userID, fileID uint) (string, error) {
	file, err := s.files.FindByIDAndUser(ctx, fileID, userID)
	if err != nil {
		// 已经是 repository.ErrNotFound 或其包装，原样返回；errors.Is 仍能识别。
		return "", err
	}
	if file.Purpose != models.FilePurposeAvatar || file.Status != models.FileStatusReady {
		return "", ErrAvatarFileInvalid
	}
	// 公共桶：纯字符串拼接，不访问 R2。
	return s.publicBaseURL + "/" + file.FinalKey, nil
}

// loadProfile 在写库成功后重读一次资料，保证响应字段与落库结果一致。
func (s *UserService) loadProfile(ctx context.Context, userID uint) (*ProfileResult, error) {
	profile, err := s.users.FindProfileByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	return newProfileResult(profile), nil
}
