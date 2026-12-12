package token_test

import (
	"strings"
	"testing"

	"blog/pkg/token"
)

// New 的返回要满足产品约束：明文 43 字符、hash 64 字符，且 hash 就是明文的指纹。
func TestNewTokenPair(t *testing.T) {
	plain, hash, err := token.New()
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	// 32 字节按 base64url 编码恰好 43 字符；带 + / = 会破坏邮件链接。
	if len(plain) != 43 {
		t.Errorf("len(plain) = %d, want 43", len(plain))
	}
	if strings.ContainsAny(plain, "+/=") {
		t.Errorf("plain = %q 含 URL 不安全的字符", plain)
	}

	// 32 字节 SHA-256 摘要转 hex 恰好 64 字符，正好放进 char(64) 列。
	if len(hash) != 64 {
		t.Errorf("len(hash) = %d, want 64", len(hash))
	}
	if hash != token.Hash(plain) {
		t.Errorf("hash 与 Hash(plain) 不一致：签发和验证会查不到同一条记录")
	}
}

// 两次签发不能产生相同 token，否则旧链接可能验证到别人的邮箱。
func TestNewTokenPairRandom(t *testing.T) {
	const rounds = 100
	seen := make(map[string]struct{}, rounds)
	for i := 0; i < rounds; i++ {
		plain, _, err := token.New()
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		if _, dup := seen[plain]; dup {
			t.Fatalf("第 %d 轮生成了重复 token: %q", i, plain)
		}
		seen[plain] = struct{}{}
	}
}

// Hash 必须稳定且与输入一一对应：同一明文永远同一指纹，改一个字符就变。
func TestHashStable(t *testing.T) {
	a1 := token.Hash("abc")
	a2 := token.Hash("abc")
	if a1 != a2 {
		t.Errorf("Hash(\"abc\") 两次结果不同: %q vs %q", a1, a2)
	}
	if a1 == token.Hash("abd") {
		t.Error("Hash 对不同输入返回了相同指纹")
	}
}
