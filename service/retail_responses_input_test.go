package service

import (
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestRetailCodexHistory 验证回放顺序、图片许可和工具计费边界，并检查重试是否保持同一请求体。
func TestRetailCodexHistory(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"><rect width="4"/></svg>`
	input := `[{"type":"additional_tools","role":"developer","tools":[{"type":"image_generation"}]},{"type":"image_generation_call","status":"completed","result":"` + base64.StdEncoding.EncodeToString([]byte(svg)) + `","revised_prompt":"square"},{"type":"image_generation_call","status":"completed","result":"` + png + `"},{"role":"user","content":"continue"}]`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","tools":[],"input":`+input+`}`))
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	require.NoError(t, PrepareRetailResponsesInput(c, []byte(input)))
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
	require.NoError(t, PrepareRetailResponsesInput(c, []byte(root.Get("input").Raw)))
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
// 并且不再把原始条目（含媒体）交给价格守卫。
func TestRetailCodexToolItems(t *testing.T) {
	input := `[{"role":"user","content":"go"},` +
		`{"type":"tool_search_call","call_id":"c1","status":"completed","arguments":{"query":"linear issues"},"execution":"client"},` +
		`{"type":"tool_search_output","call_id":"c1","status":"completed","tools":[],"execution":"client"},` +
		`{"type":"mcp_call","id":"m1","server_label":"linear","name":"search_issues","arguments":"{\"q\":\"auth\"}","output":"found 2"},` +
		`{"type":"mcp_list_tools","id":"m2","server_label":"linear","tools":[{"name":"search_issues"}]},` +
		`{"type":"mcp_approval_request","id":"m3","server_label":"linear","name":"delete"},{` + `"type":"mcp_approval_response","approval_request_id":"m3","approve":false},` +
		`{"type":"local_shell_call","call_id":"s1","status":"completed","action":{"type":"exec","command":["ls"]}},` +
		`{"type":"local_shell_call_output","call_id":"s1","output":"a.txt"},` +
		`{"type":"agent_message","id":"a1","content":"sub agent finished","author":"child"},` +
		`{"type":"agent_message","id":"a2","content":{"text":"x","image_url":{"url":"https://example.com/a.png"}}}]`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","tools":[],"input":`+input+`}`))
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	require.NoError(t, PrepareRetailResponsesInput(c, []byte(input)))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	raw, err := storage.Bytes()
	require.NoError(t, err)
	root := gjson.ParseBytes(raw)
	// 每条私有记录都换成普通消息，正文里不再出现契约外的类型名。
	for index, item := range root.Get("input").Array() {
		require.False(t, item.Get("type").Exists() && item.Get("type").Str != "message", "input.%d 仍保留了 %s", index, item.Get("type").Str)
	}
	require.Contains(t, root.Get("input.1.content").Str, "linear issues")
	require.Contains(t, root.Get("input.3.content").Str, "mcp_call search_issues")
	require.Contains(t, root.Get("input.6.content").Str, "rejected by the user")
	require.Contains(t, root.Get("input.9.content").Str, "sub agent finished")
	// 结构化正文只取文字，图片地址不能经这条通道进入上下文。
	require.NotContains(t, string(raw), "example.com/a.png")
	// 归一化后的请求可以通过价格守卫完成媒体与类型检查。
	require.NoError(t, validateRetailChat(raw, nil, true, ""))
}

// TestRetailCodexItemNoteBounds 验证单条说明有长度上限，避免历史回放按轮次放大体积。
func TestRetailCodexItemNoteBounds(t *testing.T) {
	long := strings.Repeat("甲", retailCodexNoteLimit+50)
	got, err := retailCodexItemNote(gjson.Parse(`{"type":"agent_message","content":"` + long + `"}`))
	require.NoError(t, err)
	note := gjson.GetBytes(got, "content").Str
	require.LessOrEqual(t, len([]rune(note)), retailCodexNoteLimit+len([]rune("Earlier Codex agent_message record:\n"))+1)
	// 没有可读文字时也要保留“发生过”这一事实，且不回显原始载荷。
	got, err = retailCodexItemNote(gjson.Parse(`{"type":"mcp_call","arguments":{"secret":"token"}}`))
	require.NoError(t, err)
	require.Contains(t, gjson.GetBytes(got, "content").Str, "mcp_call")
	require.NotContains(t, gjson.GetBytes(got, "content").Str, "token")
}
