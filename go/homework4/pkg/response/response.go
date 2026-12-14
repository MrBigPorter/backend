// Package response 统一所有接口的 JSON 返回格式：
// {"code":0,"message":"ok","data":...} 或 {"code":40000,"message":"...","request_id":"..."}
package response

import (
	"blog/pkg/requestid"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

// response 是统一响应体，handler 不直接构造，统一走本包的函数。
type response struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	Data      any    `json:"data,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// Response 是统一响应信封的文档视图，仅用于生成 Swagger 文档；
// 实际响应由包内的 write 函数构造，业务代码不直接引用该类型。
type Response struct {
	Code      int    `json:"code" example:"0"`
	Message   string `json:"message" example:"ok"`
	Data      any    `json:"data,omitempty"`
	RequestID string `json:"request_id,omitempty" example:"trace-123"`
}

// write 是包内唯一的 JSON 输出入口，负责状态码、业务码和响应体的拼装。
func write(c *gin.Context, httpStatus int, code int, msg string, data any) {
	//c.Writer.Written() 返回 true = 状态码已经发给客户端了
	if c.Writer.Written() {
		return
	}
	c.JSON(httpStatus, response{
		Code:      code,
		Message:   msg,
		Data:      data,
		RequestID: requestid.FromGin(c),
	})
}

// BadRequest 返回 400，用于参数缺失、格式错误、JSON 解析失败。
func BadRequest(c *gin.Context, msg string) {
	write(c, 400, 40000, msg, nil)
}

// Unauthorized 返回 401，用于未登录、token 无效或密码错误。
func Unauthorized(c *gin.Context, msg string) {
	write(c, 401, 40100, msg, nil)
}

// Forbidden 返回 403，用于已登录但无权限，例如非作者修改文章。
func Forbidden(c *gin.Context, msg string) {
	write(c, 403, 40300, msg, nil)
}

// NotFound 返回 404，用于文章、用户等资源不存在。
func NotFound(c *gin.Context, msg string) {
	write(c, 404, 40400, msg, nil)
}

// MethodNotAllowed 返回 405，用于路径存在但 HTTP 方法不支持。
func MethodNotAllowed(c *gin.Context, msg string) {
	write(c, 405, 40500, msg, nil)
}

// Conflict 返回 409，用于用户名、邮箱等唯一约束冲突。
func Conflict(c *gin.Context, msg string) {
	write(c, 409, 40900, msg, nil)
}

// Internal 返回 500，用于数据库错误等未知错误；内部细节只记日志，不返回给客户端。
func Internal(c *gin.Context, msg string) {
	write(c, 500, 50000, msg, nil)
}

// Ok 返回 200，用于查询、更新、删除等成功操作。
func Ok(c *gin.Context, data any) {
	write(c, 200, 0, "ok", data)
}

// Created 返回 201，用于注册、创建资源等成功操作。
func Created(c *gin.Context, data any) {
	write(c, 201, 0, "ok", data)
}

// Unavailable 返回 503，用于依赖（数据库等）暂时不可用，客户端可重试。
func Unavailable(c *gin.Context, msg string) {
	write(c, 503, 50301, msg, nil)
}

// BusinessBadRequest 参数解析通过，但业务取值非法（400/40001）。
func BusinessBadRequest(c *gin.Context, msg string) {
	write(c, http.StatusBadRequest, 40001, msg, nil)
}

// PayloadTooLarge 返回 413，用于目标文件超过业务上限（不是请求体超限）。
func PayloadTooLarge(c *gin.Context, msg string) {
	write(c, http.StatusRequestEntityTooLarge, 41300, msg, nil)
}

// UnsupportedMediaType 返回 415，用于类型不在白名单或与实际内容不符。
func UnsupportedMediaType(c *gin.Context, msg string) {
	write(c, http.StatusUnsupportedMediaType, 41500, msg, nil)
}

func EmailNotVerified(c *gin.Context, msg string) {
	write(c, http.StatusForbidden, 40301, msg, nil)
}

// Timeout 返回 504，用于请求超过 deadline 且响应尚未写出。
func Timeout(c *gin.Context, msg string) {
	write(c, http.StatusGatewayTimeout, 50400, msg, nil)
}

// TooManyRequests 返回 429，用于限流；retryAfter 是建议客户端等待的秒数。
func TooManyRequests(c *gin.Context, msg string, retryAfter int) {
	if retryAfter < 1 {
		retryAfter = 1
	}
	c.Header("Retry-After", strconv.Itoa(retryAfter))
	write(c, http.StatusTooManyRequests, 42900, msg, nil)
}
