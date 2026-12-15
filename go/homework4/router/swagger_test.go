package router_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"

	_ "blog/docs/swagger"
	"blog/handlers"
	"blog/router"

	"github.com/gin-gonic/gin"
	"github.com/swaggo/swag"
)

// realHandlers 用真实的 handler 构造函数组装路由，只用于读取 Gin 实际注册的路由表；
// 不发起业务请求，service 传 nil 不会在注册阶段被解引用。
func realHandlers() router.Handlers {
	return router.Handlers{
		Auth:    handlers.NewAuthHandler(nil),
		Post:    handlers.NewPostHandler(nil),
		Comment: handlers.NewCommentHandler(nil),
		Upload:  handlers.NewUploadHandler(nil),
		Health:  handlers.NewHealthHandler(nil),
		User:    handlers.NewUserHandler(nil, nil),
		Tag:     handlers.NewTagHandler(nil),
		Like:    handlers.NewLikeHandler(nil),
	}
}

var ginParamPattern = regexp.MustCompile(`:([A-Za-z0-9_]+)`)

// normalizeRoutePath 把 Gin 的 :id 写法转成 OpenAPI 的 {id} 写法。
func normalizeRoutePath(path string) string {
	return ginParamPattern.ReplaceAllString(path, "{$1}")
}

// registeredRouteSet 返回 Gin 实际注册的 "METHOD path" 集合。
func registeredRouteSet(engine *gin.Engine) map[string]struct{} {
	set := make(map[string]struct{}, len(engine.Routes()))
	for _, r := range engine.Routes() {
		set[r.Method+" "+normalizeRoutePath(r.Path)] = struct{}{}
	}
	return set
}

// TestSwaggerDocCoversRegisteredRoutes 验证生成的文档与 Gin 实际注册路由一致：
// 不遗漏公开、用户、管理端、上传与健康检查接口，也不多出不存在的路径。
func TestSwaggerDocCoversRegisteredRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := router.New(realHandlers(), nil, "test-secret")
	registered := registeredRouteSet(engine)

	raw, err := swag.ReadDoc()
	if err != nil {
		t.Fatalf("读取生成的 Swagger 文档失败: %v", err)
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("Swagger 文档不是合法 JSON: %v", err)
	}

	methods := map[string]struct{}{
		"get": {}, "post": {}, "put": {}, "patch": {}, "delete": {}, "options": {}, "head": {},
	}
	documented := make(map[string]struct{})
	for path, ops := range doc.Paths {
		for method := range ops {
			if _, ok := methods[strings.ToLower(method)]; !ok {
				continue
			}
			documented[strings.ToUpper(method)+" "+path] = struct{}{}
		}
	}

	var missing, extra []string
	for route := range registered {
		if _, ok := documented[route]; !ok {
			missing = append(missing, route)
		}
	}
	for route := range documented {
		if _, ok := registered[route]; !ok {
			extra = append(extra, route)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("文档与注册路由不一致\n路由有但文档缺: %v\n文档有但路由没注册: %v", missing, extra)
	}
}

// TestSwaggerDocOperationsComplete 防止「路由补了、注解漏项」：
// 每个操作必须有摘要、分组、成功响应，路径参数必须声明；admin 路径必须带 Bearer 声明。
func TestSwaggerDocOperationsComplete(t *testing.T) {
	raw, err := swag.ReadDoc()
	if err != nil {
		t.Fatalf("读取生成的 Swagger 文档失败: %v", err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Summary    string                     `json:"summary"`
			Tags       []string                   `json:"tags"`
			Security   any                        `json:"security"`
			Responses  map[string]json.RawMessage `json:"responses"`
			Parameters []struct {
				Name     string `json:"name"`
				In       string `json:"in"`
				Required bool   `json:"required"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("Swagger 文档不是合法 JSON: %v", err)
	}

	methods := map[string]struct{}{
		"get": {}, "post": {}, "put": {}, "patch": {}, "delete": {}, "options": {}, "head": {},
	}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			if _, ok := methods[strings.ToLower(method)]; !ok {
				continue
			}
			name := strings.ToUpper(method) + " " + path
			if strings.TrimSpace(op.Summary) == "" {
				t.Errorf("%s 缺少 @Summary", name)
			}
			if len(op.Tags) == 0 {
				t.Errorf("%s 缺少 @Tags", name)
			}
			hasSuccess := false
			for code := range op.Responses {
				if strings.HasPrefix(code, "2") || strings.HasPrefix(code, "3") {
					hasSuccess = true
					break
				}
			}
			if !hasSuccess {
				t.Errorf("%s 缺少 2xx/3xx 成功响应注解", name)
			}
			documented := make(map[string]bool, len(op.Parameters))
			for _, p := range op.Parameters {
				if p.In == "path" {
					documented[p.Name] = true
					if !p.Required {
						t.Errorf("%s 的路径参数 %q 未标记 required", name, p.Name)
					}
				}
			}
			for _, p := range ginParamPattern.FindAllStringSubmatch(path, -1) {
				if !documented[p[1]] {
					t.Errorf("%s 的路径参数 %q 未在 parameters 中声明", name, p[1])
				}
			}
			if strings.HasPrefix(path, "/api/v1/admin/") && op.Security == nil {
				t.Errorf("%s 是管理端接口，缺少 @Security Bearer", name)
			}
		}
	}
}

// TestSwaggerDocNoSensitiveExamples 验证生成文档里的示例值与响应字段不含真实密钥、
// JWT 形态 token、验证 token 或个人数据；邮箱示例只允许 example.com 占位域名。
func TestSwaggerDocNoSensitiveExamples(t *testing.T) {
	raw, err := swag.ReadDoc()
	if err != nil {
		t.Fatalf("读取生成的 Swagger 文档失败: %v", err)
	}
	if strings.Contains(raw, "eyJ") {
		t.Fatal("Swagger 文档中出现疑似真实 JWT（eyJ 前缀）")
	}
	for _, secret := range []string{"dev-secret-change-me", "change-me-at-least-32", "test-secret"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("Swagger 文档中出现仓库密钥片段 %q", secret)
		}
	}

	var doc any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("Swagger 文档不是合法 JSON: %v", err)
	}
	emailPattern := regexp.MustCompile(`[A-Za-z0-9._%+\-]+@([A-Za-z0-9.\-]+\.[A-Za-z]{2,})`)
	checkExamples(t, doc, "", emailPattern)

	defs, _ := doc.(map[string]any)["definitions"].(map[string]any)
	for name, def := range defs {
		obj, _ := def.(map[string]any)
		props, _ := obj["properties"].(map[string]any)
		if !strings.Contains(strings.ToLower(name), "response") && name != "handlers.loginResponse" {
			continue
		}
		for _, forbidden := range []string{"password", "password_hash", "token_version"} {
			if _, ok := props[forbidden]; ok {
				t.Fatalf("响应模型 %s 暴露了敏感字段 %q", name, forbidden)
			}
		}
	}
}

// checkExamples 递归检查文档中所有 example/default 值。
func checkExamples(t *testing.T, v any, path string, emailPattern *regexp.Regexp) {
	t.Helper()
	switch node := v.(type) {
	case map[string]any:
		for k, child := range node {
			if k == "example" || k == "default" {
				if s, ok := child.(string); ok {
					for _, m := range emailPattern.FindAllStringSubmatch(s, -1) {
						if domain := strings.ToLower(m[1]); !strings.HasSuffix(domain, "example.com") {
							t.Fatalf("示例 %s=%q 使用了非占位邮箱域名 %q", path+"/"+k, s, domain)
						}
					}
				}
			}
			checkExamples(t, child, path+"/"+k, emailPattern)
		}
	case []any:
		for _, child := range node {
			checkExamples(t, child, path+"[]", emailPattern)
		}
	}
}

// TestRouterSwaggerEnabledServesUIAndDoc 验证开启后 UI 页面与 doc.json 都可访问且内容合法。
func TestRouterSwaggerEnabledServesUIAndDoc(t *testing.T) {
	engine := newTestEngineWithOpts(t, router.WithSwagger(true))

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/swagger/index.html", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /swagger/index.html 状态码 = %d，想要 200", rec.Code)
	}
	if !strings.Contains(strings.ToLower(rec.Header().Get("Content-Type")), "text/html") {
		t.Fatalf("index.html Content-Type = %q，想要 text/html", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "swagger") {
		t.Fatal("index.html 内容不是 Swagger UI 页面")
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/swagger/doc.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /swagger/doc.json 状态码 = %d，想要 200", rec.Code)
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("doc.json 不是合法 JSON: %v", err)
	}
	for _, path := range []string{"/api/v1/register", "/api/v1/posts", "/api/v1/admin/comments/pending", "/api/v1/uploads/presign", "/healthz"} {
		if _, ok := doc.Paths[path]; !ok {
			t.Fatalf("doc.json 缺少路径 %q", path)
		}
	}
}

// TestRouterSwaggerDisabledReturns404 验证默认关闭与显式关闭时文档路由不存在，返回统一 404 JSON。
func TestRouterSwaggerDisabledReturns404(t *testing.T) {
	engines := map[string]*gin.Engine{
		"默认未传选项": newTestEngine(t),
		"显式关闭":   newTestEngineWithOpts(t, router.WithSwagger(false)),
	}
	for name, engine := range engines {
		t.Run(name, func(t *testing.T) {
			for _, path := range []string{"/swagger/index.html", "/swagger/doc.json"} {
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
				if rec.Code != http.StatusNotFound {
					t.Fatalf("GET %s 状态码 = %d，想要 404", path, rec.Code)
				}
				body := decodeBody(t, rec)
				if body["code"] != float64(40400) {
					t.Fatalf("GET %s 业务码 = %v，想要 40400", path, body["code"])
				}
			}
		})
	}
}
