package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 这两个用例通过子进程执行 main：main 内部调用 os.Exit，在测试进程里直接调会
// 把 go test 一起结束掉。子进程只跑指定用例，靠环境变量区分角色。

func runMigrateHelper(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainUsageExitCode$")
	cmd.Env = append(os.Environ(), "MIGRATE_TEST_HELPER=1")
	cmd.Args = append(cmd.Args, "--")
	cmd.Args = append(cmd.Args, args...)
	if wd, err := os.Getwd(); err == nil {
		cmd.Dir = filepath.Dir(filepath.Dir(wd))
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return string(out), ee.ExitCode()
	}
	t.Fatalf("运行子进程失败: %v", err)
	return "", -1
}

func TestMainUsageExitCode(t *testing.T) {
	if os.Getenv("MIGRATE_TEST_HELPER") != "1" {
		out, code := runMigrateHelper(t)
		if code != 2 {
			t.Fatalf("无参数退出码 = %d, 期望 2；输出: %s", code, out)
		}
		if !strings.Contains(out, "用法: migrate") {
			t.Fatalf("缺少用法提示: %s", out)
		}
		return
	}

	args := helperArgs()
	os.Args = append([]string{"migrate"}, args...)
	main()
}

func helperArgs() []string {
	for i, a := range os.Args {
		if a == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

func TestUnknownCommandExitCode(t *testing.T) {
	out, code := runMigrateHelper(t, "bogus")
	if code != 2 {
		t.Fatalf("未知命令退出码 = %d, 期望 2；输出: %s", code, out)
	}
	if !strings.Contains(out, "用法: migrate") {
		t.Fatalf("缺少用法提示: %s", out)
	}
}
