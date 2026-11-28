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
