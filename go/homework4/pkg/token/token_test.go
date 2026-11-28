package token_test

import (
	"testing"
	"time"

	"blog/pkg/token"

	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "test-secret-at-least-32-bytes-long"

func TestSignParseRoundTrip(t *testing.T) {
	raw, expiresAt, err := token.Sign(testSecret, 42, 3, "porter")
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	if raw == "" {
		t.Fatal("Sign() returned empty token")
	}

	// Sign 返回的过期时间应在 24 小时左右。
	if d := time.Until(expiresAt); d < 23*time.Hour || d > 25*time.Hour {
		t.Errorf("expiresAt = %v, want about 24h from now", d)
	}

	claims, err := token.Parse(testSecret, raw)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if claims.UserID != 42 {
		t.Errorf("UserID = %d, want 42", claims.UserID)
	}
	if claims.Username != "porter" {
		t.Errorf("Username = %q, want porter", claims.Username)
	}
	if claims.Version != 3 {
		t.Errorf("Version = %d, want 3", claims.Version)
	}
	if claims.Issuer != "blog" {
		t.Errorf("Issuer = %q, want blog", claims.Issuer)
	}
	if claims.IssuedAt == nil || claims.ExpiresAt == nil {
		t.Fatal("IssuedAt/ExpiresAt should not be nil")
	}
}

func TestParseRejectsInvalid(t *testing.T) {
	now := time.Now()

	cases := []struct {
		name   string
		raw    string
		secret string
	}{
		{
			name:   "错误密钥",
			raw:    signRaw(t, testSecret, validClaims(now)),
			secret: "another-secret-at-least-32-bytes-long",
		},
		{
			name:   "篡改 token",
			raw:    signRaw(t, testSecret, validClaims(now)) + "x",
			secret: testSecret,
		},
		{
			name: "已过期",
			raw: signRaw(t, testSecret, token.Claims{
				UserID:   1,
				Username: "porter",
				Version:  1,
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "blog",
					IssuedAt:  jwt.NewNumericDate(now.Add(-2 * time.Hour)),
					ExpiresAt: jwt.NewNumericDate(now.Add(-time.Hour)),
				},
			}),
			secret: testSecret,
		},
		{
			name: "issuer 不符",
			raw: signRaw(t, testSecret, token.Claims{
				UserID:   1,
				Username: "porter",
				Version:  1,
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "other",
					IssuedAt:  jwt.NewNumericDate(now),
					ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
				},
			}),
			secret: testSecret,
		},
		{
			name: "缺少 exp",
			raw: signRaw(t, testSecret, token.Claims{
				UserID:   1,
				Username: "porter",
				Version:  1,
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:   "blog",
					IssuedAt: jwt.NewNumericDate(now),
				},
			}),
			secret: testSecret,
		},
		{
			name: "缺少 iat",
			raw: signRaw(t, testSecret, token.Claims{
				UserID:   1,
				Username: "porter",
				Version:  1,
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "blog",
					ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
				},
			}),
			secret: testSecret,
		},
		{
			name: "user_id 为 0",
			raw: signRaw(t, testSecret, token.Claims{
				UserID:   0,
				Username: "porter",
				Version:  1,
				RegisteredClaims: jwt.RegisteredClaims{
					Issuer:    "blog",
					IssuedAt:  jwt.NewNumericDate(now),
					ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
				},
			}),
			secret: testSecret,
		},
		{
			name:   "alg none",
			raw:    signNone(t, validClaims(now)),
			secret: testSecret,
		},
		{
			name:   "非法格式",
			raw:    "not-a-token",
			secret: testSecret,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := token.Parse(tc.secret, tc.raw); err == nil {
				t.Fatalf("Parse() error = nil, want error")
			}
		})
	}
}

func validClaims(now time.Time) token.Claims {
	return token.Claims{
		UserID:   1,
		Username: "porter",
		Version:  1,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "blog",
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	}
}

func signRaw(t *testing.T, secret string, claims token.Claims) string {
	t.Helper()
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("SignedString() error = %v", err)
	}
	return raw
}

func signNone(t *testing.T, claims token.Claims) string {
	t.Helper()
	raw, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("SignedString(none) error = %v", err)
	}
	return raw
}
