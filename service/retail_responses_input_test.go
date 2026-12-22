package service

import (
	"encoding/base64"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestRetailCodexCatalogScope 验证本轮目录、已存历史和客户端发现之间的边界，包括串行与计量。
func TestRetailCodexCatalogScope(t *testing.T) {
	const discovery = `[{"type":"tool_search","execution":"client"}]`
	const member = `{"type":"function","name":"lookup","defer_loading":true,"parameters":{"properties":{"ticket":{"type":"string"}}},"private":"LOCAL_ONLY"}`
	const result = `{"type":"tool_search_output","call_id":"call_1","status":"completed","execution":"client","tools":[` + member + `]}`
	const call = `{"type":"tool_search_call","id":"ts_1","call_id":"call_1","execution":"client","arguments":{"query":"tickets","limit":1,"private":"LOCAL_ONLY"}}`
	const active = `{"type":"additional_tools","role":"developer","tools":` + discovery + `}`
	const previous = `[{"type":"additional_tools","role":"developer","tools":[{"type":"image_generation"}]}]`
	for _, tc := range []struct {
		name, input, top, history, field string
		lite                             bool
	}{
		{"active_before_cache", `[` + active + `,{"role":"user","internal_chat_message_metadata_passthrough":{"content_item_metadata":["LOCAL_ONLY"]},"content":[{"type":"input_file","filename":"case.txt","file_data":"data:text/plain;base64,aGk="}]},` + call + `,` + result + `]`, "", previous, "", true},
		{"empty_current_catalog", `[{"type":"additional_tools","role":"developer","tools":[]},{"role":"user","content":"hi"}]`, "", previous, "", true},
		{"standard_native", `[` + call + `,` + result + `]`, discovery, "", "", false},
		{"empty_result", `[` + call + `,` + strings.Replace(result, member, "", 1) + `]`, discovery, "", "", false},
		{"conflict", `[` + active + `]`, `[]`, "", "tools", true},
		{"wrong_role", `[` + strings.Replace(active, "developer", "user", 1) + `]`, "", "", "input.0.tools", true},
		{"server_discovery", `[{"role":"user","content":"hi"}]`, `[{"type":"tool_search","execution":"server"}]`, "", "tools.0.execution", false},
		{"missing_pairing", `[` + strings.Replace(call, `"call_id":"call_1"`, `"call_id":null`, 1) + `]`, discovery, "", "input.0.call_id", false},
		{"nested_hosted", `[` + strings.Replace(result, member, `{"type":"namespace","name":"bad","tools":[{"type":"web_search","name":"paid"}]}`, 1) + `]`, discovery, "", "input.0.tools.0.tools.0.type", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"model":"test","input":` + tc.input
			if tc.top != "" {
				raw += `,"tools":` + tc.top
			}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(raw+"}"))
			if tc.lite {
				ctx.Request.Header.Set(retailCodexLiteHeader, "true")
			}
			ctx.Set("retail_previous_history", tc.history)
			t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
			err := PrepareRetailResponsesInput(ctx, []byte(tc.input), []byte(tc.top))
			var body []byte
			if err == nil {
				storage, readErr := common.GetBodyStorage(ctx)
				require.NoError(t, readErr)
				body, readErr = storage.Bytes()
				require.NoError(t, readErr)
				err = validateRetailChat(body, nil, true, "")
			}
			if tc.field != "" {
				var field retailFieldError
				require.ErrorAs(t, err, &field)
				assert.Equal(t, tc.field, field.field)
				return
			}
			require.NoError(t, err)
			assert.Empty(t, ctx.GetHeader(retailCodexLiteHeader))
			assert.NotContains(t, string(body), "LOCAL_ONLY")
			root := gjson.ParseBytes(body)
			if tc.history != "" {
				assert.Contains(t, root.Get("input.0.content").Str, "image_generation")
				assert.NotContains(t, root.Get("tools").Raw, "image_generation")
			}
			if tc.name == "empty_current_catalog" {
				require.Equal(t, "[]", root.Get("tools").Raw)
				return
			}
			require.JSONEq(t, discovery, root.Get("tools").Raw)
			parsed := dto.OpenAIResponsesRequest{Input: []byte(root.Get("input").Raw)}
			text := parsed.GetTokenCountMeta().CombineText
			assert.Contains(t, text, "tickets")
			if tc.name == "active_before_cache" {
				assert.Contains(t, text, "case.txt\nhi")
			}
			if tc.name != "empty_result" {
				assert.Contains(t, text, `"ticket"`)
				assert.Contains(t, text, `"defer_loading":true`)
			}
		})
	}
}

// TestRetailDiscoveryDispatch 验证适配器可以重排对象字段，但不能丢掉目录、配对或载荷。
func TestRetailDiscoveryDispatch(t *testing.T) {
	const prototype = `{"tools":[{"type":"tool_search","execution":"client"}],"input":[{"type":"tool_search_call","call_id":"call_a","arguments":{"query":"q"}},{"type":"tool_search_output","call_id":"call_a","tools":[]}]}`
	signature, err := retailDiscoverySignature([]byte(prototype))
	require.NoError(t, err)
	reordered, err := retailDiscoverySignature([]byte(strings.Replace(prototype, `"type":"tool_search","execution":"client"`, `"execution":"client","type":"tool_search"`, 1)))
	require.NoError(t, err)
	assert.Equal(t, signature, reordered)
	for _, changed := range []string{
		strings.Replace(prototype, "call_a", "call_b", 1),
		strings.Replace(prototype, `"tools":[]`, `"tools":[{"type":"function","name":"changed"}]`, 1),
		strings.Replace(prototype, `"execution":"client"`, `"execution":"server"`, 1),
	} {
		current, err := retailDiscoverySignature([]byte(changed))
		require.NoError(t, err)
		assert.NotEqual(t, signature, current)
	}
}

// TestRetailLiteIncrementalCatalog 验证只有有权读取上一条回复的 Key 可以续接 Lite 目录，store:false 的请求须完整回放。
func TestRetailLiteIncrementalCatalog(t *testing.T) {
	const catalog = `[{"type":"tool_search","execution":"client"}]`
	const result = `[{"type":"tool_search_output","call_id":"call_saved","status":"completed","execution":"client","tools":[]}]`
	for _, mode := range []string{"upstream", "local", "no_store"} {
		t.Run(mode, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Set("id", 9)
			ctx.Set("token_id", 11)
			ctx.Set("retail_codex_lite", true)
			ctx.Set("retail_client_store", mode != "no_store")
			ctx.Set("retail_client_no_store", mode == "no_store")
			ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			outbound := httptest.NewRequest("POST", "https://fixture.example/v1/responses", nil)
			outbound.Header.Set("Authorization", "Bearer fixture")
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 3, ChannelType: constant.ChannelTypeOpenAI}}
			require.True(t, checkRetailResponseOrigin(ctx, outbound, info, []byte(`{"input":"original","store":true,"tools":`+catalog+`}`)))
			id := "resp_lite_" + mode
			RememberRetailResponse(ctx, id, gjson.Parse(`{"store":`+strconv.FormatBool(mode == "upstream")+`,"output":[]}`))
			ctx.Set("token_id", 12)
			require.False(t, BindRetailPreviousResponse(ctx, id))
			ctx.Set("token_id", 11)
			require.Equal(t, mode != "no_store", BindRetailPreviousResponse(ctx, id))
			if mode == "no_store" {
				return
			}
			ctx.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"previous_response_id":"`+id+`","input":`+result+`}`))
			ctx.Request.Header.Set(retailCodexLiteHeader, "true")
			t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
			require.NoError(t, PrepareRetailResponsesInput(ctx, []byte(result), nil))
			storage, err := common.GetBodyStorage(ctx)
			require.NoError(t, err)
			raw, err := storage.Bytes()
			require.NoError(t, err)
			assert.JSONEq(t, catalog, gjson.GetBytes(raw, "tools").Raw)
			assert.Equal(t, mode == "upstream", gjson.GetBytes(raw, "previous_response_id").Exists())
			assert.Equal(t, "call_saved", gjson.GetBytes(raw, `input.#(type=="tool_search_output").call_id`).Str)
		})
	}
}

// TestRetailCodexHistory 验证回放顺序、图片许可和工具计费边界，并检查重试是否保持同一请求体。
func TestRetailCodexHistory(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"><rect width="4"/></svg>`
	input := `[{"type":"additional_tools","role":"developer","tools":[{"type":"image_generation"}]},{"type":"image_generation_call","status":"completed","result":"` + base64.StdEncoding.EncodeToString([]byte(svg)) + `","revised_prompt":"square"},{"type":"image_generation_call","status":"completed","result":"` + png + `"},{"role":"user","content":"continue"}]`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","tools":[],"input":`+input+`}`))
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	require.NoError(t, PrepareRetailResponsesInput(c, []byte(input), []byte(`[]`)))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	raw, err := storage.Bytes()
	require.NoError(t, err)
	root := gjson.ParseBytes(raw)
	require.Equal(t, "[]", root.Get("tools").Raw)
	require.False(t, root.Get("input.0.type").Exists())
	require.Contains(t, root.Get("input.0.content").Str, "image_generation")
	require.Contains(t, root.Get("input.1.content").Str, svg)
	require.Contains(t, root.Get("input.1.content").Str, "square")
	require.Equal(t, "continue", root.Get("input.3.content").Str)
	pictures, err := retailResponsesPictures(raw)
	require.NoError(t, err)
	uri := "data:image/png;base64," + png
	require.Equal(t, map[int]string{0: uri}, pictures)
	require.NoError(t, validateRetailChat(raw, map[string]int{uri: 1}, true, ""))
	limit, err := retailToolLimit(raw, "/v1/responses", "image_generation")
	require.NoError(t, err)
	require.Zero(t, limit)
	require.NoError(t, PrepareRetailResponsesInput(c, []byte(root.Get("input").Raw), []byte(root.Get("tools").Raw)))
	again, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	require.Same(t, storage, again)
}

// TestRetailMagpieSummary 只回放按顺序提供的可读摘要，不能把其他私有字段带到下一家供应商。
func TestRetailMagpieSummary(t *testing.T) {
	item := gjson.Parse(`{"type":"magpie_reasoning","content":null,"id":"private","summary":[{"type":"summary_text","text":"Remember"},{"type":"summary_text","text":"green"}]}`)
	got, err := retailCodexHistoryMessage(item)
	require.NoError(t, err)
	require.JSONEq(t, `{"role":"assistant","content":"Remember\ngreen"}`, string(got))
	for _, bad := range []string{`[]`, `[{"type":"text","text":"private"}]`, `[{"type":"summary_text","text":{}}]`} {
		_, err = retailCodexHistoryMessage(gjson.Parse(`{"type":"magpie_reasoning","summary":` + bad + `}`))
		require.Error(t, err)
	}
}

// TestRetailCodexHistoryRejectsIncompleteResult 验证仅含上游 ID 或远程地址的图片不能冒充自带结果。
func TestRetailCodexHistoryRejectsIncompleteResult(t *testing.T) {
	for _, item := range []string{`{"type":"image_generation_call","id":"ig_other","status":"completed"}`, `{"type":"image_generation_call","status":"completed","result":"https://example.com/pic"}`, `{"type":"image_generation_call","status":"in_progress","result":"dGVzdA=="}`} {
		_, err := retailCodexHistoryMessage(gjson.Parse(item))
		require.Error(t, err)
	}
}

// TestRetailCodexToolItems 验证 Codex 的工具搜索、MCP 与子代理记录被折成标准消息，
// 子代理的文本按原顺序保留，工具私有参数、输出和媒体均不进入普通消息。
func TestRetailCodexToolItems(t *testing.T) {
	const (
		secretArg    = "LEASE-SECRET-ARGUMENTS"
		secretOutput = "LEASE-SECRET-OUTPUT"
		secretToken  = "LEASE-SECRET-TOKEN"
		secretImage  = "LEASE-SECRET-IMAGE"
		secretAgent  = "LEASE-SECRET-AGENT"
	)
	input := `[{"role":"user","content":"go"},` +
		`{"type":"tool_search_call","call_id":"c1","status":"completed","query":"old query","arguments":{"query":"linear issues","output":"` + secretOutput + `","token":"` + secretArg + `"},"execution":"client"},` +
		`{"type":"tool_search_output","call_id":"c1","status":"completed","tools":[],"execution":"client","output":"` + secretOutput + `"},` +
		`{"type":"mcp_call","id":"m1","server_label":"linear","name":"search_issues","arguments":"{\"q\":\"` + secretArg + `\"}","output":"` + secretOutput + `","approval_token":"` + secretToken + `"},` +
		`{"type":"mcp_list_tools","id":"m2","server_label":"linear","tools":[{"name":"` + secretOutput + `"}]},` +
		`{"type":"mcp_approval_request","id":"m3","server_label":"linear","name":"delete","approval_token":"` + secretToken + `"},` +
		`{"type":"mcp_approval_response","approval_request_id":"m3","approve":false,"approval_token":"` + secretToken + `"},` +
		`{"type":"local_shell_call","call_id":"s1","status":"completed","action":{"type":"exec","command":["cat","` + secretOutput + `"]}},` +
		`{"type":"local_shell_call_output","call_id":"s1","output":"` + secretOutput + `"},` +
		`{"type":"agent_message","id":"a1","content":"` + secretAgent + `","author":"child"},` +
		`{"type":"agent_message","id":"a2","content":{"text":"` + secretAgent + `","image_url":{"url":"https://example.com/` + secretImage + `"}}},` +
		`{"type":"agent_message","content":[{"type":"input_text","text":"检查结束"},{"type":"input_image","text":"` + secretAgent + `","image_url":"` + secretImage + `"},{"type":"input_text","text":{"output":"` + secretOutput + `"}},{"type":"input_text","text":"找到七条记录","annotations":"` + secretToken + `"}]},` +
		`{"type":"tool_search_call","arguments":"` + secretArg + `"},` +
		`{"type":"tool_search_call","arguments":{"output":"` + secretOutput + `"}}]`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","tools":[],"input":`+input+`}`))
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	require.NoError(t, PrepareRetailResponsesInput(c, []byte(input), []byte(`[]`)))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	raw, err := storage.Bytes()
	require.NoError(t, err)
	root := gjson.ParseBytes(raw)
	items := root.Get("input").Array()
	// 私有条目全部换成普通消息：条数不变、顺序不变、不再带契约外的类型。
	require.Len(t, items, 14)
	require.Equal(t, "go", items[0].Get("content").Str)
	for index, item := range items[1:] {
		require.False(t, item.Get("type").Exists(), "input.%d 仍保留了 %q", index+1, item.Get("type").Str)
		require.Equal(t, "assistant", item.Get("role").Str)
	}
	// 只保留定位记录所需的类型、工具名和客户端搜索关键词。
	require.Equal(t, "Earlier Codex tool_search_call record:\ntool_search_call for linear issues", items[1].Get("content").Str)
	require.Equal(t, "Earlier Codex mcp_call record:\nmcp_call search_issues", items[3].Get("content").Str)
	require.Equal(t, "Earlier Codex mcp_approval_response record:\nmcp_approval_response rejected by the user", items[6].Get("content").Str)
	require.Equal(t, "Earlier Codex agent_message record:\nagent_message", items[9].Get("content").Str)
	require.Equal(t, "Earlier Codex agent_message record:\n检查结束\n找到七条记录", items[11].Get("content").Str)
	for _, index := range []int{12, 13} {
		require.Equal(t, "Earlier Codex tool_search_call record:\ntool_search_call", items[index].Get("content").Str)
	}
	// 只允许重建已知文本字段，其他字符串即使名叫 text 或 output 也属于私有载荷。
	for _, secret := range []string{secretArg, secretOutput, secretToken, secretImage, secretAgent} {
		require.NotContains(t, string(raw), secret)
	}
	// 归一化后的请求可以通过价格守卫完成媒体与类型检查。
	require.NoError(t, validateRetailChat(raw, nil, true, ""))
}

// TestRetailCodexItemNoteBounds 验证单条说明只由带长度上限的字段拼成，且没有可用字段时仍保留记录事实。
func TestRetailCodexItemNoteBounds(t *testing.T) {
	const agentPrefix = "Earlier Codex agent_message record:\n"
	agentText := strings.Repeat("甲", retailCodexNoteLimit-2)
	for _, sample := range []struct{ last, want string }{
		{"乙", agentText + "\n乙"},
		{"乙丙", agentText + "\n乙…"},
	} {
		item := gjson.Parse(`{"type":"agent_message","content":[{"type":"input_text","text":"` + agentText + `"},{"type":"input_text","text":"` + sample.last + `"}]}`)
		message, err := retailCodexItemNote(item)
		require.NoError(t, err)
		require.Equal(t, agentPrefix+sample.want, gjson.GetBytes(message, "content").Str)
	}
	prefix := "Earlier Codex tool_search_call record:\n"
	long := strings.Repeat("甲", 600)
	got, err := retailCodexItemNote(gjson.Parse(`{"type":"tool_search_call","query":"` + long + `"}`))
	require.NoError(t, err)
	// 关键词按字节上限截断在 rune 边界，结果必须是原始文本的精确前缀。
	require.Equal(t, prefix+"tool_search_call for "+strings.Repeat("甲", retailCodexNoteFieldLimit/3), gjson.GetBytes(got, "content").Str)
	// 对象形态的参数不能当作正文，没有可用字段时只保留类型。
	got, err = retailCodexItemNote(gjson.Parse(`{"type":"mcp_call","arguments":{"secret":"token"}}`))
	require.NoError(t, err)
	require.Equal(t, "Earlier Codex mcp_call record:\nmcp_call", gjson.GetBytes(got, "content").Str)
	// 超长工具名同样截断，并且不回显 server_label 里的私有内容。
	got, err = retailCodexItemNote(gjson.Parse(`{"type":"mcp_call","name":"` + strings.Repeat("乙", 400) + `","server_label":"LEASE-SECRET-LABEL"}`))
	require.NoError(t, err)
	require.Equal(t, "Earlier Codex mcp_call record:\nmcp_call "+strings.Repeat("乙", retailCodexNoteFieldLimit/3), gjson.GetBytes(got, "content").Str)
	// 多字节字符被切断时退回到合法 UTF-8 边界。
	got, err = retailCodexItemNote(gjson.Parse(`{"type":"mcp_call","name":"` + strings.Repeat("字", 100) + `"}`))
	require.NoError(t, err)
	require.True(t, utf8.ValidString(gjson.GetBytes(got, "content").Str))
	require.LessOrEqual(t, len(gjson.GetBytes(got, "content").Str), len("Earlier Codex mcp_call record:\nmcp_call ")+retailCodexNoteFieldLimit)
}

// TestRetailWSHistoryScope 验证长对话只在同一连接、流和身份下可用，出站时还要复核供应凭据和存储策略。
func TestRetailWSHistoryScope(t *testing.T) {
	newTurn := func(h *RetailWSHistory, stream, model string, token int) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		c.Set("id", 72)
		c.Set("token_id", token)
		c.Set("retail_client_no_store", true)
		h.Begin(c, stream, model)
		return c
	}
	req := httptest.NewRequest("POST", "https://fixture.example/v1/responses", nil)
	req.Header.Set("Authorization", "Bearer fixture")
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 3, ChannelType: constant.ChannelTypeOpenAI}}
	var h RetailWSHistory
	c := newTurn(&h, "lane", "model", 9)
	first := []byte(`{"store":false,"model":"route","input":"` + strings.Repeat("x", 256<<10) + `"}`)
	require.True(t, checkRetailResponseOrigin(c, req, info, first))
	const id = "resp_private_fixture"
	RememberRetailResponse(c, id, gjson.Parse(`{"status":"completed","output":[]}`))
	// 每个分支从同一已完成快照开始，避免前一个拒绝影响后续检查。
	for _, tc := range []struct {
		stream, model string
		token         int
	}{{"other", "model", 9}, {"lane", "new", 9}, {"lane", "model", 10}} {
		copy := h
		require.False(t, BindRetailPreviousResponse(newTurn(&copy, tc.stream, tc.model, tc.token), id))
	}
	next := newTurn(&h, "lane", "model", 9)
	require.True(t, BindRetailPreviousResponse(next, id))
	require.Greater(t, len(next.GetString("retail_previous_history")), maxRetailHistory)
	data := []byte(`{"store":false,"model":"route","input":[]}`)
	require.True(t, checkRetailResponseOrigin(next, req, info, data))
	require.False(t, checkRetailResponseOrigin(next, req, info, []byte(`{"store":true,"model":"route","input":[]}`)))
	require.False(t, checkRetailResponseOrigin(next, req, info, []byte(`{"store":false,"model":"changed","input":[]}`)))
	req.Header.Set("Authorization", "Bearer rotated")
	require.False(t, checkRetailResponseOrigin(next, req, info, data))
	require.False(t, BindRetailPreviousResponse(newTurn(&h, "lane", "model", 9), id))
}

// TestRetailWSHistoryIncomplete 不完整或超出预算的结果不能留下可引用的半段历史。
func TestRetailWSHistoryIncomplete(t *testing.T) {
	for _, response := range []string{`{"status":"incomplete","output":[]}`, `{"status":"completed"}`, `{"status":"completed","output":["` + strings.Repeat("x", maxRetailWSHistory) + `"]}`} {
		var h RetailWSHistory
		h.remember("key", retailResponseOrigin{}, "", `"hi"`, gjson.Parse(response))
		require.Empty(t, h.key)
		require.Empty(t, h.reply.input)
	}
}
