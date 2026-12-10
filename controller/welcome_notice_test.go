package controller

import (
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestWelcomeNoticeRejectsInvalidVisits checks that ineligible callers and malformed inputs never reach storage.
func TestWelcomeNoticeRejectsInvalidVisits(t *testing.T) {
	for _, tc := range []struct {
		name, site, sid, body string
		want                  int
	}{
		{"hosting", "hosting", "ok", "{}", 404}, {"anonymous", "retail", "", "{}", 403}, {"personal token", "retail", "pat:1", "{}", 403},
		{"missing ID", "retail", "ok", "{}", 400}, {"oversized", "retail", "ok", `{"visit_id":"` + strings.Repeat("x", 2048) + `"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SITE_MODE", tc.site)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/api/user/self/welcome-visit", strings.NewReader(tc.body))
			c.Set("id", 9)
			c.Set("session_id", tc.sid)
			c.Set("auth_version", int64(1))
			c.Set("session_version", int64(1))
			RecordWelcomeVisit(c)
			require.Equal(t, tc.want, w.Code)
		})
	}
}
