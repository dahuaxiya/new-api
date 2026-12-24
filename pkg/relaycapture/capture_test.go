package relaycapture

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCaptureHTTP scopes by authenticated key, preserves the exchange, and redacts nested credentials before disk writes.
func TestCaptureHTTP(t *testing.T) {
	old := Default
	Default = NewStore(t.TempDir())
	defer func() { Default = old }()
	store := Default
	require.NoError(t, store.Configure(Policy{Failures: true, FailureKey: 1, Session: "session-a", SessionKey: 1}))
	key := 1
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("token_id", key)
		c.Set("retail_request", true)
		c.Set(common.RequestIdKey, "req")
		c.Next()
	}, HTTP)
	engine.POST("/v1/responses", func(c *gin.Context) {
		b, err := c.GetRawData()
		require.NoError(t, err)
		require.Contains(t, string(b), "privatevalue")
		c.Set(common.UsageSessionKey, "session-a")
		c.JSON(400, gin.H{"error": "invalid_value", "authorization": "privatevalue"})
	})
	body := `{"input":[{"action":{"password":"privatevalue"}}],"prompt_cache_key":"session-a"}`
	for _, k := range []int{2, 1} {
		key = k
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(body))
		engine.ServeHTTP(w, r)
		require.Equal(t, 400, w.Code)
		require.Contains(t, w.Body.String(), "privatevalue")
	}
	for _, g := range []string{"failures", "sessions"} {
		r, err := store.Records(g, "")
		require.NoError(t, err)
		rows := r.([]Meta)
		require.Len(t, rows, 1)
		require.Equal(t, 1, rows[0].Key)
		b, err := store.Records(g, rows[0].ID)
		require.NoError(t, err)
		sample := string(b.(common.RawMessage))
		require.Contains(t, sample, "invalid_value")
		require.Contains(t, sample, "redacted")
		require.NotContains(t, sample, "privatevalue")
	}
}

// TestSessionOnlyHTTP checks exact matching across key rotations and verifies unrelated requests remain readable and unobserved.
func TestSessionOnlyHTTP(t *testing.T) {
	previous := Default
	Default = NewStore(t.TempDir())
	t.Cleanup(func() { Default = previous })
	require.NoError(t, Default.Configure(Policy{Session: "target"}))
	for _, tc := range []struct {
		id   string
		key  int
		want bool
	}{{"target", 1, true}, {"target", 2, true}, {"target-other", 2, false}, {"", 1, false}, {"target", 0, false}} {
		body := fmt.Sprintf(`{"prompt_cache_key":%q,"input":"hello"}`, tc.id)
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set("retail_request", true)
			c.Set("token_id", tc.key)
			defer common.CleanupBodyStorage(c)
			c.Next()
		}, HTTP)
		router.POST("/v1/responses", func(c *gin.Context) {
			require.Equal(t, tc.want, Current(c) != nil)
			raw, err := c.GetRawData()
			require.NoError(t, err)
			require.Equal(t, body, string(raw))
			c.JSON(200, gin.H{"output": "ok"})
		})
		req := httptest.NewRequest("POST", "/v1/responses", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(httptest.NewRecorder(), req)
	}
	records, err := Default.Records("sessions", "")
	require.NoError(t, err)
	rows := records.([]Meta)
	require.Len(t, rows, 2)
	require.ElementsMatch(t, []int{1, 2}, []int{rows[0].Key, rows[1].Key})
}

// TestRingExpiry checks the hundred-entry boundary, time expiry and traversal rejection on detail requests.
func TestRingExpiry(t *testing.T) {
	s := NewStore(t.TempDir())
	now := time.Now()
	for i := 0; i < 101; i++ {
		stamp := now.Add(time.Duration(i) * time.Millisecond)
		m := Meta{ID: fmt.Sprintf("%019d-row.jsonl", stamp.UnixNano()), Time: stamp}
		require.NoError(t, s.save("failures", m, bytes.NewReader([]byte(`{}`))))
	}
	expired := fmt.Sprintf("%019d-old.jsonl", now.Add(-8*24*time.Hour).UnixNano())
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, "failures", expired), nil, 0600))
	rows, err := s.Records("failures", "")
	require.NoError(t, err)
	require.Len(t, rows, 100)
	require.NoFileExists(t, filepath.Join(s.dir, "failures", expired))
	_, err = s.Records("failures", "../policies")
	require.Error(t, err)
	_, err = s.Records("../", "x")
	require.Error(t, err)
}

// TestLongSession retains a multi-megabyte conversation tail and redacts credentials across the spill boundary.
func TestLongSession(t *testing.T) {
	s := NewStore(t.TempDir())
	require.NoError(t, s.Configure(Policy{Session: "a", SessionKey: 7}))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set("token_id", 7)
	tr := s.Begin(c)
	tr.Input([]byte(`{"input":[`))
	for range 35000 {
		tr.Input([]byte(`"abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz",`))
	}
	tr.Input([]byte(`{"api_key":"secretend","content":"last-message"}]}`))
	tr.Frame([]byte(`{"type":"response.completed"}`))
	tr.Finish("a", 200)
	r, err := s.Records("sessions", "")
	require.NoError(t, err)
	rows := r.([]Meta)
	require.Len(t, rows, 1)
	data, err := s.OpenDetail("sessions", rows[0].ID)
	require.NoError(t, err)
	defer data.Close()
	var sample Sample
	require.NoError(t, common.DecodeJson(data, &sample))
	require.Contains(t, sample.Input, "last-message")
	require.NotContains(t, sample.Input, "secretend")
	require.Contains(t, sample.Output, "response.completed")
}

// TestMalformedLargeRequestKeepsFailure verifies rollback of a half-written JSON field while preserving the actual error.
func TestMalformedLargeRequestKeepsFailure(t *testing.T) {
	tr := Trace{}
	defer tr.input.close()
	tr.Input([]byte(`{"input":"`))
	tr.Input(bytes.Repeat([]byte("x"), maxBody))
	tr.Input([]byte(`"`))
	tr.output.Write([]byte(`{"error":"invalid JSON"}`))
	f, err := os.CreateTemp(t.TempDir(), "sample")
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, tr.writeSample(f))
	_, err = f.Seek(0, 0)
	require.NoError(t, err)
	var sample Sample
	require.NoError(t, common.DecodeJson(f, &sample))
	require.Equal(t, "[unreadable or incomplete body omitted]", sample.Input)
	require.Contains(t, sample.Output, "invalid JSON")
}

// TestDetailPreview 验证长对话中的图片独立提取、错误响应保留和原始下载不变。
func TestDetailPreview(t *testing.T) {
	store := NewStore(t.TempDir())
	now := time.Now()
	meta := Meta{Time: now, ID: fmt.Sprintf("%019d-preview.jsonl", now.UnixNano())}
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{42}, 128<<10)...)
	raw := base64.StdEncoding.EncodeToString(png)
	// 折行的 Base64 在外层 JSON 内二次转义，预览和单图下载都不能在换行处截断。
	wrapped := raw[:76] + `\r\n` + raw[76:65536] + `\n` + raw[65536:]
	sample := Sample{Input: `{"a":"data:image/png;base64,` + raw + `","b":"` + strings.Repeat("中文", 12000) + `","data":"` + wrapped + `"}`, Output: "data: {\"msg\":\"failed\"}\n", UpOutput: `{"data":"data:image/svg+xml;base64,PHN2Zy8+"}`, UpStatus: 502}
	body, err := common.Marshal(sample)
	require.NoError(t, err)
	require.NoError(t, store.save("failures", meta, bytes.NewReader(body)))
	detail, err := store.OpenDetail("failures", meta.ID)
	require.NoError(t, err)
	defer detail.Close()
	preview, err := detail.Preview(t.Context())
	require.NoError(t, err)
	// SVG 不可在详情中展示，不能给管理员一个点击后必定 404 的按钮。
	require.Len(t, preview.Images, 2)
	assert.NotContains(t, preview.UpOutput, "base64")
	assert.Equal(t, int64(len(png)), preview.Images[0].Bytes)
	assert.Equal(t, int64(len(png)), preview.Images[1].Bytes)
	assert.True(t, preview.Truncated)
	assert.Contains(t, preview.Input, `"a":"[image 1]"`)
	assert.NotContains(t, preview.Input, "base64")
	assert.LessOrEqual(t, len(preview.Input), 16<<10)
	assert.Equal(t, sample.Output, preview.Output)
	assert.Equal(t, 502, preview.UpStatus)
	r, mime, err := detail.Image(t.Context(), 2)
	require.NoError(t, err)
	assert.Equal(t, "image/png", mime)
	image, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, png, image)
	for _, index := range []int{0, 3, 4} {
		_, _, err = detail.Image(t.Context(), index)
		assert.Error(t, err)
	}
	full, err := io.ReadAll(detail)
	require.NoError(t, err)
	assert.Equal(t, body, full)
}
