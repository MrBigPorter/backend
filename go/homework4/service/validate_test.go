package service

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateRegisterInput(t *testing.T) {
	tests := []struct {
		name     string
		username string
		email    string
		password string
		wantErr  bool
	}{
		{name: "合法", username: "porter", email: "porter@example.com", password: "123456"},
		{name: "用户名太短", username: "ab", email: "porter@example.com", password: "123456", wantErr: true},
		{name: "用户名太长", username: strings.Repeat("a", 51), email: "porter@example.com", password: "123456", wantErr: true},
		{name: "用户名含中文", username: "用户abc", email: "porter@example.com", password: "123456", wantErr: true},
		{name: "用户名含空格", username: "por ter", email: "porter@example.com", password: "123456", wantErr: true},
		{name: "用户名含尖括号", username: "porter<script>", email: "porter@example.com", password: "123456", wantErr: true},
		{name: "邮箱没有@", username: "porter", email: "porter.example.com", password: "123456", wantErr: true},
		{name: "邮箱域名没有点", username: "porter", email: "porter@example", password: "123456", wantErr: true},
		{name: "邮箱超过254字节", username: "porter", email: strings.Repeat("a", 245) + "@example.com", password: "123456", wantErr: true},
		{name: "密码5字节", username: "porter", email: "porter@example.com", password: "12345", wantErr: true},
		{name: "密码73字节", username: "porter", email: "porter@example.com", password: strings.Repeat("a", 73), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRegisterInput(tt.username, tt.email, tt.password)

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			// 出错时还必须是 ErrInvalidInput，handler 才能映射成 400
			if tt.wantErr && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, 不是 ErrInvalidInput", err)
			}
		})
	}
}

func TestNormalizeNickname(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
		ok    bool
	}{
		{name: "普通英文", input: "alice", want: "alice", ok: true},
		{name: "去首尾空格", input: "  alice  ", want: "alice", ok: true},
		{name: "单个汉字", input: "阿", want: "阿", ok: true},
		{name: "50 个汉字", input: strings.Repeat("阿", 50), want: strings.Repeat("阿", 50), ok: true},
		{name: "51 个汉字", input: strings.Repeat("阿", 51), ok: false},
		{name: "空字符串", input: "", ok: false},
		{name: "全空格", input: "   ", ok: false},
		{name: "换行", input: "a\nb", ok: false},
		{name: "NUL", input: "a\x00b", ok: false},
		{name: "制表符", input: "a\tb", ok: false},
		// ZWJ 是 Cf 格式字符，不是 Cc 控制字符；家庭 emoji 必须放行。
		{name: "ZWJ emoji", input: "👨‍👩‍👧‍👦", want: "👨‍👩‍👧‍👦", ok: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := normalizeNickname(tt.input)

			if ok != tt.ok {
				t.Fatalf("ok = %v, 期望 %v, got = %q", ok, tt.ok, got)
			}
			if tt.ok && got != tt.want {
				t.Fatalf("got = %q, 期望 %q", got, tt.want)
			}
		})
	}
}

func TestValidateChangePassword(t *testing.T) {
	tests := []struct {
		name        string
		oldPassword string
		newPassword string
		wantErr     bool
	}{
		{name: "合法", oldPassword: "oldpass", newPassword: "newpass"},
		{name: "旧密码为空", oldPassword: "", newPassword: "newpass", wantErr: true},
		{name: "新密码为空", oldPassword: "oldpass", newPassword: "", wantErr: true},
		{name: "新密码 5 字节", oldPassword: "oldpass", newPassword: "12345", wantErr: true},
		{name: "新密码 6 字节", oldPassword: "oldpass", newPassword: "123456"},
		{name: "新密码 72 字节", oldPassword: "oldpass", newPassword: strings.Repeat("a", 72)},
		{name: "新密码 73 字节", oldPassword: "oldpass", newPassword: strings.Repeat("a", 73), wantErr: true},
		{name: "新旧密码相同", oldPassword: "oldpass", newPassword: "oldpass", wantErr: true},
		// 旧密码只检查非空，长度上限交给 bcrypt；这里验证不会提前拒绝。
		{name: "旧密码 73 字节", oldPassword: strings.Repeat("a", 73), newPassword: "newpass"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateChangePassword(tt.oldPassword, tt.newPassword)

			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if tt.wantErr && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, 不是 ErrInvalidInput", err)
			}
		})
	}
}
