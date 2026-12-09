package service

import (
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	minPasswordBytes = 6
	maxPasswordBytes = 72
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9_]{3,50}$`)
var nicknameRe = regexp.MustCompile(`^\P{Cc}{1,50}\z`)

// normalizeAccount 把用户名、邮箱、登录账号统一成入库时的形式：
// 去首尾空格并转小写。三者规则一致，所以共用这一处。
func normalizeAccount(account string) string {
	return strings.ToLower(strings.TrimSpace(account))
}

// normalize 把 username/email 统一成规范形式。
// password 不做处理，空格和大小写都是密码的一部分。
func normalize(username, email string) (string, string) {
	return normalizeAccount(username), normalizeAccount(email)
}

// normalizeNickname 去掉昵称首尾空格，再校验 1-50 个 rune。
// 正则里的 \P{Cc} 会拒绝 NUL、换行等控制字符。
func normalizeNickname(name string) (string, bool) {
	nickname := strings.TrimSpace(name)
	return nickname, nicknameRe.MatchString(nickname)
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

	// 密码按字节数限制：bcrypt 只接受 6-72 字节，超过直接拒绝而不是截断
	return validatePasswordRange(password)
}

// validatePasswordRange 校验注册和改密时的新密码：6-72 字节。
// 用 len 而不是 rune 计数，因为 bcrypt 的上限是字节数。
func validatePasswordRange(password string) error {
	if len(password) < minPasswordBytes || len(password) > maxPasswordBytes {
		return fmt.Errorf("%w: 密码长度必须为 %d-%d 字节", ErrInvalidInput, minPasswordBytes, maxPasswordBytes)
	}
	return nil
}

// validateLoginInput 校验登录参数，失败时返回包装了 ErrInvalidInput 的错误。
// 只检查非空和 bcrypt 的 72 字节上限；account 不校验格式，
// 因为用户名和邮箱共用同一个字段，格式错误最终都按凭据错误处理。
func validateLoginInput(account, password string) error {
	if account == "" || password == "" {
		return fmt.Errorf("%w: 账户或密码不正确", ErrInvalidInput)
	}

	// 登录只拦 bcrypt 无法处理的上限；太短交给 bcrypt 比对，
	// 最终按“账户或密码错误”处理，避免泄露密码长度规则。
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("%w: 账户或密码不正确", ErrInvalidInput)
	}

	return nil
}

// validateChangePassword 校验改密参数。
// 新密码必须 6-72 字节；旧密码只检查非空，是否匹配交给 bcrypt，
// 超过 72 字节时 bcrypt 会返回错误，最终按旧密码错误处理。
func validateChangePassword(oldPassword, newPassword string) error {
	if oldPassword == "" {
		return fmt.Errorf("%w: 旧密码不能为空", ErrInvalidInput)
	}
	if newPassword == "" {
		return fmt.Errorf("%w: 新密码不能为空", ErrInvalidInput)
	}
	if err := validatePasswordRange(newPassword); err != nil {
		return err
	}
	// 额外产品规则：不允许把密码改成和原来一样。
	if newPassword == oldPassword {
		return fmt.Errorf("%w: 新密码不能与旧密码相同", ErrInvalidInput)
	}
	return nil
}

func validatePostTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	n := utf8.RuneCountInString(title)
	if n < 1 || n > 200 {
		return "", fmt.Errorf("%w: 请输入1到200字符的标题", ErrInvalidInput)
	}
	return title, nil
}

func validatePostContent(content string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("%w: 内容不能为空", ErrInvalidInput)
	}
	return nil
}

// validateSearchQuery 校验搜索词，返回 trim 后的值；空串表示不过滤。
func validateSearchQuery(raw string) (string, error) {
	//去掉首尾
	q := strings.TrimSpace(raw)
	if q == "" {
		return "", nil
	}
	//非法 UTF-8
	if !utf8.ValidString(q) {
		return "", fmt.Errorf("%w: 搜索词包含非法 UTF-8", ErrInvalidInput)
	}
	//含 NUL
	if strings.ContainsRune(q, 0) {
		return "", fmt.Errorf("%w: 搜索词包含 NUL 字符", ErrInvalidInput)
	}
	//长度
	if utf8.RuneCountInString(q) > 200 {
		return "", fmt.Errorf("%w: 搜索词长度不能超过 200 个字符", ErrInvalidInput)
	}
	return q, nil
}
