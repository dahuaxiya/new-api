package middleware

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const RouteTagKey = "route_tag"

func RouteTag(tag string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(RouteTagKey, tag)
		c.Next()
	}
}

// SetUpLogger 记录访问路径，不修改处理器收到的请求，也不把查询凭据写回日志。
func SetUpLogger(server *gin.Engine) {
	server.Use(redactTaskArtifactAccessQuery())
	server.Use(gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		var requestID string
		if param.Keys != nil {
			requestID, _ = param.Keys[common.RequestIdKey].(string)
		}
		tag, _ := param.Keys[RouteTagKey].(string)
		if tag == "" {
			tag = "web"
		}
		requestURL := param.Request.URL
		path := requestURL.EscapedPath()
		// 登录回调的 code、state 和未来扩展参数都不能记录。其他路由从处理后的查询
		// 重建日志路径；Gin 的 param.Path 仍可能带着处理器已经取走的原始密钥。
		if requestURL.Path != "/sso" && !strings.HasPrefix(requestURL.Path, "/api/oauth/") && !strings.HasPrefix(requestURL.Path, "/oauth/") && requestURL.RawQuery != "" {
			if query := requestURL.Query().Encode(); query != "" {
				path += relaycommon.SanitizeURLForLog("?" + query)
			}
		}
		return fmt.Sprintf("[GIN] %s | %s | %s | %3d | %13v | %15s | %7s %s\n",
			param.TimeStamp.Format("2006/01/02 - 15:04:05"),
			tag,
			requestID,
			param.StatusCode,
			param.Latency,
			param.ClientIP,
			param.Method,
			path,
		)
	}))
}
