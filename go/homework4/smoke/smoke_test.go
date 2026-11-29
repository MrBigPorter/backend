//go:build smoke

package smoke

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

const defaultBaseURL = "http://localhost:8080"

// apiResponse 对应 pkg/response 的统一返回结构。
type apiResponse struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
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

	req, err := http.NewRequest(http.MethodPost, baseURL()+"/api/v1"+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s 失败（服务是否已启动？）: %v", path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	return resp, raw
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
		wantKeys := []string{"id", "username", "email", "created_at"}
		if len(got.Data) != len(wantKeys) {
			t.Fatalf("响应字段数 = %d, 期望 %d，实际: %+v", len(got.Data), len(wantKeys), got.Data)
		}
		for _, k := range wantKeys {
			if _, ok := got.Data[k]; !ok {
				t.Fatalf("响应缺少字段 %q: %+v", k, got.Data)
			}
		}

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

	// 第 8 条（预留）：受保护接口 401、旧 token 失效。
	// 中间件目前未挂到业务路由，等文章接口接入后补：
	// 无 token 请求 /api/v1/posts 应 401；第 3 条的旧 token 也应 401。
}
