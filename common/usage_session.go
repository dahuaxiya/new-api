package common

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// CaptureUsageSession 记录本轮 Responses 顶层的缓存键，不修改转发数据。
// 仅接受可完整入库的标识；不截断或修剪，以免把不同会话合在一起。
func CaptureUsageSession(c *gin.Context, value gjson.Result) {
	id := value.Str
	if value.Type == gjson.String && len(id) > 0 && len(id) <= 128 &&
		utf8.ValidString(id) && strings.IndexFunc(id, unicode.IsControl) < 0 && strings.TrimSpace(id) == id {
		c.Set(UsageSessionKey, id)
		return
	}
	// 当前轮次没有可记录的标识时，不能沿用之前捕获的值。
	c.Set(UsageSessionKey, "")
}
