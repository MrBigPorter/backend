package middleware

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"

	"blog/pkg/requestid"

	"github.com/gin-gonic/gin"
)

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// 生产requestid中间件
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		//先从Header里取,如果没有再生成
		values := c.Request.Header.Values(requestid.HeaderName)
		var requestID string

		if len(values) == 1 && requestIDPattern.MatchString(values[0]) {
			requestID = values[0]
		} else {
			// 生成16字节随机数
			randomBytes := make([]byte, 16)
			// 生成随机数
			_, err := rand.Read(randomBytes)
			if err != nil {
				c.AbortWithStatus(500)
				return
			}
			//转成Hex字符串,32位
			requestID = hex.EncodeToString(randomBytes)

		}
		//写入上下文
		requestid.SetGin(c, requestID)
		//写入Header
		c.Header(requestid.HeaderName, requestID)
		c.Next()
	}
}
