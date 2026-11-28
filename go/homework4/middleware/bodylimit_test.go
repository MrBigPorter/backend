package middleware_test

import (
	"blog/middleware"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestBodyLimit 验证请求体上限：
// 正常请求放行；超过 1MB 返回 400；超限后的正常请求不受影响。
func TestBodyLimit(t *testing.T) {
	// 测试模式减少 Gin 日志输出，不影响中间件行为。
	gin.SetMode(gin.TestMode)

	// 独立 engine：只挂 BodyLimit 和一个测试路由，不依赖数据库。
	engine := gin.New()
	engine.Use(middleware.BodyLimit(1 << 20))

	// 测试路由必须读 body，否则 MaxBytesReader 不会触发
	//注册一个测试用的 HTTP 路由（接口）
	engine.POST("/test", func(ctx *gin.Context) {
		var body map[string]any
		if err := ctx.ShouldBindJSON(&body); err != nil {
			ctx.Status(http.StatusBadRequest)
			return
		}
		ctx.Status(http.StatusOK)
	})

	// 表驱动：三个用例顺序执行，第三个用来验证超限后能恢复。
	cases := []struct {
		name string
		body string
		want int
	}{
		{
			name: "正常大小",
			body: `{"name":"porter"}`,
			want: http.StatusOK,
		},
		{
			name: "超过1MB",
			// 2MB 的字段值，确保读取时超过 1MB 上限。
			body: `{"pad":"` + strings.Repeat("a", 2<<20) + `"}`,
			want: http.StatusBadRequest,
		},
		{
			name: "超限后恢复",
			body: `{"name":"porter"}`,
			want: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// httptest 在进程内构造请求，不监听端口。
			req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()

			// 走完整的中间件链 → 测试 handler。
			engine.ServeHTTP(w, req)

			// 失败时打印实际响应体，方便定位是中间件还是绑定问题。
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, tc.want, w.Body.String())
			}
		})
	}

}
