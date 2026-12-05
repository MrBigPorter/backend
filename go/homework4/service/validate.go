package service

import (
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"
)

var usernamePattern = regexp.MustCompile(`^[a-z0-9_]{3,50}$`)

// normalize 把 username/email 统一成规范形式：去首尾空格 + 转小写。
// password 不做处理，空格和大小写都是密码的一部分。
func normalize(username, email string) (string, string) {
	u := strings.ToLower(strings.TrimSpace(username))
	e := strings.ToLower(strings.TrimSpace(email))
	return u, e
}

// normalizeAccount 把登录账号统一成用户名/邮箱入库时的形式。
// account 可能是用户名或邮箱，所以只做去空格和转小写，不判断类型。
func normalizeAccount(account string) string {
	return strings.ToLower(strings.TrimSpace(account))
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

// validateLoginInput 校验登录参数，失败时返回包装了 ErrInvalidInput 的错误。
// 只检查非空和 bcrypt 的 72 字节上限；account 不校验格式，
// 因为用户名和邮箱共用同一个字段，格式错误最终都按凭据错误处理。
func validateLoginInput(account, password string) error {
	if account == "" || password == "" {
		return fmt.Errorf("%w: 账户或密码不正确", ErrInvalidInput)
	}

	if len(password) > 72 {
		return fmt.Errorf("%w: 账户或密码不正确", ErrInvalidInput)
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
