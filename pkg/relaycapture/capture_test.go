package relaycapture

import (
	"bytes"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
