package middleware

import (
	"blog/models"
	"blog/pkg/logger"
	"blog/pkg/response"
	"blog/pkg/token"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// RequireAuth 返回鉴权中间件：校验 Bearer token 和用户当前的 token_version。
// 通过后把 user_id、username 写入上下文，供后续 handler 使用。
// 失败统一 401「登录已失效，请重新登录」；数据库故障返回 503，不当作未登录。
func RequireAuth(db *gorm.DB, secret string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		// 1. 取 Authorization，要求 "Bearer <token>"；缺头或格式不对都算无效。
		raw, ok := strings.CutPrefix(ctx.GetHeader("Authorization"), "Bearer ")
		if !ok || raw == "" {
			response.Unauthorized(ctx, "登录已失效，请重新登录")
			ctx.Abort()
			return
		}

		// 2. 验签、查过期/issuer/alg。具体哪一项失败不回给客户端，避免泄露细节。
		claims, err := token.Parse(secret, raw)
		if err != nil {
			response.Unauthorized(ctx, "登录已失效，请重新登录")
			ctx.Abort()
			return
		}

		// 3. 鉴权只需要比对版本，不需要整行用户数据。
		var user models.User
		// WithContext 把请求 context 挂到这次查询上：超时/断连能取消 SQL，日志也能带上 request_id。
		err = db.WithContext(ctx.Request.Context()).Select("token_version", "role").First(&user, claims.UserID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 用户已被删除，这个 token 也随之失效。
			response.Unauthorized(ctx, "登录已失效，请重新登录")
			ctx.Abort()
			return
		} else if err != nil {
			// 数据库不可用：返回 503，不能伪装成 401，否则客户端会误清登录态。
			logger.FromContext(ctx.Request.Context()).Error("auth middleware failed", "err", err)
			response.Unavailable(ctx, "服务暂时不可用，请稍后重试")
			ctx.Abort()
			return
		}

		// 4. 版本不一致说明用户后来重新登录过，这个 token 已被挤掉。
		if claims.Version != user.TokenVersion {
			response.Unauthorized(ctx, "登录已失效，请重新登录")
			ctx.Abort()
			return
		}

		// 5. 放行：身份交给后面的 handler；username 直接取自已验签的 claims，不用再查库。
		ctx.Set("user_id", claims.UserID)
		ctx.Set("username", claims.Username)
		ctx.Set("role", user.Role)
		ctx.Next()
	}
}

// RequireAdmin 要求 RequireAuth 已经放行，并且当前用户是管理员。
func RequireAdmin() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		role, _ := ctx.Get("role")
		if role != models.RoleAdmin {
			response.Forbidden(ctx, "需要管理员权限")
			ctx.Abort()
			return
		}
		ctx.Next()
	}
}
