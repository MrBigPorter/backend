package requestid

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestSetGinThenFromGin 验证同一个 gin.Context 写入后能原样读回。
func TestSetGinThenFromGin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	SetGin(c, "req-123")
	if got := FromGin(c); got != "req-123" {
		t.Fatalf("FromGin() = %q, 期望 %q", got, "req-123")
	}
}

// TestFromGinWithoutMiddleware 验证中间件未写入时返回空字符串，而不是 panic。
func TestFromGinWithoutMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	if got := FromGin(c); got != "" {
		t.Fatalf("FromGin() = %q, 期望空字符串", got)
	}
}

// TestSetGinOverwrites 验证重复写入以最后一次为准。
func TestSetGinOverwrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	SetGin(c, "first")
	SetGin(c, "second")
	if got := FromGin(c); got != "second" {
		t.Fatalf("FromGin() = %q, 期望 %q", got, "second")
	}
}
