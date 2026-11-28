package service

import (
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
)

var (
	ErrInvalidInput  = errors.New("invalid input")
	ErrUsernameTaken = errors.New("username taken")
	ErrEmailTaken    = errors.New("email taken")
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9_]{3,50}$`)

// normalize 把 username/email 统一成规范形式：去首尾空格 + 转小写。
// password 不做处理，空格和大小写都是密码的一部分。
func normalize(username, email string) (string, string) {
	u := strings.ToLower(strings.TrimSpace(username))
	e := strings.ToLower(strings.TrimSpace(email))
	return u, e
}

// validateRegisterInput 校验注册参数，失败时返回包装了 ErrInvalidInput 的错误。
// 调用前 username/email 必须已经 normalize 过。
func validateRegisterInput(username, email, password string) error {
	// 用户名：只允许 3-50 位小写字母、数字、下划线
	if !usernamePattern.MatchString(username) {
		return fmt.Errorf("%w: 用户名必须为 3-50 位小写字母、数字或下划线", ErrInvalidInput)
	}

	// 邮箱：先限制长度，再校验格式
	if len(email) > 254 {
		return fmt.Errorf("%w: 邮箱长度不能超过 254 字节", ErrInvalidInput)
	}

	// addr.Address != email 用来拒绝 "Porter <a@b.com>" 这种带显示名的写法
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return fmt.Errorf("%w: 邮箱格式不正确", ErrInvalidInput)
	}

	// ParseAddress 会放过 a@b，这里再要求域名包含点
	at := strings.LastIndex(email, "@")
	if at == -1 || !strings.Contains(email[at+1:], ".") {
		return fmt.Errorf("%w: 邮箱域名不正确", ErrInvalidInput)
	}

	// 密码按字节数限制：bcrypt 只使用前 72 字节，超过直接拒绝而不是截断
	if len(password) < 6 || len(password) > 72 {
		return fmt.Errorf("%w: 密码长度必须为 6-72 字节", ErrInvalidInput)
	}

	return nil
}
