package logger

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestParseFormat(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"小写 text", "text", "text", false},
		{"大写 JSON 归一化", "JSON", "json", false},
		{"非法格式", "xml", "", true},
		{"空字符串", "", "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseFormat(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseFormat(%q) 期望错误，实际 nil", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseFormat(%q) 意外错误: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("ParseFormat(%q) = %q, 期望 %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseLevel(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    slog.Level
		wantErr bool
	}{
		{"debug", "debug", slog.LevelDebug, false},
		{"大写 INFO 归一化", "INFO", slog.LevelInfo, false},
		{"warn", "warn", slog.LevelWarn, false},
		{"error", "error", slog.LevelError, false},
		{"非法级别", "trace", slog.LevelInfo, true},
		{"空字符串", "", slog.LevelInfo, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseLevel(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseLevel(%q) 期望错误，实际 nil", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseLevel(%q) 意外错误: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("ParseLevel(%q) = %v, 期望 %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestNewText(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Options{Level: slog.LevelInfo, Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}

	l.Info("hello", "user_id", 7)

	out := buf.String()
	for _, want := range []string{"level=INFO", "msg=hello", "user_id=7"} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q: %s", want, out)
		}
	}
}

func TestNewJSON(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Options{Level: slog.LevelInfo, Format: "json", Writer: &buf})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}

	l.Warn("slow", "latency", "1.2s")

	out := buf.String()
	for _, want := range []string{`"level":"WARN"`, `"msg":"slow"`, `"latency":"1.2s"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q: %s", want, out)
		}
	}
}

func TestNewInvalidFormat(t *testing.T) {
	l, err := New(Options{Format: "xml"})
	if err == nil {
		t.Fatal("非法格式应返回错误")
	}
	if l != nil {
		t.Fatalf("非法格式应返回 nil logger, 实际 %v", l)
	}
}

func TestNewLevelFilter(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(Options{Level: slog.LevelWarn, Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}

	l.Info("不该出现")
	l.Warn("该出现")

	out := buf.String()
	if strings.Contains(out, "不该出现") {
		t.Fatalf("Info 低于 Warn 不应输出: %s", out)
	}
	if !strings.Contains(out, "该出现") {
		t.Fatalf("Warn 应输出: %s", out)
	}
}

func TestContextRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	want, err := New(Options{Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}

	ctx := WithContext(context.Background(), want)
	if got := FromContext(ctx); got != want {
		t.Fatalf("FromContext 取到的 logger 与存入的不一致")
	}
}

func TestFromContextFallback(t *testing.T) {
	if got := FromContext(context.Background()); got != slog.Default() {
		t.Fatalf("没有 logger 时应回退 slog.Default()")
	}
}

// FromContextIfPresent 不回退：没存 logger 时必须返回 nil，存了则返回同一个。
func TestFromContextIfPresent(t *testing.T) {
	if got := FromContextIfPresent(context.Background()); got != nil {
		t.Fatalf("没有 logger 时应返回 nil，实际 %v", got)
	}

	var buf bytes.Buffer
	want, err := New(Options{Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	ctx := WithContext(context.Background(), want)
	if got := FromContextIfPresent(ctx); got != want {
		t.Fatalf("FromContextIfPresent 取到的 logger 与存入的不一致")
	}
}

func TestDiscard(t *testing.T) {
	l := Discard()
	if l == nil {
		t.Fatal("Discard 不应返回 nil")
	}
	l.Info("这条日志应被丢弃")
}
