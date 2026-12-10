package handlers

import (
	"strconv"

	"blog/models"
	"blog/pkg/response"

	"github.com/gin-gonic/gin"
)

// pathID 解析路径参数 :id，非法时直接写 400 并返回 false。
//
// 覆盖三类坏输入：
//   - 非数字（abc）和超出 int 范围的超大数：strconv.Atoi 返回 err
//   - 0 与负数：id <= 0
//
// 调用方必须在访问 service / 数据库之前使用它。
func pathID(c *gin.Context) (uint, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "参数不合法")
		return 0, false
	}
	return uint(id), true
}

// currentUserID 取 RequireAuth 中间件写入 gin.Context 的用户 id。
// 取不到时写 401 并返回 false。
//
// 受保护路由理论上一定能取到，这里保留检查是防御性的：
// 万一中间件漏挂，也不会拿 user 0 去查库。
func currentUserID(c *gin.Context) (uint, bool) {
	userID := c.GetUint("user_id")
	if userID == 0 {
		response.Unauthorized(c, "登录已失效，请重新登录")
		return 0, false
	}
	return userID, true
}

// currentIsAdmin 读取 RequireAuth 写入上下文的角色；取不到或不是 admin 一律 false。
// 角色来自数据库而不是 JWT，改库升降权后下一次请求立即生效。
func currentIsAdmin(c *gin.Context) bool {
	return c.GetString("role") == models.RoleAdmin
}
