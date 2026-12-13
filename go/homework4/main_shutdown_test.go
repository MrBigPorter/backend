package main

// 8.2 优雅关闭回归：改密、资料更新、头像绑定在途时收到 SIGTERM，
// 三个请求都必须正常完成，进程退出码 0，无 panic、无 goroutine 泄漏。
//
// 做法：子进程跑真正的 main.run（和 main_test.go 的启动失败用例同一套路），
// 用 PostgreSQL 行锁把三个写请求卡在 users 行上，确认它们都在途后发 SIGTERM，
// 再释放锁；进程应等请求完成才退出。
//
// 数据库使用独立 schema，避免和 service/repository 包并行跑时互相 TRUNCATE。

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"blog/db"
	"blog/migrations"
	"blog/models"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const shutdownTestSchema = "main_shutdown_test"

// lockedBuffer 让子进程输出可以被测试边跑边读，不产生 data race。
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// envWithout 在继承环境变量时覆盖指定 key，避免同一 key 出现两次。
func envWithout(base []string, overrides ...string) []string {
	skip := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		skip[strings.SplitN(kv, "=", 2)[0]] = true
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if !skip[strings.SplitN(kv, "=", 2)[0]] {
			out = append(out, kv)
		}
	}
	return append(out, overrides...)
}

// setupShutdownSchema 建一个独立 schema 并迁移，返回带 search_path 的 DSN。
func setupShutdownSchema(t *testing.T, dsn string) string {
	t.Helper()

	admin, err := db.New(dsn)
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	if err := admin.Exec("DROP SCHEMA IF EXISTS " + shutdownTestSchema + " CASCADE").Error; err != nil {
		t.Fatalf("清理 schema 失败: %v", err)
	}
	if err := admin.Exec("CREATE SCHEMA " + shutdownTestSchema).Error; err != nil {
		t.Fatalf("创建 schema 失败: %v", err)
	}
	if sqlDB, err := admin.DB(); err == nil {
		sqlDB.Close()
	}

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("解析 TEST_DATABASE_URL 失败: %v", err)
	}
	q := u.Query()
	q.Set("search_path", shutdownTestSchema)
	u.RawQuery = q.Encode()

	scoped := u.String()
	if err := migrations.Up(scoped); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	t.Cleanup(func() {
		if admin, err := db.New(dsn); err == nil {
			admin.Exec("DROP SCHEMA IF EXISTS " + shutdownTestSchema + " CASCADE")
			if sqlDB, err := admin.DB(); err == nil {
				sqlDB.Close()
			}
		}
	})
	return scoped
}

func waitForHealth(t *testing.T, base string, waitCh <-chan error) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	client := &http.Client{Timeout: time.Second}
	for time.Now().Before(deadline) {
		select {
		case err := <-waitCh:
			t.Fatalf("服务在健康检查前退出: %v", err)
		default:
		}
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("等待 /healthz 超时")
}

func postJSON(t *testing.T, client *http.Client, url, body, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("请求 %s 失败: %v", url, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}

func TestRunGracefulShutdownWithInFlightProfileWrites(t *testing.T) {
	if os.Getenv("BLOG_SHUTDOWN_HELPER") == "1" {
		base := runtime.NumGoroutine()
		code := run()
		// 给异步收尾一点时间，再数一次；泄漏会让差值明显大于测试框架的固定开销。
		time.Sleep(300 * time.Millisecond)
		fmt.Fprintf(os.Stderr, "goroutines:before=%d,after=%d\n", base, runtime.NumGoroutine())
		os.Exit(code)
	}

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过优雅关闭回归")
	}
	scoped := setupShutdownSchema(t, dsn)

	// 准备数据库连接；用户和头像文件在注册后创建。
	conn, err := db.New(scoped)
	if err != nil {
		t.Fatalf("连接测试 schema 失败: %v", err)
	}

	// 取一个空闲端口，再关掉，交给子进程监听。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("取空闲端口失败: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestRunGracefulShutdownWithInFlightProfileWrites$")
	cmd.Env = envWithout(os.Environ(),
		"BLOG_SHUTDOWN_HELPER=1",
		"CONFIG_ENV=dev",
		"DATABASE_URL="+scoped,
		"PORT="+strconv.Itoa(port),
		"JWT_SECRET=shutdown-secret-at-least-32-bytes-long",
		// 打开业务开关让头像绑定真正走事务；R2 全空时 dev 降级 Disabled，
		// 绑定本身不访问对象存储，所以仍能成功。
		"UPLOAD_ENABLED=true",
		"R2_ACCOUNT_ID=", "R2_ACCESS_KEY_ID=", "R2_SECRET_ACCESS_KEY=",
		"R2_PRIVATE_BUCKET=", "R2_PUBLIC_BUCKET=", "R2_PUBLIC_BASE_URL=", "R2_ENDPOINT=",
		"REDIS_ADDR=",
	)
	out := &lockedBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动子进程失败: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
	})

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForHealth(t, baseURL, waitCh)

	// 登录拿 token。用户是直接插库的，密码是占位哈希，登录必然失败，
	// 所以这里改成走注册接口造一个能登录的用户，再把头像文件挂到它名下。
	client := &http.Client{Timeout: 45 * time.Second}
	status, body := postJSON(t, client, baseURL+"/api/v1/register",
		`{"username":"bob","email":"bob@example.com","password":"secret123"}`, "")
	if status != http.StatusCreated {
		t.Fatalf("注册失败: %d %s", status, body)
	}
	// 迭代 4.5b 起未验证账号登录返回 403；这个用例测的是优雅关闭，直接标已验证。
	if err := conn.Exec("UPDATE users SET email_verified_at = now() WHERE username = ?", "bob").Error; err != nil {
		t.Fatalf("标记 bob 邮箱已验证失败: %v", err)
	}
	status, body = postJSON(t, client, baseURL+"/api/v1/login",
		`{"account":"bob","password":"secret123"}`, "")
	if status != http.StatusOK {
		t.Fatalf("登录失败: %d %s", status, body)
	}
	var login struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &login); err != nil || login.Data.Token == "" {
		t.Fatalf("解析登录响应失败: %v %s", err, body)
	}
	token := login.Data.Token

	var bob models.User
	if err := conn.First(&bob, "username = ?", "bob").Error; err != nil {
		t.Fatalf("读取 bob 失败: %v", err)
	}
	bobFile := models.File{
		UserID:       bob.ID,
		Purpose:      models.FilePurposeAvatar,
		Status:       models.FileStatusReady,
		IncomingKey:  "incoming/bob.png",
		FinalBucket:  "blog-public",
		FinalKey:     "avatars/bob.png",
		OriginalName: "bob.png",
		ContentType:  "image/png",
		SizeBytes:    70,
	}
	if err := conn.Create(&bobFile).Error; err != nil {
		t.Fatalf("创建 bob 头像文件失败: %v", err)
	}

	// 锁住 bob 的 users 行：三个写请求都会在这一行上排队。
	lockDB, err := sql.Open("pgx", scoped)
	if err != nil {
		t.Fatalf("打开锁连接失败: %v", err)
	}
	defer lockDB.Close()
	lockTx, err := lockDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("开启锁事务失败: %v", err)
	}
	defer lockTx.Rollback()
	if _, err := lockTx.Exec("SELECT id FROM users WHERE id = $1 FOR UPDATE", bob.ID); err != nil {
		t.Fatalf("锁定用户行失败: %v", err)
	}

	type result struct {
		name   string
		status int
		body   string
		err    error
	}
	results := make(chan result, 3)
	fire := func(name, path, reqBody string) {
		go func() {
			req, err := http.NewRequest(http.MethodPut, baseURL+path, strings.NewReader(reqBody))
			if err != nil {
				results <- result{name: name, err: err}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := client.Do(req)
			if err != nil {
				results <- result{name: name, err: err}
				return
			}
			defer resp.Body.Close()
			var buf bytes.Buffer
			buf.ReadFrom(resp.Body)
			results <- result{name: name, status: resp.StatusCode, body: buf.String()}
		}()
	}
	fire("password", "/api/v1/users/me/password", `{"old_password":"secret123","new_password":"secret456"}`)
	fire("profile", "/api/v1/users/me", `{"nickname":"在途昵称"}`)
	fire("avatar", "/api/v1/users/me", fmt.Sprintf(`{"avatar_file_id":%d}`, bobFile.ID))

	// 三个接口平时都是毫秒级；500ms 内没有任何一个返回，说明都卡在行锁上。
	select {
	case r := <-results:
		t.Fatalf("请求 %s 在持锁期间就返回了: status=%d err=%v body=%s", r.name, r.status, r.err, r.body)
	case <-time.After(500 * time.Millisecond):
	}

	// 发 SIGTERM，等关闭流程开始后释放行锁。
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("发送 SIGTERM 失败: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	if err := lockTx.Rollback(); err != nil {
		t.Fatalf("释放行锁失败: %v", err)
	}

	got := make(map[string]result, 3)
	for i := 0; i < 3; i++ {
		select {
		case r := <-results:
			got[r.name] = r
		case <-time.After(40 * time.Second):
			t.Fatalf("等待在途请求完成超时，已完成: %+v", got)
		}
	}
	for name, r := range got {
		if r.err != nil {
			t.Errorf("请求 %s 失败: %v", name, r.err)
			continue
		}
		if r.status != http.StatusOK {
			t.Errorf("请求 %s 状态码 = %d，期望 200；body=%s", name, r.status, r.body)
		}
	}

	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("进程退出码非 0: %v\n输出:\n%s", err, out.String())
		}
	case <-time.After(45 * time.Second):
		t.Fatalf("进程在优雅关闭预算内没有退出\n输出:\n%s", out.String())
	}

	logs := out.String()
	for _, want := range []string{"收到退出信号", "server 已退出"} {
		if !strings.Contains(logs, want) {
			t.Errorf("日志缺少 %q:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "panic:") {
		t.Fatalf("关闭过程中出现 panic:\n%s", logs)
	}
	re := regexp.MustCompile(`goroutines:before=(\d+),after=(\d+)`)
	m := re.FindStringSubmatch(logs)
	if m == nil {
		t.Fatalf("日志缺少 goroutine 统计:\n%s", logs)
	}
	before, _ := strconv.Atoi(m[1])
	after, _ := strconv.Atoi(m[2])
	if after > before+3 {
		t.Errorf("goroutine 泄漏：before=%d after=%d\n%s", before, after, logs)
	}
}
