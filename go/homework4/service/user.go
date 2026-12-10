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
// 校验通过后：
//  1. 用 publicBaseURL + "/" + FinalKey 拼出公网地址（公共桶，纯拼接，不访问 R2）
//  2. 调用 users.BindAvatar 的单个事务完成「新文件标记占用、旧文件释放、users 换指针」三步
//  3. 重新读一次 profile 返回，保证响应字段与落库结果一致
func (s *UserService) BindAvatar(ctx context.Context, userID, fileID uint) (*ProfileResult, error) {
	// 只读预查：先分清楚 404（不是自己的/不存在）和 400（用途或状态不对），
	// 避免把本该 400 的请求送进事务后统一变成 404。
	file, err := s.files.FindByIDAndUser(ctx, fileID, userID)
	if err != nil {
		// 已经是 repository.ErrNotFound 或其包装，原样返回即可；errors.Is 仍能识别。
		return nil, err
	}
	if file.Purpose != models.FilePurposeAvatar || file.Status != models.FileStatusReady {
		return nil, ErrAvatarFileInvalid
	}

	// 事务内部会再次校验文件状态（防并发窗口内被改），此处失败同样映射为 404。
	url := s.publicBaseURL + "/" + file.FinalKey
	if _, err := s.users.BindAvatar(ctx, userID, fileID, url); err != nil {
		return nil, err
	}

	// 事务已提交，重读出完整资料，返回给 handler 直接序列化。
	profile, err := s.users.FindProfileByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	return newProfileResult(profile), nil
}
