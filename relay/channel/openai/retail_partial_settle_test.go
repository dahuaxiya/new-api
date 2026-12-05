package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestInterruptedSearchReceipt 从真实 SSE 帧一直走到冻结售价结算，排除未完成、重复及本地估算，只收可核对的部分。
func TestInterruptedSearchReceipt(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const started = `{"type":"response.web_search_call.in_progress","item_id":"ws_pending","output_index":0}`
	const done = `{"type":"response.web_search_call.completed","item_id":"ws_done","output_index":1}`
	const measured = `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","output":[],"usage":{"input_tokens":10,"output_tokens":3,"input_tokens_details":{"cached_tokens":0}}}}`
	const delta = `{"type":"response.output_text.delta","delta":"Local text is not a bill"}`
	for _, tc := range []struct {
		name     string
		frames   []string
		want     int
		conflict bool
	}{{"only start", []string{started, delta}, 0, false}, {"one completion twice", []string{started, done, done, delta}, 750, false}, {"broken frame", []string{done, "{", delta}, 750, false}, {"measured tokens survive missing search", []string{started, done, measured}, 766, false}, {"conflicting ID", []string{started, `{"type":"response.web_search_call.completed","item_id":"other","output_index":0}`}, 0, true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			ctx.Set("retail_request", true)
			q := &retailprice.Quote{ActualTextUsage: true, Model: retailprice.Model{Kind: "text"}, Sale: []retailprice.Tier{{UpTo: 10000, Prices: retailprice.Prices{Input: "2", Output: "4", CacheRead: "1", CacheWrite: "6", CacheWrite1h: "8"}}}, ReservedCNY: "1", WalletCNYPerUnit: "1", SearchLimit: 1, SearchUnitCNY: "0.0015"}
			info := &relaycommon.RelayInfo{RetailQuote: q, RetailSearchByUsage: true, DisablePing: true, OriginModelName: "gpt-5.1", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.1"}, ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{BuiltInTools: map[string]*relaycommon.BuildInToolInfo{dto.BuildInToolWebSearch: {ToolName: dto.BuildInToolWebSearch}}}}
			body := "data: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\ndata: [DONE]\n\n"
			u, e := OaiResponsesStreamHandler(ctx, info, &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"text/event-stream"}}})
			require.Nil(t, e)
			amount, err := service.SettleRetailTextPrice(ctx, info, u, false)
			if tc.conflict {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, amount)
		})
	}
}
