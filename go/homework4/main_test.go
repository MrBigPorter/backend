package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// run() 会一直跑到进程退出，因此启动失败分支用子进程验证：
// 子进程把 CONFIG_ENV 指向不存在的配置，run() 应在 app.Run 返回错误后退出码 1。

func TestRunExitsOneOnStartupFailure(t *testing.T) {
	if os.Getenv("BLOG_MAIN_HELPER") == "1" {
		os.Exit(run())
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestRunExitsOneOnStartupFailure$")
	cmd.Env = append(os.Environ(), "BLOG_MAIN_HELPER=1", "CONFIG_ENV=definitely-not-exist")
	out, err := cmd.CombinedOutput()

	if err == nil {
		t.Fatalf("子进程退出码 = 0, 期望 1；输出: %s", out)
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("运行子进程失败: %v", err)
	}
	if ee.ExitCode() != 1 {
		t.Fatalf("子进程退出码 = %d, 期望 1；输出: %s", ee.ExitCode(), out)
	}
	if !strings.Contains(string(out), "启动失败") {
		t.Fatalf("stderr 缺少启动失败提示: %s", out)
	}
}
