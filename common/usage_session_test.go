package common

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestCaptureUsageSessionClearsPrevious 验证缺失或非法标识不会继承旧值，也不会截断成另一会话。
func TestCaptureUsageSessionClearsPrevious(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for _, body := range []string{`{}`, `{"prompt_cache_key":7}`, `{"prompt_cache_key":"x\n"}`, `{"prompt_cache_key":"` + strings.Repeat("x", 129) + `"}`} {
		CaptureUsageSession(c, gjson.Parse(`"thread-abc"`))
		require.Equal(t, "thread-abc", c.GetString(UsageSessionKey))
		CaptureUsageSession(c, gjson.Get(body, "prompt_cache_key"))
		require.Empty(t, c.GetString(UsageSessionKey))
	}
}
