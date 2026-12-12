package token

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// New 生成一个邮箱验证 token 对，对应产品需求：
// 用户注册后要收到一封带验证链接的邮件，链接里的明文只出现在邮件里，
// 数据库只保存它的 SHA-256 指纹。
//
// 返回：
//   - plain：43 字符，拼进邮件链接 ?token=...，只给用户看；
//   - hash：64 字符 hex，写 email_verification_tokens.token_hash；
//   - err：系统熵不可用等故障。调用方必须放弃本次发信，
//     不能退化成可预测的 token。
func New() (plain, hash string, err error) {
	// 1. 32 字节密码学安全随机。用 crypto/rand 而不是 math/rand：
	//    前者不可预测，后者种子固定时能被推出来，token 就失去了意义。
	var b [32]byte
	_, err = rand.Read(b[:])
	if err != nil {
		return "", "", err
	}

	// 2. 二进制转 URL 安全的文本：RawURLEncoding 用 - 和 _ 代替 + 和 /，
	//    Raw 去掉尾部 = 填充。32 字节正好编成 43 字符，可直接拼进查询参数。
	plain = base64.RawURLEncoding.EncodeToString(b[:])

	// 3. 存库只存单向指纹：同样输入永远同样输出，但无法从指纹反推明文。
	//    库泄露时攻击者拿到 hash 也换不出能用的 token。
	hash = Hash(plain)
	return plain, hash, nil
}

// Hash 计算明文 token 的 SHA-256 十六进制指纹，对应两个产品需求：
//   - 签发时（New）把指纹写库，明文不留；
//   - 用户点链接验证时，服务把链接里的明文转成同样的指纹再查库。
//
// 两边共用这一个函数，保证编码格式一致（不会一边存 base64 一边存 hex）。
// 返回 64 个字符，正好放进 char(64) 列。
func Hash(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}
