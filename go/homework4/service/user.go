package service

import (
	"context"

	"blog/models"
	"blog/repository"
)

// UserService 承载「用户资料」相关的业务规则。
// 涉及文件字段时，它只做「该文件能不能当头像」的校验，
// 真正的多表原子写入（users + files.attached_at）交给 repository 的一个事务完成。
type UserService struct {
	users         repository.UserRepository
	files         repository.FileRepository
	publicBaseURL string // 公共桶的访问前缀，用于拼 FinalKey 得到完整 URL
}

func NewUserService(
	users repository.UserRepository,
	files repository.FileRepository,
	publicBaseURL string,
) *UserService {
	return &UserService{
		users:         users,
		files:         files,
		publicBaseURL: publicBaseURL,
	}
}

// BindAvatar 把 userID 的头像切换为 fileID 指向的文件，并返回最新的八字段资料。
//
// 前置校验（不满足则不进入事务）：
//   - 文件必须属于当前用户；他人文件、文件不存在、已软删 → repository.ErrNotFound（对调用方即 404）
//   - 文件 purpose 必须是 avatar、status 必须是 ready → ErrAvatarFileInvalid（对调用方即 400/code=40001）
//
// 校验通过后，调用 users.BindAvatar 的单个事务完成「新文件标记占用、旧文件释放、
// users 换指针」三步，再重读 profile 返回。
func (s *UserService) BindAvatar(ctx context.Context, userID, fileID uint) (*ProfileResult, error) {
	url, err := s.avatarURL(ctx, userID, fileID)
	if err != nil {
		return nil, err
	}
	// 事务内部会再次校验文件状态（防并发窗口内被改），此处失败同样映射为 404。
	if _, err := s.users.BindAvatar(ctx, userID, fileID, url); err != nil {
		return nil, err
	}
	return s.loadProfile(ctx, userID)
}

// UpdateProfile 是 PUT /users/me 的业务入口：昵称和头像可以只改一个，也可以一起改。
//
//   - nickname == nil 表示不改昵称；fileID == nil 表示不改头像
//   - 两个都不传 → ErrInvalidInput（handler 映射 400）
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
		var err error
		url, err = s.avatarURL(ctx, userID, *fileID)
		if err != nil {
			return nil, err
		}
	}

	if _, err := s.users.UpdateProfile(ctx, userID, fileID, nickname, url); err != nil {
		return nil, err
	}
	return s.loadProfile(ctx, userID)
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
