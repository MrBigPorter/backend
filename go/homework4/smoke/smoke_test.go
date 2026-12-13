//go:build smoke

package smoke

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const defaultBaseURL = "http://localhost:8080"

// smokeRequestID 由客户端固定传入，用来断言响应头、响应体和日志里的 ID 一致。
const smokeRequestID = "smoke-request-id"

// apiResponse 对应 pkg/response 的统一返回结构。
type apiResponse struct {
	Code      int            `json:"code"`
	Message   string         `json:"message"`
	Data      map[string]any `json:"data"`
	RequestID string         `json:"request_id"`
}

// state 是各子用例共享的数据。
// 子用例按顺序执行，不调用 t.Parallel，所以不需要加锁。
type state struct {
	username   string
	email      string
	password   string
	token      string
	registered bool
}

// baseURL 返回服务地址，默认 http://localhost:8080。
// 允许通过 SMOKE_BASE_URL 指向其他环境；末尾斜杠要去掉，避免拼出 //api/v1。
func baseURL() string {
	if u := os.Getenv("SMOKE_BASE_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return defaultBaseURL
}

// post 发一次 JSON 请求，返回原始响应和 body。
// 读完 body 再返回，调用方可以安全关闭 resp.Body。
func post(t *testing.T, path, body string) (*http.Response, []byte) {
	t.Helper()
	return request(t, http.MethodPost, path, body, "")
}

// request 是业务接口的请求函数，自动补 /api/v1 前缀。
func request(t *testing.T, method, path, body, token string) (*http.Response, []byte) {
	t.Helper()
	return requestAt(t, method, "/api/v1"+path, body, token)
}

// requestAt 用完整路径发请求，供 healthz 等根路径接口使用。
// body 为空时不设 Content-Type；token 为空时不带 Authorization。
//
// 服务开启限流时，冒烟请求可能被 429 打断。这里按 Retry-After 等待后重发，
// 最多 5 次；冒烟串行执行，重试不会放大并发。
func requestAt(t *testing.T, method, urlPath, body, token string) (*http.Response, []byte) {
	t.Helper()

	const maxAttempts = 5
	for attempt := 1; ; attempt++ {
		resp, raw := requestOnce(t, method, urlPath, body, token)
		if resp.StatusCode != http.StatusTooManyRequests || attempt == maxAttempts {
			return resp, raw
		}
		wait := retryAfter(resp, time.Second)
		t.Logf("%s %s 被限流（第 %d 次），%s 后重试", method, urlPath, attempt, wait)
		time.Sleep(wait)
	}
}

// requestOnce 发一次请求；调用方根据状态码决定是否重试。
func requestOnce(t *testing.T, method, urlPath, body, token string) (*http.Response, []byte) {
	t.Helper()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}

	req, err := http.NewRequest(method, baseURL()+urlPath, reader)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// 固定 request_id：失败响应里也会回显，枚举类断言才能逐字节比较。
	req.Header.Set("X-Request-ID", smokeRequestID)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s 失败（服务是否已启动？）: %v", method, urlPath, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	return resp, raw
}

// retryAfter 读取 Retry-After 秒数；缺失或非法时用 fallback，最多等 5 秒。
func retryAfter(resp *http.Response, fallback time.Duration) time.Duration {
	secs, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || secs < 1 {
		return fallback
	}
	if secs > 5 {
		secs = 5
	}
	return time.Duration(secs) * time.Second
}

// decode 把响应体解析成 apiResponse，不是合法 JSON 直接失败。
func decode(t *testing.T, raw []byte) apiResponse {
	t.Helper()

	var got apiResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v，原始内容: %s", err, raw)
	}
	return got
}

// wantStatus 断言 HTTP 状态码；失败时带上原始 body，方便定位。
func wantStatus(t *testing.T, resp *http.Response, raw []byte, want int) {
	t.Helper()

	if resp.StatusCode != want {
		t.Fatalf("状态码 = %d, 期望 %d，响应: %s", resp.StatusCode, want, raw)
	}
}

// wantCode 断言业务码。
func wantCode(t *testing.T, got apiResponse, want int) {
	t.Helper()

	if got.Code != want {
		t.Fatalf("业务码 = %d, 期望 %d，message: %s", got.Code, want, got.Message)
	}
}

// requireRegistered 让依赖已注册用户的检查在注册失败时跳过，而不是误报。
func requireRegistered(t *testing.T, st *state) {
	t.Helper()

	if !st.registered {
		t.Skip("注册失败，跳过依赖用户的检查")
	}
}

// registerUser 注册一个用户，失败直接 Fatal。
// 迭代 4.5b 起新用户默认未验证，登录会被 403 拦下；冒烟没有收信能力，
// 因此注册后直连数据库把 email_verified_at 置为 now()，只为继续验证登录之后的接口。
func registerUser(t *testing.T, username, email, password string) {
	t.Helper()

	body := fmt.Sprintf(`{"username":%q,"email":%q,"password":%q}`, username, email, password)
	resp, raw := post(t, "/register", body)
	wantStatus(t, resp, raw, http.StatusCreated)
	wantCode(t, decode(t, raw), 0)
	markEmailVerified(t, email)
}

// markEmailVerified 直连数据库标记邮箱已验证。
// 优先 SMOKE_DATABASE_URL，其次 DATABASE_URL；必须和被测服务连同一个库。
// 冒烟是手工运行的，缺数据库地址直接失败，避免登录用例被 403 误伤。
func markEmailVerified(t *testing.T, email string) {
	t.Helper()

	dsn := os.Getenv("SMOKE_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Fatalf("SMOKE_DATABASE_URL 或 DATABASE_URL 未设置，无法把 %s 标记为已验证", email)
	}

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("连接数据库失败: %v", err)
	}
	defer conn.Close()

	res, err := conn.Exec(
		`UPDATE users SET email_verified_at = now() WHERE email = $1 AND email_verified_at IS NULL`,
		email,
	)
	if err != nil {
		t.Fatalf("标记 %s 邮箱已验证失败: %v", email, err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("标记 %s 邮箱已验证影响 %d 行，期望 1 行（用户是否存在？）", email, n)
	}
}

// approveComments 直连数据库把评论置为 approved：
// 迭代 4 起评论默认 pending，公开列表只展示 approved，冒烟要先「审核」。
func approveComments(t *testing.T, ids []uint) {
	t.Helper()

	dsn := os.Getenv("SMOKE_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Fatalf("SMOKE_DATABASE_URL 或 DATABASE_URL 未设置，无法审核评论")
	}

	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("连接数据库失败: %v", err)
	}
	defer conn.Close()

	for _, id := range ids {
		res, err := conn.Exec(`UPDATE comments SET status = 'approved' WHERE id = $1 AND status = 'pending'`, id)
		if err != nil {
			t.Fatalf("审核评论 %d 失败: %v", id, err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			t.Fatalf("审核评论 %d 影响 %d 行，期望 1 行", id, n)
		}
	}
}

// login 登录并返回 token 和用户 id。
func login(t *testing.T, account, password string) (string, uint) {
	t.Helper()

	body := fmt.Sprintf(`{"account":%q,"password":%q}`, account, password)
	resp, raw := post(t, "/login", body)
	wantStatus(t, resp, raw, http.StatusOK)

	got := decode(t, raw)
	wantCode(t, got, 0)

	token, _ := got.Data["token"].(string)
	if token == "" {
		t.Fatalf("响应缺少 token: %+v", got.Data)
	}
	user, ok := got.Data["user"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺少 user 对象: %+v", got.Data)
	}
	id, _ := user["id"].(float64)
	return token, uint(id)
}

func TestSmoke(t *testing.T) {
	// 每次运行用唯一用户名，避免和开发库里的历史冒烟数据冲突。
	unique := fmt.Sprintf("smoke_%d", time.Now().UnixNano())
	st := &state{
		username: unique,
		email:    unique + "@example.com",
		password: "secret123",
	}

	t.Run("注册", func(t *testing.T) {
		// 故意带首尾空格和大写，验证服务端 trim + 转小写。
		inputName := " " + strings.ToUpper(st.username) + " "
		inputEmail := " " + strings.ToUpper(st.email) + " "
		body := fmt.Sprintf(`{"username":%q,"email":%q,"password":%q}`,
			inputName, inputEmail, st.password)

		resp, raw := post(t, "/register", body)
		wantStatus(t, resp, raw, http.StatusCreated)

		got := decode(t, raw)
		wantCode(t, got, 0)

		if got.Data["username"] != st.username {
			t.Fatalf("username = %v, 期望归一化为 %q", got.Data["username"], st.username)
		}
		if got.Data["email"] != st.email {
			t.Fatalf("email = %v, 期望归一化为 %q", got.Data["email"], st.email)
		}
		if _, ok := got.Data["password"]; ok {
			t.Fatal("响应泄露了 password 字段")
		}

		// 响应字段必须和 DTO 完全一致，多一个字段都算契约变化。
		// 迭代 4 起统一为八字段用户视图。
		wantKeys := []string{
			"id", "username", "email", "nickname",
			"avatar_url", "role", "created_at", "updated_at",
		}
		if len(got.Data) != len(wantKeys) {
			t.Fatalf("响应字段数 = %d, 期望 %d，实际: %+v", len(got.Data), len(wantKeys), got.Data)
		}
		for _, k := range wantKeys {
			if _, ok := got.Data[k]; !ok {
				t.Fatalf("响应缺少字段 %q: %+v", k, got.Data)
			}
		}

		// 冒烟不读邮件：直接改库标记已验证，否则后面的登录全部 403。
		markEmailVerified(t, st.email)
		st.registered = true
	})

	t.Run("重复注册", func(t *testing.T) {
		requireRegistered(t, st)

		// username 归一化后与已注册用户相同，邮箱换一个，冲突必须来自 username。
		body := fmt.Sprintf(`{"username":%q,"email":%q,"password":%q}`,
			" "+strings.ToUpper(st.username)+" ", "other_"+st.email, st.password)

		resp, raw := post(t, "/register", body)
		wantStatus(t, resp, raw, http.StatusConflict)

		got := decode(t, raw)
		wantCode(t, got, 40900)
		if got.Message != "用户名或邮箱已被注册" {
			t.Fatalf("message = %q, 期望统一文案", got.Message)
		}
	})

	t.Run("username 登录", func(t *testing.T) {
		requireRegistered(t, st)

		body := fmt.Sprintf(`{"account":%q,"password":%q}`, st.username, st.password)
		resp, raw := post(t, "/login", body)
		wantStatus(t, resp, raw, http.StatusOK)

		// token 不能进浏览器/代理缓存。
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, 期望 no-store", got)
		}

		got := decode(t, raw)
		wantCode(t, got, 0)

		token, _ := got.Data["token"].(string)
		if token == "" {
			t.Fatalf("响应缺少 token: %+v", got.Data)
		}
		st.token = token

		user, ok := got.Data["user"].(map[string]any)
		if !ok {
			t.Fatalf("响应缺少 user 对象: %+v", got.Data)
		}
		if user["username"] != st.username {
			t.Fatalf("user.username = %v, 期望 %q", user["username"], st.username)
		}
		if _, ok := user["password"]; ok {
			t.Fatal("响应泄露了 password 字段")
		}
	})

	t.Run("邮箱登录", func(t *testing.T) {
		requireRegistered(t, st)

		// 这次登录成功会让 token_version 再 +1，第 3 条拿到的 token 随之失效。
		// 当前没有挂中间件的受保护路由可以验证，等文章接口接入后补第 8 条。
		body := fmt.Sprintf(`{"account":%q,"password":%q}`,
			" "+strings.ToUpper(st.email)+" ", st.password)

		resp, raw := post(t, "/login", body)
		wantStatus(t, resp, raw, http.StatusOK)

		got := decode(t, raw)
		wantCode(t, got, 0)

		token, _ := got.Data["token"].(string)
		if token == "" {
			t.Fatalf("响应缺少 token: %+v", got.Data)
		}
	})

	t.Run("枚举防护", func(t *testing.T) {
		requireRegistered(t, st)

		// 用户存在但密码错 vs 用户不存在：响应必须无法区分。
		resp1, raw1 := post(t, "/login",
			fmt.Sprintf(`{"account":%q,"password":"wrongpass"}`, st.username))
		resp2, raw2 := post(t, "/login",
			fmt.Sprintf(`{"account":%q,"password":"wrongpass"}`, "nobody_"+st.username))

		wantStatus(t, resp1, raw1, http.StatusUnauthorized)
		wantStatus(t, resp2, raw2, http.StatusUnauthorized)

		got1 := decode(t, raw1)
		got2 := decode(t, raw2)
		wantCode(t, got1, 40100)
		wantCode(t, got2, 40100)
		if got1.Message != "用户名或密码错误" {
			t.Fatalf("message = %q, 期望统一文案", got1.Message)
		}
		if !bytes.Equal(raw1, raw2) {
			t.Fatalf("失败响应不一致:\n用户存在: %s\n用户不存在: %s", raw1, raw2)
		}
	})

	t.Run("缺字段", func(t *testing.T) {
		resp, raw := post(t, "/login", fmt.Sprintf(`{"account":%q}`, st.username))
		wantStatus(t, resp, raw, http.StatusBadRequest)

		got := decode(t, raw)
		wantCode(t, got, 40000)
	})

	t.Run("超过 1MB", func(t *testing.T) {
		big := `{"username":"bigbody","email":"bigbody@example.com","password":"secret123","pad":"` +
			strings.Repeat("a", 2<<20) + `"}`

		resp, raw := post(t, "/register", big)
		wantStatus(t, resp, raw, http.StatusBadRequest)

		got := decode(t, raw)
		wantCode(t, got, 40000)
	})

	// 第 8 条：文章接口 —— 草稿默认不可见、发布后公开、作者列表与软删除。
	t.Run("文章流程", func(t *testing.T) {
		requireRegistered(t, st)

		// 重新登录拿当前 token；st.token 已被“邮箱登录”挤掉，正好用来验证旧 token 401。
		tokenA, userAID := login(t, st.username, st.password)

		// 第二个用户 B：验证非作者 403、草稿伪装 404 与作者列表隔离。
		usernameB := st.username + "_b"
		registerUser(t, usernameB, usernameB+"@example.com", st.password)
		tokenB, _ := login(t, usernameB, st.password)

		// fetchList 拉列表并按 id 建索引。
		// 公开列表已是分页信封 {items:[...]}；作者列表暂时还是裸数组，
		// 这里两种形状都接受，3.12 之后无需再改。
		fetchList := func(t *testing.T, path, token string) map[float64]map[string]any {
			t.Helper()
			resp, raw := request(t, http.MethodGet, path, "", token)
			wantStatus(t, resp, raw, http.StatusOK)

			var envelope struct {
				Code int             `json:"code"`
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatalf("列表响应不是合法 JSON: %v，原始内容: %s", err, raw)
			}
			if envelope.Code != 0 {
				t.Fatalf("列表业务码 = %d，期望 0: %s", envelope.Code, raw)
			}

			var items []map[string]any
			if err := json.Unmarshal(envelope.Data, &items); err != nil {
				var page struct {
					Items []map[string]any `json:"items"`
				}
				if err := json.Unmarshal(envelope.Data, &page); err != nil {
					t.Fatalf("列表 data 既不是数组也不是分页信封: %v，原始内容: %s", err, raw)
				}
				items = page.Items
			}

			byID := make(map[float64]map[string]any, len(items))
			for _, p := range items {
				if id, ok := p["id"].(float64); ok {
					byID[id] = p
				}
			}
			return byID
		}

		draftBody := `{"title":"smoke title","content":"smoke content"}`

		// 无 token → 401。
		resp, raw := request(t, http.MethodPost, "/posts", draftBody, "")
		wantStatus(t, resp, raw, http.StatusUnauthorized)

		// 旧 token（第 3 条登录拿到的）→ 401。
		resp, raw = request(t, http.MethodPost, "/posts", draftBody, st.token)
		wantStatus(t, resp, raw, http.StatusUnauthorized)

		// 不传 status 默认草稿；伪造 user_id 必须被忽略，作者取自 token。
		body := fmt.Sprintf(`{"user_id":%d,"title":"  smoke title  ","content":"  smoke content  "}`,
			userAID+1000)
		resp, raw = request(t, http.MethodPost, "/posts", body, tokenA)
		wantStatus(t, resp, raw, http.StatusCreated)

		created := decode(t, raw)
		wantCode(t, created, 0)
		if created.Data["status"] != "draft" {
			t.Fatalf("status = %v，期望缺省 draft", created.Data["status"])
		}
		if created.Data["user_id"] != float64(userAID) {
			t.Fatalf("user_id = %v, 期望作者 %d（伪造值应被忽略）", created.Data["user_id"], userAID)
		}
		if created.Data["username"] != st.username {
			t.Fatalf("username = %v, 期望 %q", created.Data["username"], st.username)
		}
		if created.Data["title"] != "smoke title" {
			t.Fatalf("title = %v, 期望 trim 后的 smoke title", created.Data["title"])
		}
		if created.Data["content"] != "  smoke content  " {
			t.Fatalf("content = %v, 期望保留原文", created.Data["content"])
		}

		id, _ := created.Data["id"].(float64)
		if id == 0 {
			t.Fatalf("响应缺少文章 id: %+v", created.Data)
		}
		postPath := fmt.Sprintf("/posts/%d", uint(id))
		mePath := fmt.Sprintf("/users/me/posts/%d", uint(id))

		// 草稿不可见：公开列表不含、公开详情 404（不是 403，不能泄漏存在性）。
		if _, ok := fetchList(t, "/posts", "")[id]; ok {
			t.Fatalf("公开列表泄露草稿 id=%d", uint(id))
		}
		resp, raw = request(t, http.MethodGet, postPath, "", "")
		wantStatus(t, resp, raw, http.StatusNotFound)
		wantCode(t, decode(t, raw), 40400)

		// 公开接口忽略无效 token：列表仍 200，草稿仍 404，不能变成 401 或 500。
		fetchList(t, "/posts", "not-a-valid-token")
		resp, raw = request(t, http.MethodGet, postPath, "", "not-a-valid-token")
		wantStatus(t, resp, raw, http.StatusNotFound)

		// 作者能看到自己的草稿：列表含它（摘要无 content），详情带 content。
		mine := fetchList(t, "/users/me/posts", tokenA)
		if _, ok := mine[id]; !ok {
			t.Fatalf("作者列表缺少草稿 id=%d: %+v", uint(id), mine)
		}
		if mine[id]["content"] != nil {
			t.Fatalf("作者列表应只返回摘要，不应带 content: %+v", mine[id])
		}
		resp, raw = request(t, http.MethodGet, mePath, "", tokenA)
		wantStatus(t, resp, raw, http.StatusOK)
		if got := decode(t, raw); got.Data["content"] != "  smoke content  " {
			t.Fatalf("作者详情 content = %v", got.Data["content"])
		}

		// 作者列表只含自己的文章；B 既看不到 A 的草稿，也读不到详情。
		if _, ok := fetchList(t, "/users/me/posts", tokenB)[id]; ok {
			t.Fatalf("B 的作者列表出现了 A 的草稿 id=%d", uint(id))
		}
		resp, raw = request(t, http.MethodGet, mePath, "", tokenB)
		wantStatus(t, resp, raw, http.StatusNotFound)

		// 非作者发布/更新/删除草稿 → 404，而不是 403。
		resp, raw = request(t, http.MethodPatch, postPath+"/publish", "", tokenB)
		wantStatus(t, resp, raw, http.StatusNotFound)
		resp, raw = request(t, http.MethodPut, postPath, `{"title":"hacked"}`, tokenB)
		wantStatus(t, resp, raw, http.StatusNotFound)
		resp, raw = request(t, http.MethodDelete, postPath, "", tokenB)
		wantStatus(t, resp, raw, http.StatusNotFound)

		// 作者发布 → 200；发布后公开列表可见、公开详情可读。
		resp, raw = request(t, http.MethodPatch, postPath+"/publish", "", tokenA)
		wantStatus(t, resp, raw, http.StatusOK)
		wantCode(t, decode(t, raw), 0)

		if _, ok := fetchList(t, "/posts", "")[id]; !ok {
			t.Fatalf("发布后公开列表仍找不到 id=%d", uint(id))
		}
		resp, raw = request(t, http.MethodGet, postPath, "", "")
		wantStatus(t, resp, raw, http.StatusOK)
		if got := decode(t, raw); got.Data["status"] != "published" {
			t.Fatalf("发布后 status = %v", got.Data["status"])
		}
		// 公开详情同样忽略无效 token。
		resp, raw = request(t, http.MethodGet, postPath, "", "not-a-valid-token")
		wantStatus(t, resp, raw, http.StatusOK)

		// 已发布文章：非作者更新/删除 → 403。
		resp, raw = request(t, http.MethodPut, postPath, `{"title":"hacked"}`, tokenB)
		wantStatus(t, resp, raw, http.StatusForbidden)

		resp, raw = request(t, http.MethodDelete, postPath, "", tokenB)
		wantStatus(t, resp, raw, http.StatusForbidden)

		// 作者局部更新：只改 title，content 保持原值。
		resp, raw = request(t, http.MethodPut, postPath, `{"title":"updated title"}`, tokenA)
		wantStatus(t, resp, raw, http.StatusOK)
		updated := decode(t, raw)
		wantCode(t, updated, 0)
		if updated.Data["title"] != "updated title" {
			t.Fatalf("title = %v, 期望 updated title", updated.Data["title"])
		}
		if updated.Data["content"] != "  smoke content  " {
			t.Fatalf("content = %v, 期望未被覆盖", updated.Data["content"])
		}

		// 2MB 请求体 → 400（全局 1MB 上限）。
		big := `{"title":"too big","content":"` + strings.Repeat("a", 2<<20) + `"}`
		resp, raw = request(t, http.MethodPost, "/posts", big, tokenA)
		wantStatus(t, resp, raw, http.StatusBadRequest)

		// 作者软删 → 200；公开详情/公开列表/作者列表都看不到；重复删除 → 404。
		resp, raw = request(t, http.MethodDelete, postPath, "", tokenA)
		wantStatus(t, resp, raw, http.StatusOK)

		resp, raw = request(t, http.MethodGet, postPath, "", "")
		wantStatus(t, resp, raw, http.StatusNotFound)
		if _, ok := fetchList(t, "/posts", "")[id]; ok {
			t.Fatalf("软删后公开列表仍出现 id=%d", uint(id))
		}
		if _, ok := fetchList(t, "/users/me/posts", tokenA)[id]; ok {
			t.Fatalf("软删后作者列表仍出现 id=%d", uint(id))
		}

		resp, raw = request(t, http.MethodDelete, postPath, "", tokenA)
		wantStatus(t, resp, raw, http.StatusNotFound)
	})

	// 第 9 条：评论接口 —— 鉴权、作者校验、内容校验与软删除主路径。
	t.Run("评论流程", func(t *testing.T) {
		requireRegistered(t, st)

		// 重新登录拿当前 token（之前登录过多次，旧 token 已失效）。
		tokenA, userAID := login(t, st.username, st.password)

		// 第二个用户 B：只用来验证非作者删除 403。
		usernameB := st.username + "_commenter"
		registerUser(t, usernameB, usernameB+"@example.com", st.password)
		tokenB, _ := login(t, usernameB, st.password)

		// 先建一篇已发布文章用于挂评论（草稿不接受评论，见 6.5 探针）。
		resp, raw := request(t, http.MethodPost, "/posts",
			`{"title":"comment smoke","content":"comment body","status":"published"}`, tokenA)
		wantStatus(t, resp, raw, http.StatusCreated)
		createdPost := decode(t, raw)
		wantCode(t, createdPost, 0)

		postID, _ := createdPost.Data["id"].(float64)
		if postID == 0 {
			t.Fatalf("响应缺少文章 id: %+v", createdPost.Data)
		}
		postPath := fmt.Sprintf("/posts/%d", uint(postID))
		commentsPath := postPath + "/comments"

		// 无 token → 401。
		resp, raw = request(t, http.MethodPost, commentsPath, `{"content":"hello"}`, "")
		wantStatus(t, resp, raw, http.StatusUnauthorized)

		// 空内容 → 400，不落库。
		resp, raw = request(t, http.MethodPost, commentsPath, `{"content":"   "}`, tokenA)
		wantStatus(t, resp, raw, http.StatusBadRequest)
		wantCode(t, decode(t, raw), 40000)

		// 1001 个字符 → 400（上限按 rune 计算）。
		tooLong := fmt.Sprintf(`{"content":%q}`, strings.Repeat("你", 1001))
		resp, raw = request(t, http.MethodPost, commentsPath, tooLong, tokenA)
		wantStatus(t, resp, raw, http.StatusBadRequest)
		wantCode(t, decode(t, raw), 40000)

		// 文章不存在 → 404。
		resp, raw = request(t, http.MethodPost, "/posts/999999999/comments",
			`{"content":"orphan"}`, tokenA)
		wantStatus(t, resp, raw, http.StatusNotFound)
		wantCode(t, decode(t, raw), 40400)

		// 作者连续发两条：标题带空格，验证 trim；同时为顺序断言准备数据。
		var commentIDs []uint
		for _, content := range []string{"  first comment  ", "second comment"} {
			body := fmt.Sprintf(`{"content":%q,"user_id":%d,"status":"rejected"}`,
				content, userAID+1000)
			resp, raw = request(t, http.MethodPost, commentsPath, body, tokenA)
			wantStatus(t, resp, raw, http.StatusCreated)

			got := decode(t, raw)
			wantCode(t, got, 0)

			wantComment := strings.TrimSpace(content)
			if got.Data["content"] != wantComment {
				t.Fatalf("content = %v, 期望 %q", got.Data["content"], wantComment)
			}
			if got.Data["post_id"] != postID {
				t.Fatalf("post_id = %v, 期望 %v", got.Data["post_id"], postID)
			}
			// 伪造的 user_id/status 必须被忽略，作者/状态由服务端决定。
			if got.Data["user_id"] != float64(userAID) {
				t.Fatalf("user_id = %v, 期望作者 %d（伪造值应被忽略）", got.Data["user_id"], userAID)
			}
			if got.Data["username"] != st.username {
				t.Fatalf("username = %v, 期望 %q", got.Data["username"], st.username)
			}
			// DTO 九字段；status 由服务端决定为 pending，伪造值被忽略。
			wantKeys := []string{"id", "content", "post_id", "user_id", "username", "nickname", "avatar_url", "status", "created_at"}
			if len(got.Data) != len(wantKeys) {
				t.Fatalf("评论字段数 = %d, 期望 %d，实际: %+v",
					len(got.Data), len(wantKeys), got.Data)
			}
			for _, k := range wantKeys {
				if _, ok := got.Data[k]; !ok {
					t.Fatalf("评论缺少字段 %q: %+v", k, got.Data)
				}
			}
			if got.Data["status"] != "pending" {
				t.Fatalf("status = %v, 期望 pending（伪造的 rejected 应被忽略）", got.Data["status"])
			}

			id, _ := got.Data["id"].(float64)
			commentIDs = append(commentIDs, uint(id))
		}
		if len(commentIDs) != 2 || commentIDs[0] == 0 || commentIDs[1] == 0 {
			t.Fatalf("评论 id 异常: %+v", commentIDs)
		}

		// 未审核的评论不出现在公开列表。
		resp, raw = request(t, http.MethodGet, commentsPath, "", "")
		wantStatus(t, resp, raw, http.StatusOK)
		var pendingList struct {
			Code int `json:"code"`
			Data struct {
				Items []map[string]any `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &pendingList); err != nil {
			t.Fatalf("评论列表不是合法 JSON: %v，原始内容: %s", err, raw)
		}
		if len(pendingList.Data.Items) != 0 {
			t.Fatalf("pending 评论出现在公开列表: %s", raw)
		}

		// 审核通过后公开列表：无 token 可读，按 created_at ASC, id ASC 返回。
		approveComments(t, commentIDs)
		resp, raw = request(t, http.MethodGet, commentsPath, "", "")
		wantStatus(t, resp, raw, http.StatusOK)

		var list struct {
			Code int `json:"code"`
			Data struct {
				Items []map[string]any `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatalf("评论列表不是合法 JSON: %v，原始内容: %s", err, raw)
		}
		if len(list.Data.Items) != 2 {
			t.Fatalf("评论数 = %d, 期望 2: %s", len(list.Data.Items), raw)
		}
		if list.Data.Items[0]["content"] != "first comment" ||
			list.Data.Items[1]["content"] != "second comment" {
			t.Fatalf("评论顺序错误: %v, %v", list.Data.Items[0]["content"], list.Data.Items[1]["content"])
		}

		// 非作者删除 → 403；作者删除 → 200。
		commentPath := fmt.Sprintf("/comments/%d", commentIDs[0])
		resp, raw = request(t, http.MethodDelete, commentPath, "", tokenB)
		wantStatus(t, resp, raw, http.StatusForbidden)

		resp, raw = request(t, http.MethodDelete, commentPath, "", tokenA)
		wantStatus(t, resp, raw, http.StatusOK)

		// 删除后公开列表只剩一条；重复删除 → 404。
		resp, raw = request(t, http.MethodGet, commentsPath, "", "")
		wantStatus(t, resp, raw, http.StatusOK)
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatalf("评论列表不是合法 JSON: %v，原始内容: %s", err, raw)
		}
		if len(list.Data.Items) != 1 || list.Data.Items[0]["content"] != "second comment" {
			t.Fatalf("软删除后列表不符: %s", raw)
		}

		resp, raw = request(t, http.MethodDelete, commentPath, "", tokenA)
		wantStatus(t, resp, raw, http.StatusNotFound)
		wantCode(t, decode(t, raw), 40400)

		// 作者软删带评论的文章 → 200；文章行和评论行都保留（行保留由
		// service.TestDeletePostCascadesComments 断言），但评论接口按 404 隐藏。
		resp, raw = request(t, http.MethodPost, commentsPath,
			`{"content":"cascade"}`, tokenA)
		wantStatus(t, resp, raw, http.StatusCreated)

		resp, raw = request(t, http.MethodDelete, postPath, "", tokenA)
		wantStatus(t, resp, raw, http.StatusOK)

		resp, raw = request(t, http.MethodGet, commentsPath, "", "")
		wantStatus(t, resp, raw, http.StatusNotFound)
		wantCode(t, decode(t, raw), 40400)
	})

	// 第 10 条：健康检查 —— 根路径、免鉴权、带 request_id。
	t.Run("健康检查", func(t *testing.T) {
		resp, raw := requestAt(t, http.MethodGet, "/healthz", "", "")
		wantStatus(t, resp, raw, http.StatusOK)

		got := decode(t, raw)
		wantCode(t, got, 0)
		if got.Message != "ok" {
			t.Fatalf("message = %q, 期望 ok", got.Message)
		}
		// data 只允许一个 status 字段，不能把数据库等内部状态暴露出去。
		if got.Data["status"] != "ok" {
			t.Fatalf("data.status = %v, 期望 ok", got.Data["status"])
		}
		if len(got.Data) != 1 {
			t.Fatalf("data 字段数 = %d, 期望 1: %+v", len(got.Data), got.Data)
		}
		// 全局中间件对根路径同样生效。
		if got.RequestID != smokeRequestID {
			t.Fatalf("响应体 request_id = %q, 期望 %q", got.RequestID, smokeRequestID)
		}
		if id := resp.Header.Get("X-Request-Id"); id != smokeRequestID {
			t.Fatalf("响应头 X-Request-Id = %q, 期望 %q", id, smokeRequestID)
		}

		// 对抗：伪造 token 不能影响健康检查（healthz 不挂鉴权）。
		resp, raw = requestAt(t, http.MethodGet, "/healthz", "", "not-a-valid-token")
		wantStatus(t, resp, raw, http.StatusOK)

		// 对抗：healthz 只接受 GET，错误方法走统一 405。
		resp, raw = requestAt(t, http.MethodPost, "/healthz", `{"probe":true}`, "")
		wantStatus(t, resp, raw, http.StatusMethodNotAllowed)
		wantCode(t, decode(t, raw), 40500)

		// 对抗：查询参数不能改变结果，也不能触发额外探测。
		resp, raw = requestAt(t, http.MethodGet, "/healthz?verbose=1&down=1", "", "")
		wantStatus(t, resp, raw, http.StatusOK)
	})

	t.Run("未知路由统一 404", func(t *testing.T) {
		resp, raw := request(t, http.MethodGet, "/nope", "", "")
		wantStatus(t, resp, raw, http.StatusNotFound)

		got := decode(t, raw)
		wantCode(t, got, 40400)
		if got.RequestID != smokeRequestID {
			t.Fatalf("响应体 request_id = %q, 期望 %q", got.RequestID, smokeRequestID)
		}
		if id := resp.Header.Get("X-Request-Id"); id != smokeRequestID {
			t.Fatalf("响应头 X-Request-Id = %q, 期望 %q", id, smokeRequestID)
		}
	})

	t.Run("错误方法统一 405", func(t *testing.T) {
		resp, raw := request(t, http.MethodDelete, "/login", "", "")
		wantStatus(t, resp, raw, http.StatusMethodNotAllowed)

		got := decode(t, raw)
		wantCode(t, got, 40500)
		if got.RequestID != smokeRequestID {
			t.Fatalf("响应体 request_id = %q, 期望 %q", got.RequestID, smokeRequestID)
		}
	})
}

// TestHealthzDatabaseDown 验证依赖故障时 /healthz 返回 503，且不泄露内部细节。
// 正常运行冒烟时跳过：它要求数据库停掉、服务进程还活着，和上面的用例互斥。
//
//	docker compose stop db
//	SMOKE_HEALTHZ_DOWN=1 go test -tags smoke -count=1 -run TestHealthzDatabaseDown ./smoke
//	docker compose start db
func TestHealthzDatabaseDown(t *testing.T) {
	if os.Getenv("SMOKE_HEALTHZ_DOWN") != "1" {
		t.Skip("跳过：停掉数据库后设 SMOKE_HEALTHZ_DOWN=1 运行")
	}

	resp, raw := requestAt(t, http.MethodGet, "/healthz", "", "")
	wantStatus(t, resp, raw, http.StatusServiceUnavailable)

	got := decode(t, raw)
	wantCode(t, got, 50301)
	if got.RequestID != smokeRequestID {
		t.Fatalf("响应体 request_id = %q, 期望 %q", got.RequestID, smokeRequestID)
	}
	if got.Message != "服务器不可用" {
		t.Fatalf("message = %q, 期望统一文案", got.Message)
	}
	// 503 不带 data：内部错误只进日志，不出现在响应里。
	if got.Data != nil {
		t.Fatalf("503 不应返回 data: %+v", got.Data)
	}

	// 对抗：响应不能出现驱动、连接串、库名等依赖细节。
	lower := strings.ToLower(string(raw))
	for _, leak := range []string{
		"sql", "dial", "connection", "refused", "postgres", "gorm", "password",
	} {
		if strings.Contains(lower, leak) {
			t.Fatalf("503 响应泄露内部细节 %q: %s", leak, raw)
		}
	}
}
