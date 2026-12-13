package db_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"blog/db"
	"blog/pkg/logger"

	"gorm.io/gorm"
)

func openTestDB(t *testing.T, level slog.Level) (*gorm.DB, *bytes.Buffer) {
	t.Helper()

	conn, buf, _ := openTestDBWithLogger(t, level)
	return conn, buf
}

// openTestDBWithLogger 额外返回底层 logger，用来构造“请求 logger”放进 context。
func openTestDBWithLogger(t *testing.T, level slog.Level) (*gorm.DB, *bytes.Buffer, *slog.Logger) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	var buf bytes.Buffer
	l, err := logger.New(logger.Options{Level: level, Format: "text", Writer: &buf})
	if err != nil {
		t.Fatalf("创建 logger 失败: %v", err)
	}

	conn, err := db.New(dsn, db.WithSlogLogger(l, level))
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	return conn, &buf, l
}

func TestWithSlogLoggerParameterizedSQL(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelInfo)

	var n int64
	// 用 GORM 构建的查询（而非 Raw），才会走 ParamsFilter 去掉参数值。
	if err := conn.Table("pg_class").Where("oid = ?", int64(987654321)).Count(&n).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "component=gorm") {
		t.Fatalf("SQL 日志缺少 component=gorm: %s", out)
	}
	if !strings.Contains(out, "oid = $1") {
		t.Fatalf("SQL 日志没有保留占位符: %s", out)
	}
	if strings.Contains(out, "987654321") {
		t.Fatalf("SQL 日志泄露了真实参数值: %s", out)
	}
}

// 原始 SQL 的 Row 路径（Raw(...).Scan，投递登记用的就是它）会绕过 ParamsFilter，
// 参数值会被拼进日志；日志层必须对邮箱做脱敏，否则 dev 的 Info 日志与
// 排障时的生产日志都会出现 PII。
// 期望规则：本地部分保留首字符，其余替换为 ***，域名保留。
func TestWithSlogLoggerRedactsEmailInRawSQL(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelInfo)

	var got string
	if err := conn.Raw(
		`SELECT ?::text`,
		"alice@example.com",
	).Scan(&got).Error; err != nil {
		t.Fatalf("执行原始 SQL 失败: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "alice@example.com") {
		t.Fatalf("SQL 日志泄露了原始邮箱: %s", out)
	}
	if !strings.Contains(out, "a***@example.com") {
		t.Fatalf("SQL 日志没有出现脱敏邮箱 %q: %s", "a***@example.com", out)
	}
}

// bcrypt 哈希属于凭据材料，Raw SQL 日志里同样不能出现完整值。
func TestWithSlogLoggerRedactsBcryptHash(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelInfo)

	const hash = "$2a$10$AxxNvADpy/HDexVfDzB7Cu5U8QFd0VVMgOS43/vXO1VkLlGo2M8ka"
	var got string
	if err := conn.Raw(`SELECT ?::text`, hash).Scan(&got).Error; err != nil {
		t.Fatalf("执行原始 SQL 失败: %v", err)
	}

	out := buf.String()
	if strings.Contains(out, hash) {
		t.Fatalf("SQL 日志泄露了完整 bcrypt 哈希: %s", out)
	}
	if !strings.Contains(out, "$2a$10$***") {
		t.Fatalf("SQL 日志没有出现脱敏哈希前缀: %s", out)
	}
}

func TestWithSlogLoggerSlowQuery(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelWarn)

	// 快查询在 Warn 级别下应该完全不输出。
	if err := conn.Exec("SELECT 1").Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if out := buf.String(); strings.Contains(out, "SQL executed") {
		t.Fatalf("Warn 级别不应记录快查询: %s", out)
	}

	buf.Reset()
	if err := conn.Exec("SELECT pg_sleep(0.25)").Error; err != nil {
		t.Fatalf("慢查询执行失败: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "SQL executed") {
		t.Fatalf("慢查询没有记 WARN: %s", out)
	}
}

func TestWithSlogLoggerError(t *testing.T) {
	conn, buf := openTestDB(t, slog.LevelWarn)

	if err := conn.Exec("SELECT * FROM table_that_does_not_exist").Error; err == nil {
		t.Fatal("查询不存在的表应该报错")
	}

	if out := buf.String(); !strings.Contains(out, "level=ERROR") {
		t.Fatalf("SQL 错误没有记 ERROR: %s", out)
	}
}

// context 里带了请求 logger 时，SQL 日志必须用那份 logger，从而带上 request_id。
func TestSQLLogUsesRequestLogger(t *testing.T) {
	conn, buf, base := openTestDBWithLogger(t, slog.LevelInfo)

	reqLog := base.With("request_id", "trace-5-7")
	ctx := logger.WithContext(context.Background(), reqLog)

	var n int64
	if err := conn.WithContext(ctx).Table("pg_class").Where("oid = ?", int64(987654321)).Count(&n).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}

	out := buf.String()
	for _, want := range []string{"request_id=trace-5-7", "component=gorm", "oid = $1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("SQL 日志缺少 %q: %s", want, out)
		}
	}
	if strings.Contains(out, "987654321") {
		t.Fatalf("SQL 日志泄露了真实参数值: %s", out)
	}
}

// context 里没有请求 logger 时，回退到构造时的全局 logger，不能打 request_id。
func TestSQLLogFallsBackWithoutRequestLogger(t *testing.T) {
	conn, buf, _ := openTestDBWithLogger(t, slog.LevelInfo)

	var n int64
	if err := conn.Table("pg_class").Where("oid = ?", int64(987654321)).Count(&n).Error; err != nil {
		t.Fatalf("查询失败: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "component=gorm") {
		t.Fatalf("兜底日志缺少 component=gorm: %s", out)
	}
	if strings.Contains(out, "request_id=") {
		t.Fatalf("没有请求上下文却打出了 request_id: %s", out)
	}
}

// 客户端断开 / 请求超时都必须让 SQL 随 context 取消，而不是继续跑满。
func TestQueryCanceledByContext(t *testing.T) {
	cases := []struct {
		name    string
		prepare func() (context.Context, context.CancelFunc)
		wantErr error
	}{
		{
			name: "客户端断开 context.Canceled",
			prepare: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				time.AfterFunc(100*time.Millisecond, cancel)
				return ctx, cancel
			},
			wantErr: context.Canceled,
		},
		{
			name: "请求超时 DeadlineExceeded",
			prepare: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 100*time.Millisecond)
			},
			wantErr: context.DeadlineExceeded,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn, _ := openTestDB(t, slog.LevelInfo)
			ctx, cancel := tc.prepare()
			defer cancel()

			start := time.Now()
			err := conn.WithContext(ctx).Exec("SELECT pg_sleep(1)").Error
			elapsed := time.Since(start)

			if err == nil {
				t.Fatal("context 取消后查询仍然成功返回")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v，期望 %v", err, tc.wantErr)
			}
			if elapsed > 600*time.Millisecond {
				t.Fatalf("耗时 %v，查询没有随 context 及时取消", elapsed)
			}
		})
	}
}

// WithPool 必须真正作用到底层 database/sql；否则压测时仍是无限建连。
func TestWithPoolSetsLimit(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	conn, err := db.New(dsn, db.WithPool(db.PoolConfig{
		MaxOpenConns:    5,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: 10 * time.Second,
	}))
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	if got := sqlDB.Stats().MaxOpenConnections; got != 5 {
		t.Fatalf("MaxOpenConnections = %d，期望 5", got)
	}
}

// TestWithPoolStatsTrace 打印并发过程中的池状态，用 -v 运行观察排队。
//
//	TEST_DATABASE_URL=... go test -v -run TestWithPoolStatsTrace ./db/
func TestWithPoolStatsTrace(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	// 故意把上限压到 3，9 个并发查询就会排成 3 波。
	conn, err := db.New(dsn, db.WithPool(db.PoolConfig{
		MaxOpenConns:    3,
		MaxIdleConns:    1,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: 10 * time.Second,
	}))
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	const goroutines = 9
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			// 每个查询占住连接 150ms，让采样能观察到占用与排队。
			if err := conn.Exec("SELECT pg_sleep(0.15)").Error; err != nil {
				t.Errorf("并发查询失败: %v", err)
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	close(start)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	type snapshot struct {
		open, inUse, idle int
		wait              int64
	}
	prev := snapshot{open: -1}
	sawSaturated := false
	logSnapshot := func(prefix string) {
		s := sqlDB.Stats()
		cur := snapshot{open: s.OpenConnections, inUse: s.InUse, idle: s.Idle, wait: s.WaitCount}
		if cur != prev {
			t.Logf("%s: Open=%d InUse=%d Idle=%d WaitCount=%d",
				prefix, cur.open, cur.inUse, cur.idle, cur.wait)
			prev = cur
		}
		if s.InUse == 3 && s.Idle == 0 {
			sawSaturated = true
		}
	}

	for {
		select {
		case <-done:
			logSnapshot("最终")
			s := sqlDB.Stats()
			if s.MaxOpenConnections != 3 {
				t.Fatalf("MaxOpenConnections = %d，期望 3", s.MaxOpenConnections)
			}
			if s.WaitCount == 0 {
				t.Fatalf("并发查询没有排队，WaitCount = 0")
			}
			if !sawSaturated {
				t.Fatalf("没有采样到 3 条连接同时被占用的状态")
			}
			return
		case <-ticker.C:
			logSnapshot("采样")
		}
	}
}

// 上限压到 1 时，并发请求应全部成功并排队等待，而不是各自新建连接。
func TestWithPoolQueuesConcurrentQueries(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 TEST_DATABASE_URL，跳过数据库测试")
	}

	conn, err := db.New(dsn, db.WithPool(db.PoolConfig{
		MaxOpenConns:    1,
		MaxIdleConns:    1,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: 10 * time.Second,
	}))
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	const goroutines = 10
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := conn.Exec("SELECT pg_sleep(0.02)").Error; err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("并发查询失败: %v", err)
	}

	stats := sqlDB.Stats()
	if stats.MaxOpenConnections != 1 {
		t.Fatalf("MaxOpenConnections = %d，期望 1", stats.MaxOpenConnections)
	}
	if stats.WaitCount == 0 {
		t.Fatalf("并发查询没有排队，WaitCount = 0")
	}
}
