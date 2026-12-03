package service

import (
	"github.com/QuantumNous/new-api/pkg/retailprice"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRetailResponsesContract ensures hard caps fail for JSON and SSE before any output,
// while an unrelated supplier or model can still implement the official parameter.
func TestRetailResponsesContract(t *testing.T) {
	b := retailprice.Book{SiteFeeds: map[int]retailprice.SiteRateFeed{9: {URL: "https://aixingxing.pro/api/public/rates"}}, RateSiteByChannel: map[int]int{4: 9}, CredentialGroups: map[int]string{4: "GPT-UltraFast"}, Products: []retailprice.Product{{ID: "sale", Routes: []retailprice.Route{{ChannelID: 4, Models: map[string]string{"alias": "gpt-6.2-astra"}}}}}}
	require.True(t, limitedResponsesRoute(b, 4, "sale", "alias"))
	require.False(t, limitedResponsesRoute(b, 4, "sale", "other"))
	b.SiteFeeds[9] = retailprice.SiteRateFeed{URL: "https://other.example/rates"}
	require.False(t, limitedResponsesRoute(b, 4, "sale", "alias"))
	for field, value := range map[string]string{"max_output_tokens": "16", "max_tool_calls": "1", "temperature": "0.3", "top_p": "0.4", "metadata": `{"tag":"a"}`, "top_logprobs": "2", "parallel_tool_calls": "false", "truncation": `"auto"`} {
		for _, stream := range []string{"true", "false"} {
			body := []byte(`{"tools":[{"type":"function","name":"lookup"}],"stream":` + stream + `,"` + field + `":` + value + `}`)
			e := validateResponsesContract(body, true, false, 32768, false, false)
			require.NotNil(t, e, field)
			require.Equal(t, 400, e.StatusCode)
			require.Equal(t, field, e.ToOpenAIError().Param)
			require.Nil(t, validateResponsesContract(body, false, false, 32768, false, false))
		}
	}
	for _, raw := range []string{`{"parallel_tool_calls":false}`, `{"tools":[],"parallel_tool_calls":false}`} {
		require.Nil(t, validateResponsesContract([]byte(raw), true, false, 32768, false, false))
	}
	require.Nil(t, validateResponsesContract([]byte(`{"reasoning":{"effort":"low"},"tools":[{"type":"web_search"}],"temperature":1,"metadata":{},"parallel_tool_calls":true}`), true, false, 32768, false, false))
	for _, catalog := range []struct {
		tools    string
		accepted bool
	}{
		{`[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"apply_patch"}]},{"type":"tool_search","execution":"client"}]`, true},
		{`[{"type":"tool_search","execution":"client"},{"type":"web_search"}]`, false},
	} {
		body := []byte(`{"parallel_tool_calls":false,"tools":` + catalog.tools + `}`)
		err := validateResponsesContract(body, true, false, 32768, false, retailClientOnlyCatalog(gjson.Parse(catalog.tools)))
		require.Equal(t, catalog.accepted, err == nil)
	}
}

// TestMagpieResponsesProbe 验证固定探测可通过受限线路校验，带业务语义或重复字段的请求仍拒绝硬上限。
func TestMagpieResponsesProbe(t *testing.T) {
	const probe = `{"model":"gpt-6.2-astra","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"max_output_tokens":16}`
	for _, tc := range []struct {
		name, body string
		accepted   bool
	}{
		{"probe", probe, true},
		{"stream", strings.TrimSuffix(probe, "}") + `,"stream":true}`, true},
		{"different_message", strings.Replace(probe, `"hi"`, `"hello"`, 1), false},
		{"different_limit", strings.Replace(probe, ":16", ":32", 1), false},
		{"previous_response", strings.TrimSuffix(probe, "}") + `,"previous_response_id":"resp-1"}`, false},
		{"tools", strings.TrimSuffix(probe, "}") + `,"tools":[{"type":"web_search"}]}`, false},
		{"duplicate_input", strings.TrimSuffix(probe, "}") + `,"input":"hello"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.body)
			err := validateResponsesContract(raw, true, isMagpieResponsesProbe(raw), 32768, false, false)
			if tc.accepted {
				require.Nil(t, err)
				return
			}
			require.NotNil(t, err)
			require.Equal(t, 400, err.StatusCode)
			require.Equal(t, "max_output_tokens", err.ToOpenAIError().Param)
		})
	}
}

// TestResponsesEffortInUsageLog exercises terminal SSE observation and public log projection,
// including omitted effort and a provider that reports a different value than requested.
func TestResponsesEffortInUsageLog(t *testing.T) {
	for _, tc := range []struct{ sent, returned, want, source string }{{"", "medium", "medium", "upstream"}, {"low", "low", "low", "upstream"}, {"low", "high", "high", "upstream"}, {"low", "", "low", "request"}, {"", "", "", ""}} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, ReasoningEffort: tc.sent}
		a := NewResponsesUsageAccumulator(info)
		a.Observe(&dto.ResponsesStreamResponse{Type: "response.completed", Response: &dto.OpenAIResponsesResponse{Reasoning: &dto.Reasoning{Effort: tc.returned}}}, nil)
		other := GenerateTextOtherInfo(c, info, 0, 0, 0, 0, 0, 0, 0).Snapshot()
		if tc.want == "" {
			require.NotContains(t, other, "reasoning_effort")
			continue
		}
		require.Equal(t, tc.want, other["reasoning_effort"])
		require.Equal(t, tc.source, other["reasoning_effort_source"])
	}
}

// TestRetailResponsesAdvertisedCapAndServiceTier 允许目录上限与高速 Key 的服务档位，普通组仍须明确拒绝优先档。
func TestRetailResponsesAdvertisedCapAndServiceTier(t *testing.T) {
	require.Nil(t, validateResponsesContract([]byte(`{"max_output_tokens":32768,"service_tier":"auto"}`), true, false, 32768, false, false))
	require.NotNil(t, validateResponsesContract([]byte(`{"max_output_tokens":64}`), true, false, 32768, true, false))
	priority := []byte(`{"service_tier":"priority"}`)
	require.Nil(t, validateResponsesContract(priority, true, false, 32768, true, false))
	require.Equal(t, "service_tier", validateResponsesContract(priority, true, false, 32768, false, false).ToOpenAIError().Param)
}
