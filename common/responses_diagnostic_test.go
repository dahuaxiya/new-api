package common

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestResponsesDiagnosticScope 验证相同缓存键的其他账号、非目标域和相邻接口都不能触发诊断。
func TestResponsesDiagnosticScope(t *testing.T) {
	const host = "supplier.test"
	req := httptest.NewRequest("POST", "https://supplier.test/v1/responses", nil)
	require.True(t, matchesDiagnostic(req, 1, "target", 1, "target", host))
	require.False(t, matchesDiagnostic(req, 2, "target", 1, "target", host))
	require.False(t, matchesDiagnostic(req, 1, "another", 1, "target", host))
	require.False(t, matchesDiagnostic(req, 1, "", 1, "", host))
	for _, url := range []string{"https://other.invalid/v1/responses", "https://supplier.test/v1/responses/compact", "http://supplier.test/v1/responses"} {
		require.False(t, matchesDiagnostic(httptest.NewRequest("POST", url, nil), 1, "target", 1, "target", host))
	}
}

// TestResponsesDiagnosticRoundTrip 经过真实 HTTP 客户端验证上下行关联，同时检查保密字段不会出现在摘要中。
func TestResponsesDiagnosticRoundTrip(t *testing.T) {
	raw := `{"model":"gpt-text","stream":true,"input":[{"content":[{"type":"input_image","image_url":"secret-image"},{"type":"input_text","text":"secret-history"}]}],"tools":[{"type":"image_generation","model":"gpt-image-2"}],"tool_choice":{"type":"image_generation"}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != raw {
			t.Error("diagnostic changed the request")
		}
		w.Header().Set(RequestIdKey, "supplier-1")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_img_1\",\"model\":\"gpt-image-2\",\"error\":{\"code\":\"upstream_error\",\"message\":\"secret-message Upstream request failed (request id: 123456789abcd)\"}}}\n\ndata: [DONE]\n")
	}))
	defer server.Close()
	s := summarySink{path: filepath.Join(t.TempDir(), "private", "events"), limit: 10 << 20}
	req, err := http.NewRequest("POST", server.URL, strings.NewReader(raw))
	require.NoError(t, err)
	req, d := s.start(req, "local-1")
	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	d.HTTPResult(resp, nil)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	for _, line := range strings.Split(string(body), "\n") {
		DiagnosticForResponse(resp).Frame(line)
	}
	log, err := os.ReadFile(s.path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	require.Len(t, lines, 4)
	for _, line := range lines {
		require.Equal(t, "local-1", gjson.Get(line, "request_id").Str)
		require.Equal(t, d.attempt, gjson.Get(line, "attempt_id").Str)
		require.NotContains(t, line, "secret-")
	}
	require.EqualValues(t, 1, gjson.Get(lines[0], "input_images").Int())
	require.EqualValues(t, 1, gjson.Get(lines[0], "image_tool_models.gpt-image-2").Int())
	require.Equal(t, "supplier-1", gjson.Get(lines[1], "supplier_id").Str)
	require.Equal(t, "response.failed", gjson.Get(lines[2], "event").Str)
	require.Equal(t, "123456789abcd", gjson.Get(lines[2], "error_request_id").Str)
	require.Equal(t, "done", gjson.Get(lines[3], "stage").Str)
}

// TestResponsesDiagnosticRetention 强制跨越多个轮转边界，检查实际大小及目录权限。
func TestResponsesDiagnosticRetention(t *testing.T) {
	s := summarySink{path: filepath.Join(t.TempDir(), "private", "events"), limit: 300}
	d := ResponsesDiagnostic{&s, "local", "attempt"}
	for range 20 {
		d.record("done", nil)
	}
	entries, err := os.ReadDir(filepath.Dir(s.path))
	require.NoError(t, err)
	require.Len(t, entries, 2)
	for _, e := range entries {
		st, err := e.Info()
		require.NoError(t, err)
		require.LessOrEqual(t, st.Size(), s.limit)
		require.Equal(t, os.FileMode(0600), st.Mode().Perm())
	}
}
