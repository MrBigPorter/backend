// Package token 负责 JWT 的签发与解析，供 service 和鉴权中间件复用。
package token

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims 是写入 JWT 的自定义载荷。
// ver 与 users.token_version 对应，用于让旧 token 立即失效。
type Claims struct {
	UserID   uint   `json:"user_id"`
	Username string `json:"username"`
	Version  uint   `json:"ver"`
	// RegisteredClaims 提供标准字段：iss、iat、exp。
	jwt.RegisteredClaims
}

const (
	// TokenTTL 是 token 有效期：24 小时。
	TokenTTL = 24 * time.Hour
	// issuer 是签发方标识，解析时必须完全一致。
	issuer = "blog"
)

// Sign 用 HS256 签发 token，并返回 token 字符串和过期时间。
// 密钥由调用方从配置传入，本包不直接读环境变量。
func Sign(secret string, userID, version uint, username string) (string, time.Time, error) {
	now := time.Now()
	expiresAt := now.Add(TokenTTL)

	// 自定义 claims 与标准 claims 一起写入 token。
	claims := Claims{
		UserID:   userID,
		Username: username,
		Version:  version,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}

	// 固定使用 HS256，避免算法由外部输入决定。
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := t.SignedString([]byte(secret))
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, expiresAt, nil
}

// Parse 校验 token 并返回 claims。
// 只接受 HS256、issuer=blog、带 exp/iat 的 token，且拒绝 user_id=0。
func Parse(secret, raw string) (*Claims, error) {
	claims := &Claims{}

	token, err := jwt.ParseWithClaims(
		raw,
		claims,
		// keyFunc 只返回验签密钥；允许的算法已由 WithValidMethods 限定。
		func(t *jwt.Token) (any, error) {
			return []byte(secret), nil
		},
		// 限制算法，挡住 alg=none 等替换攻击。
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		// 校验签发方，防止其他系统签的 token 混入。
		jwt.WithIssuer(issuer),
		// 没有 exp 的 token 直接拒绝。
		jwt.WithExpirationRequired(),
		// iat 存在时校验其合法性；是否必须存在在下面单独检查。
		jwt.WithIssuedAt(),
	)
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, errors.New("invalid token")
	}

	// 自定义字段不合法时，按无效 token 处理。
	if claims.UserID == 0 {
		return nil, errors.New("invalid user id")
	}
	if claims.IssuedAt == nil {
		return nil, errors.New("missing issued at")
	}

	return claims, nil
}
