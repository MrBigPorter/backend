package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"blog/models"
	"blog/pkg/token"

	"github.com/gin-gonic/gin"
)

// BenchmarkRequireAuth 量完整鉴权链路：解析 Bearer → 验签 → 查版本 → 注入上下文。
// 用 RunParallel 模拟并发请求，ns/op 可以粗略看成并发下的单请求附加耗时。
func BenchmarkRequireAuth(b *testing.B) {
	conn := newTestDB(b)
	user := createUser(b, conn, "porter", 1)

	raw, _, err := token.Sign(testSecret, user.ID, user.TokenVersion, user.Username)
	if err != nil {
		b.Fatalf("签发 token 失败: %v", err)
	}
	engine := protectedEngine(conn, testSecret)

	b.ReportAllocs()
	b.ResetTimer()

	var failed int64
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodGet, "/me", nil)
			req.Header.Set("Authorization", "Bearer "+raw)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				atomic.AddInt64(&failed, 1)
			}
		}
	})

	if failed > 0 {
		b.Fatalf("%d 次请求未通过鉴权", failed)
	}
}

// BenchmarkNoAuth 是基线：同样的 handler 和路由，不挂中间件。
func BenchmarkNoAuth(b *testing.B) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/me", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"user_id": c.GetUint("user_id")})
	})

	b.ReportAllocs()
	b.ResetTimer()

	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodGet, "/me", nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
		}
	})
}

// BenchmarkVersionQuery 只测中间件里那次主键查询，用来拆分数据库占比。
func BenchmarkVersionQuery(b *testing.B) {
	conn := newTestDB(b)
	user := createUser(b, conn, "porter", 1)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var u models.User
		if err := conn.Select("token_version").First(&u, user.ID).Error; err != nil {
			b.Fatalf("查询失败: %v", err)
		}
	}
}
