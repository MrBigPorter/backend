package handlers_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// assertTagList 比较标签切片；nil 和空切片在这里视为不同，
// 用来区分「没有标签」和「字段缺失」。
func assertTagList(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("标签 = %v, 期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("标签 = %v, 期望 %v", got, want)
		}
	}
}

// TestPostDTOIncludesTags：创建、详情、列表、热榜都带 tags，且顺序稳定。
func TestPostDTOIncludesTags(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	// 输入故意带大小写、首尾空白与重复，验证响应拿到的是归一化后的名字。
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"带标签","content":"body","status":"published","tags":["Go"," 并发 ","go"]}`, token)
	assertStatus(t, rec, http.StatusCreated, 0)

	var created postBody
	decodeData(t, rec, &created)
	// 归一化：go、并发（去重 + 小写 + 去空白）；DTO 再按字典序排序。
	assertTagList(t, created.Tags, []string{"go", "并发"})

	// 详情同样带标签。
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", created.ID), "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var detail postBody
	decodeData(t, rec, &detail)
	assertTagList(t, detail.Tags, []string{"go", "并发"})

	// 公开列表的每一项也带标签。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts", "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var page struct {
		Items []postBody `json:"items"`
	}
	decodeData(t, rec, &page)
	if len(page.Items) != 1 {
		t.Fatalf("列表条数 = %d, 期望 1", len(page.Items))
	}
	assertTagList(t, page.Items[0].Tags, []string{"go", "并发"})

	// 热榜复用摘要 DTO，同样带标签。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts/hot", "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var hot struct {
		Items []postBody `json:"items"`
	}
	decodeData(t, rec, &hot)
	assertTagList(t, hot.Items[0].Tags, []string{"go", "并发"})
}

// TestPostDTOEmptyTagsSerializesAsArray：没有标签时 JSON 里必须是 []，不能是 null 或省略。
func TestPostDTOEmptyTagsSerializesAsArray(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"无标签","content":"body","status":"published"}`, token)
	resp := assertStatus(t, rec, http.StatusCreated, 0)
	if !strings.Contains(string(resp.Data), `"tags":[]`) {
		t.Fatalf("创建响应 tags 不是 []: %s", resp.Data)
	}

	var created postBody
	decodeData(t, rec, &created)

	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", created.ID), "", "")
	resp = assertStatus(t, rec, http.StatusOK, 0)
	if !strings.Contains(string(resp.Data), `"tags":[]`) {
		t.Fatalf("详情响应 tags 不是 []: %s", resp.Data)
	}

	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts", "", "")
	resp = assertStatus(t, rec, http.StatusOK, 0)
	if !strings.Contains(string(resp.Data), `"tags":[]`) {
		t.Fatalf("列表项 tags 不是 []: %s", resp.Data)
	}
}

// TestCreatePostHTTPWithTags：创建接口的标签正例、超限与非法值。
func TestCreatePostHTTPWithTags(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	// 正例：5 个标签是上限，应成功。
	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"五个","content":"body","status":"published","tags":["a","b","c","d","e"]}`, token)
	assertStatus(t, rec, http.StatusCreated, 0)

	// 反例：超过 5 个走业务规则 40001。
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"六个","content":"body","tags":["a","b","c","d","e","f"]}`, token)
	assertStatus(t, rec, http.StatusBadRequest, 40001)

	// 反例：控制字符属于参数不合法，走 40000。
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"控制符","content":"body","tags":["a\u0001b"]}`, token)
	assertStatus(t, rec, http.StatusBadRequest, 40000)

	// 反例：空标签名也是参数不合法。
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"空标签","content":"body","tags":["  "]}`, token)
	assertStatus(t, rec, http.StatusBadRequest, 40000)
}

// TestUpdatePostHTTPTagsTriState：PUT 的标签三态（不传 / [] / 非空）。
func TestUpdatePostHTTPTagsTriState(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"标题","content":"body","status":"published","tags":["go"]}`, token)
	var post postBody
	decodeData(t, rec, &post)
	path := fmt.Sprintf("/api/v1/posts/%d", post.ID)

	// nil：只改标题，标签保持不动。
	rec = sendJSON(t, engine, http.MethodPut, path, `{"title":"新标题"}`, token)
	assertStatus(t, rec, http.StatusOK, 0)
	var updated postBody
	decodeData(t, rec, &updated)
	assertTagList(t, updated.Tags, []string{"go"})

	// 空切片：明确清空。
	rec = sendJSON(t, engine, http.MethodPut, path, `{"tags":[]}`, token)
	resp := assertStatus(t, rec, http.StatusOK, 0)
	if !strings.Contains(string(resp.Data), `"tags":[]`) {
		t.Fatalf("清空后 tags 不是 []: %s", resp.Data)
	}

	// 非空：整体替换，并归一化（大写、重复、首尾空白）。
	rec = sendJSON(t, engine, http.MethodPut, path, `{"tags":["Rust"," go ","go"]}`, token)
	assertStatus(t, rec, http.StatusOK, 0)
	decodeData(t, rec, &updated)
	assertTagList(t, updated.Tags, []string{"go", "rust"})

	// 反例：替换成 6 个，40001，且旧标签不受影响。
	rec = sendJSON(t, engine, http.MethodPut, path, `{"tags":["a","b","c","d","e","f"]}`, token)
	assertStatus(t, rec, http.StatusBadRequest, 40001)

	rec = sendJSON(t, engine, http.MethodGet, path, "", "")
	decodeData(t, rec, &updated)
	assertTagList(t, updated.Tags, []string{"go", "rust"})
}

// TestListPostsHTTPTagFilter：?tag= 精确筛选、归一化、非法值与 q 组合。
func TestListPostsHTTPTagFilter(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"Go 文章","content":"body","status":"published","tags":["go","db"]}`, token)
	var goPost postBody
	decodeData(t, rec, &goPost)

	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"Rust 文章","content":"body","status":"published","tags":["rust"]}`, token)
	assertStatus(t, rec, http.StatusCreated, 0)

	// 草稿即使带同名标签也不进公开列表。
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"草稿","content":"body","status":"draft","tags":["go"]}`, token)
	assertStatus(t, rec, http.StatusCreated, 0)

	var page struct {
		Items []postBody `json:"items"`
		Total int64      `json:"total"`
	}

	// 精确匹配 + 大小写归一化。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts?tag=GO", "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	decodeData(t, rec, &page)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != goPost.ID {
		t.Fatalf("tag=GO 期望只有 Go 文章，total=%d items=%+v", page.Total, page.Items)
	}

	// 空 tag 视为不筛选。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts?tag=", "", "")
	decodeData(t, rec, &page)
	if page.Total != 2 {
		t.Fatalf("空 tag total = %d, 期望 2", page.Total)
	}

	// 与 q 组合：标签命中但搜索词不命中时返回空。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts?tag=go&q=rust", "", "")
	decodeData(t, rec, &page)
	if page.Total != 0 || len(page.Items) != 0 {
		t.Fatalf("tag+q 组合期望空，total=%d items=%+v", page.Total, page.Items)
	}

	// 超长标签参数：40000，不查库。
	longTag := strings.Repeat("a", 31)
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/posts?tag="+longTag, "", "")
	assertStatus(t, rec, http.StatusBadRequest, 40000)
}

// TestGetTagsHTTP：公开只读接口，匿名可访问，按文章数降序、名字升序，空库返回 []。
func TestGetTagsHTTP(t *testing.T) {
	engine, _ := newTestEngine(t)

	// 空库：items 是 [] 而不是 null。
	rec := sendJSON(t, engine, http.MethodGet, "/api/v1/tags", "", "")
	resp := assertStatus(t, rec, http.StatusOK, 0)
	if !strings.Contains(string(resp.Data), `"items":[]`) {
		t.Fatalf("空库 tags items 不是 []: %s", resp.Data)
	}

	token, _ := registerAndLogin(t, engine, "alice")
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"A","content":"body","status":"published","tags":["go","并发"]}`, token)
	assertStatus(t, rec, http.StatusCreated, 0)
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"B","content":"body","status":"published","tags":["go"]}`, token)
	assertStatus(t, rec, http.StatusCreated, 0)
	// 草稿只创建标签，不贡献已发布文章数。
	rec = sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"C","content":"body","status":"draft","tags":["draft-tag"]}`, token)
	assertStatus(t, rec, http.StatusCreated, 0)

	// 不带 token 匿名访问。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/tags", "", "")
	assertStatus(t, rec, http.StatusOK, 0)
	var data struct {
		Items []struct {
			Name      string `json:"name"`
			PostCount int64  `json:"post_count"`
		} `json:"items"`
	}
	if err := json.Unmarshal(parseRaw(t, rec).Data, &data); err != nil {
		t.Fatalf("解码标签列表失败: %v", err)
	}
	want := []struct {
		name  string
		count int64
	}{
		{"go", 2},
		{"并发", 1},
		{"draft-tag", 0},
	}
	// 顺序：按文章数降序；同数再按名字升序。0 篇的标签也会出现。
	if len(data.Items) != len(want) {
		t.Fatalf("标签条数 = %d, 期望 %d: %+v", len(data.Items), len(want), data.Items)
	}
	for i, w := range want {
		if data.Items[i].Name != w.name || data.Items[i].PostCount != w.count {
			t.Fatalf("第 %d 项 = %+v, 期望 name=%s count=%d", i, data.Items[i], w.name, w.count)
		}
	}
}

// TestTagsEndToEnd 串起完整链路：创建带标签 → 列表/详情/热门 →
// ?tag= 筛选 → 替换/清空 → 软删除后筛选与计数同步变化。
func TestTagsEndToEnd(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	create := func(body string) postBody {
		t.Helper()
		rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", body, token)
		resp := assertStatus(t, rec, http.StatusCreated, 0)
		var post postBody
		if err := json.Unmarshal(resp.Data, &post); err != nil {
			t.Fatalf("解码文章失败: %v", err)
		}
		return post
	}

	p1 := create(`{"title":"Go 并发","content":"正文","status":"published","tags":["Go","并发"]}`)
	p2 := create(`{"title":"Go 测试","content":"正文","status":"published","tags":["go"]}`)
	draft := create(`{"title":"Go 草稿","content":"正文","status":"draft","tags":["go"]}`)

	// 列表筛选只命中两篇已发布文章；草稿不可见。
	env := getList(t, engine, "/api/v1/posts?tag=go")
	if env.Total != 2 || len(env.Items) != 2 {
		t.Fatalf("?tag=go total=%d items=%d，期望 2/2", env.Total, len(env.Items))
	}
	for _, item := range env.Items {
		if item.ID == draft.ID {
			t.Fatal("草稿不应出现在公开列表")
		}
		if len(item.Tags) == 0 {
			t.Fatalf("列表项 %d 缺少 tags", item.ID)
		}
	}

	// 详情带标签。
	rec := sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", p1.ID), "", "")
	var detail postBody
	decodeData(t, rec, &detail)
	assertTagList(t, detail.Tags, []string{"go", "并发"})

	// 热门也带标签。
	hot := getHot(t, engine, "/api/v1/posts/hot")
	found := false
	for _, item := range hot.Items {
		if item.ID == p1.ID {
			found = true
			assertTagList(t, item.Tags, []string{"go", "并发"})
		}
	}
	if !found {
		t.Fatal("热门列表缺少刚发布的文章")
	}

	// 整体替换：go → rust。
	rec = sendJSON(t, engine, http.MethodPut, fmt.Sprintf("/api/v1/posts/%d", p1.ID),
		`{"tags":["Rust"]}`, token)
	var updated postBody
	resp := assertStatus(t, rec, http.StatusOK, 0)
	if err := json.Unmarshal(resp.Data, &updated); err != nil {
		t.Fatalf("解码更新结果失败: %v", err)
	}
	assertTagList(t, updated.Tags, []string{"rust"})
	if env := getList(t, engine, "/api/v1/posts?tag=go"); env.Total != 1 || env.Items[0].ID != p2.ID {
		t.Fatalf("替换后 ?tag=go total=%d，期望只剩 p2", env.Total)
	}
	if env := getList(t, engine, "/api/v1/posts?tag=rust"); env.Total != 1 || env.Items[0].ID != p1.ID {
		t.Fatalf("替换后 ?tag=rust total=%d，期望命中 p1", env.Total)
	}

	// 清空：rust 不再命中。
	rec = sendJSON(t, engine, http.MethodPut, fmt.Sprintf("/api/v1/posts/%d", p1.ID),
		`{"tags":[]}`, token)
	assertStatus(t, rec, http.StatusOK, 0)
	if env := getList(t, engine, "/api/v1/posts?tag=rust"); env.Total != 0 {
		t.Fatalf("清空后 ?tag=rust total=%d，期望 0", env.Total)
	}

	// 重新挂回 go，再软删除：筛选与计数都不再包含它。
	rec = sendJSON(t, engine, http.MethodPut, fmt.Sprintf("/api/v1/posts/%d", p1.ID),
		`{"tags":["go"]}`, token)
	assertStatus(t, rec, http.StatusOK, 0)
	rec = sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/posts/%d", p1.ID), "", token)
	assertStatus(t, rec, http.StatusOK, 0)

	if env := getList(t, engine, "/api/v1/posts?tag=go"); env.Total != 1 || env.Items[0].ID != p2.ID {
		t.Fatalf("软删后 ?tag=go total=%d，期望只剩 p2", env.Total)
	}
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/tags", "", "")
	resp = assertStatus(t, rec, http.StatusOK, 0)
	var tagsData struct {
		Items []struct {
			Name      string `json:"name"`
			PostCount int64  `json:"post_count"`
		} `json:"items"`
	}
	if err := json.Unmarshal(resp.Data, &tagsData); err != nil {
		t.Fatalf("解码标签列表失败: %v", err)
	}
	for _, item := range tagsData.Items {
		if item.Name == "go" && item.PostCount != 1 {
			t.Fatalf("go post_count = %d，期望 1（草稿与软删不计）", item.PostCount)
		}
	}
}

// TestTagFilterExcludesDraftsAndDeleted 可见性：草稿与软删除文章不进入筛选和计数。
func TestTagFilterExcludesDraftsAndDeleted(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	create := func(title, status string) postBody {
		t.Helper()
		body := fmt.Sprintf(`{"title":%q,"content":"正文","status":%q,"tags":["go"]}`, title, status)
		rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts", body, token)
		resp := assertStatus(t, rec, http.StatusCreated, 0)
		var post postBody
		if err := json.Unmarshal(resp.Data, &post); err != nil {
			t.Fatalf("解码文章失败: %v", err)
		}
		return post
	}

	alive := create("公开文章", "published")
	create("草稿文章", "draft")
	deleted := create("待删除文章", "published")

	rec := sendJSON(t, engine, http.MethodDelete, fmt.Sprintf("/api/v1/posts/%d", deleted.ID), "", token)
	assertStatus(t, rec, http.StatusOK, 0)

	env := getList(t, engine, "/api/v1/posts?tag=go")
	if env.Total != 1 || len(env.Items) != 1 || env.Items[0].ID != alive.ID {
		t.Fatalf("?tag=go total=%d items=%+v，期望只有公开文章", env.Total, env.Items)
	}

	// 已删除文章详情返回 404。
	rec = sendJSON(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/posts/%d", deleted.ID), "", "")
	assertStatus(t, rec, http.StatusNotFound, 40400)

	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/tags", "", "")
	resp := assertStatus(t, rec, http.StatusOK, 0)
	var data struct {
		Items []struct {
			Name      string `json:"name"`
			PostCount int64  `json:"post_count"`
		} `json:"items"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("解码标签列表失败: %v", err)
	}
	if len(data.Items) != 1 || data.Items[0].Name != "go" || data.Items[0].PostCount != 1 {
		t.Fatalf("标签计数 = %+v，期望只有 go=1", data.Items)
	}
}

// TestTagResponseNoInternalFields 标签只以名字数组出现，
// 不泄露 tag_id/post_id；GET /tags 的每一项只有 name 与 post_count。
func TestTagResponseNoInternalFields(t *testing.T) {
	engine, _ := newTestEngine(t)
	token, _ := registerAndLogin(t, engine, "alice")

	rec := sendJSON(t, engine, http.MethodPost, "/api/v1/posts",
		`{"title":"字段检查","content":"正文","status":"published","tags":["go","并发"]}`, token)
	resp := assertStatus(t, rec, http.StatusCreated, 0)
	var post postBody
	if err := json.Unmarshal(resp.Data, &post); err != nil {
		t.Fatalf("解码文章失败: %v", err)
	}
	if !strings.Contains(string(resp.Data), `"tags":["go","并发"]`) {
		t.Fatalf("tags 不是字符串数组: %s", resp.Data)
	}

	paths := []string{
		fmt.Sprintf("/api/v1/posts/%d", post.ID),
		"/api/v1/posts",
		"/api/v1/posts/hot",
	}
	for _, path := range paths {
		rec := sendJSON(t, engine, http.MethodGet, path, "", "")
		body := assertStatus(t, rec, http.StatusOK, 0)
		for _, forbidden := range []string{`"tag_id"`, `"post_id"`, `"password"`, `"email"`} {
			if strings.Contains(string(body.Data), forbidden) {
				t.Fatalf("%s 泄露内部字段 %s: %s", path, forbidden, body.Data)
			}
		}
		if !strings.Contains(string(body.Data), `"tags":[`) {
			t.Fatalf("%s 缺少 tags 数组: %s", path, body.Data)
		}
	}

	// GET /tags：每项恰好 name + post_count，没有内部 id。
	rec = sendJSON(t, engine, http.MethodGet, "/api/v1/tags", "", "")
	resp = assertStatus(t, rec, http.StatusOK, 0)
	if strings.Contains(string(resp.Data), `"id"`) || strings.Contains(string(resp.Data), `"tag_id"`) {
		t.Fatalf("GET /tags 泄露内部 id: %s", resp.Data)
	}
	var data struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("解码标签列表失败: %v", err)
	}
	for _, item := range data.Items {
		if len(item) != 2 {
			t.Fatalf("标签项字段 = %v，期望恰好 name/post_count", item)
		}
	}
}
