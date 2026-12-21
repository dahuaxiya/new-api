package service

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	retailMappingSourceKey   = "retail_mapping_source"
	retailMappingRevisionKey = "retail_mapping_revision"
)

// MapRetailModelBody 只替换顶层 model，保留用户消息、工具参数和未知的客户端扩展。
// 调用方从已鉴权的 Key 策略取得目标和版本；保留原名供日志和预扣事务复核。
func MapRetailModelBody(ctx *gin.Context, source, target string, revision int64) error {
	storage, err := common.GetBodyStorage(ctx)
	if err != nil {
		return err
	}
	if storage.Size() > retailBodyLimit(ctx.Request.URL.Path) {
		return retailFieldError{"body_too_large", "body"}
	}
	raw, err := storage.Bytes()
	if err != nil {
		return err
	}
	body := gjson.ParseBytes(raw)
	if !gjson.ValidBytes(raw) || !body.IsObject() {
		return retailFieldError{"invalid_model", "model"}
	}
	// Go 的结构体解码忽略字段大小写，透传渠道则区分 model 与 Model，不能让两者命中不同值。
	// 这里只替换顶层字段；深层重复键由后续零售验参统一拦截，避免再次遍历整段对话和工具定义。
	found := false
	body.ForEach(func(key, value gjson.Result) bool {
		if !strings.EqualFold(key.Str, "model") {
			return true
		}
		if found || key.Str != "model" || value.Type != gjson.String || value.Str != source {
			found = false
			return false
		}
		found = true
		return true
	})
	if !found {
		return retailFieldError{"invalid_model", "model"}
	}
	raw, err = sjson.SetBytes(raw, "model", target)
	if err != nil {
		return err
	}
	if err := replaceRetailBody(ctx, raw); err != nil {
		return err
	}
	ctx.Set(retailMappingSourceKey, source)
	ctx.Set(retailMappingRevisionKey, revision)
	return nil
}

// PrepareRetailResponsesInput 在报价前统一处理客户端和本地保存的 Responses 历史。
// input 和 declaredTools 来自同一次请求解码；只有显式 Lite 的首项目录可替代本轮顶层工具。
func PrepareRetailResponsesInput(c *gin.Context, input, declaredTools common.RawMessage) error {
	limit := retailBodyLimit("/v1/responses")
	history := c.GetString("retail_previous_history")
	if int64(len(input)) > limit {
		return retailFieldError{"body_too_large", "input"}
	}
	lite := strings.EqualFold(c.GetHeader(retailCodexLiteHeader), "true")
	tools := gjson.ParseBytes(declaredTools)
	var catalog gjson.Result
	var err error
	if lite {
		if len(declaredTools) != 0 {
			return retailFieldError{"invalid_lite_catalog", "tools"}
		}
		// 只识别本次请求首项；先拼接 previous_response_id 会把缓存中的旧目录误认为本轮授权。
		first := gjson.GetBytes(input, "0")
		if first.Get("type").Str == "additional_tools" {
			if first.Get("role").Str != "developer" || !first.Get("tools").IsArray() {
				return retailFieldError{"invalid_lite_catalog", "input.0.tools"}
			}
			catalog = first.Get("tools")
			tools = catalog
			input, err = sjson.DeleteBytes(input, "0")
			if err != nil {
				return err
			}
		} else if c.GetString("retail_previous_response") != "" {
			// WebSocket 可省略未变的前缀。只继承经 Key 和回复 ID 绑定的目录，
			// 与顶层 tools 一同重新校验。缓存未命中时要求完整回放，不从消息正文恢复权限。
			catalog = gjson.Parse(c.GetString("retail_previous_lite_catalog"))
			if !catalog.IsArray() {
				return errRetailPreviousUnavailable
			}
			tools = catalog
		}
	}
	if history != "" {
		// 先拼接，旧版本保存的记录也需要经过与本次输入相同的转换。
		input, err = joinRetailInputs(history, input)
		if err != nil {
			return err
		}
		if int64(len(input)) > limit {
			return retailFieldError{"body_too_large", "input"}
		}
	}
	root := gjson.ParseBytes(input)
	discovery := tools.Get(`#(type=="tool_search").execution`).Str == "client"
	if discovery {
		c.Set("retail_client_discovery", true)
	}
	var items []common.RawMessage
	for i, item := range root.Array() {
		var replacement common.RawMessage
		var err error
		kind := item.Get("type").Str
		if discovery && item.Get("execution").Str == "client" && (kind == "tool_search_call" || kind == "tool_search_output") {
			// 只在本轮声明客户端工具发现时回放原生关联；旧会话继续使用原来的脱敏摘要。
			replacement, err = retailClientSearchReplay(item)
		} else {
			replacement, err = retailCodexHistoryMessage(item)
		}
		if err == nil && lite && item.Get("internal_chat_message_metadata_passthrough.content_item_metadata").Exists() {
			// 和 Codex 的标准 Responses 构造器一致，去除只被 Lite 接受的逐内容来源信息。
			source := replacement
			if source == nil {
				source = []byte(item.Raw)
			}
			replacement, err = sjson.DeleteBytes(source, "internal_chat_message_metadata_passthrough.content_item_metadata")
		}
		if err != nil {
			var field retailFieldError
			if errors.As(err, &field) {
				field.field = fmt.Sprintf("input.%d.%s", i, field.field)
				return field
			}
			return err
		}
		if replacement != nil {
			if items == nil {
				if err := common.Unmarshal(input, &items); err != nil {
					return err
				}
			}
			items[i] = replacement
			item = gjson.ParseBytes(replacement)
		}
		if item.Get("role").Str != "user" || !item.Get("content").IsArray() || (item.Get("type").Exists() && item.Get("type").Str != "message") {
			continue
		}
		var parts []common.RawMessage
		for j, part := range item.Get("content").Array() {
			if part.Get("type").Str != "input_file" {
				continue
			}
			name := part.Get("filename").Str
			data, ok := strings.CutPrefix(part.Get("file_data").Str, "data:text/plain;base64,")
			if !ok || !strings.EqualFold(filepath.Ext(name), ".txt") || part.Get("file_url").Exists() || part.Get("file_id").Exists() {
				return retailFieldError{"text_file_source", fmt.Sprintf("input.%d.content.%d.file_data", i, j)}
			}
			decoded, err := base64.StdEncoding.DecodeString(data)
			if err != nil || !utf8.Valid(decoded) || bytes.IndexByte(decoded, 0) >= 0 {
				return retailFieldError{"text_file_encoding", fmt.Sprintf("input.%d.content.%d.file_data", i, j)}
			}
			// 每条消息只拆分和重建一次，避免多附件请求反复复制整个请求体。
			if parts == nil {
				if err := common.Unmarshal([]byte(item.Get("content").Raw), &parts); err != nil {
					return err
				}
			}
			parts[j], err = common.Marshal(map[string]string{"type": "input_text", "text": name + "\n" + string(decoded)})
			if err != nil {
				return err
			}
		}
		if parts != nil {
			if items == nil {
				if err := common.Unmarshal(input, &items); err != nil {
					return err
				}
			}
			content, err := common.Marshal(parts)
			if err != nil {
				return err
			}
			items[i], err = sjson.SetRawBytes(items[i], "content", content)
			if err != nil {
				return err
			}
		}
	}
	if history == "" && items == nil && !lite {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return err
	}
	if storage.Size() > limit {
		return retailFieldError{"body_too_large", "body"}
	}
	raw, err := storage.Bytes()
	if err != nil {
		return err
	}
	body := gjson.ParseBytes(raw)
	if !gjson.ValidBytes(raw) || !UniqueRetailKeys(body) {
		return retailFieldError{"json_object_unique", "body"}
	}
	if catalog.Exists() {
		// 转为公共 Responses 工具声明，使同一份目录参加报价、入站和出站校验。
		raw, err = sjson.SetRawBytes(raw, "tools", []byte(catalog.Raw))
		if err != nil {
			return err
		}
	}
	if items != nil {
		input, err = common.Marshal(items)
		if err != nil {
			return err
		}
	}
	if history != "" {
		// 历史已经包含上一轮输入和输出。删除远端引用，避免上游重复加载同一段历史。
		raw, err = sjson.DeleteBytes(raw, "previous_response_id")
		if err != nil {
			return err
		}
	}
	if history != "" || items != nil || catalog.Exists() {
		raw, err = sjson.SetRawBytes(raw, "input", input)
		if err != nil {
			return err
		}
	}
	if int64(len(raw)) > limit {
		return retailFieldError{"body_too_large", "body"}
	}
	if err := replaceRetailBody(c, raw); err != nil {
		return err
	}
	if lite {
		// 正文已是标准 Responses。转发 Lite 头会让上游再次尝试从 input 寻找工具目录。
		c.Request.Header.Del(retailCodexLiteHeader)
		c.Set("retail_codex_lite", true)
	}
	return nil
}

// replaceRetailBody 同步请求和可重读缓存，使 DTO、报价与直接透传读取相同的正文。
func replaceRetailBody(ctx *gin.Context, raw []byte) error {
	replacement, err := common.CreateBodyStorage(raw)
	if err != nil {
		return err
	}
	// 新存储可用后才能关闭旧存储，创建失败时由原请求的清理中间件回收。
	common.CleanupBodyStorage(ctx)
	ctx.Set(common.KeyBodyStorage, replacement)
	ctx.Request.Body = io.NopCloser(replacement)
	ctx.Request.ContentLength = int64(len(raw))
	return nil
}

// joinRetailInputs 把字符串输入按用户消息展开，数组按原顺序拼接，不继承上一轮的 instructions。
func joinRetailInputs(history string, input common.RawMessage) ([]byte, error) {
	var items []common.RawMessage
	if err := common.Unmarshal([]byte(history), &items); err != nil {
		return nil, err
	}
	switch next := gjson.ParseBytes(input); {
	case next.Type == gjson.String:
		message, err := common.Marshal(map[string]string{"role": "user", "content": next.Str})
		if err != nil {
			return nil, err
		}
		items = append(items, message)
	case next.IsArray():
		for _, item := range next.Array() {
			items = append(items, common.RawMessage(item.Raw))
		}
	default:
		return nil, retailFieldError{"history_input_shape", "input"}
	}
	return common.Marshal(items)
}

// retailCodexHistoryMessage 规范化单条 Responses 输入历史，返回 nil 表示沿用原始条目。
func retailCodexHistoryMessage(item gjson.Result) (common.RawMessage, error) {
	switch item.Get("type").Str {
	case "reasoning":
		// Codex 工具续聊可用 null 或空串表示没有密文。仅移除此占位字段，
		// 保留摘要和其他字段供后续校验，非空密文仍按原值回放。
		ciphertext := item.Get("encrypted_content")
		if ciphertext.Exists() && (ciphertext.Type == gjson.Null || ciphertext.Type == gjson.String && ciphertext.Str == "") {
			return sjson.DeleteBytes([]byte(item.Raw), "encrypted_content")
		}
		return nil, nil
	case "magpie_reasoning":
		// 只转发 Magpie 已公开给客户端的文字摘要，不恢复私有推理或上游 ID。
		summary := item.Get("summary")
		if !summary.IsArray() || item.Get("content").Type != gjson.Null {
			return nil, retailFieldError{"reasoning_summary_shape", "summary"}
		}
		var parts []string
		for _, part := range summary.Array() {
			text := part.Get("text")
			if part.Get("type").Str != "summary_text" || text.Type != gjson.String || strings.TrimSpace(text.Str) == "" {
				return nil, retailFieldError{"reasoning_summary_item", "summary"}
			}
			parts = append(parts, text.Str)
		}
		if len(parts) == 0 {
			return nil, retailFieldError{"reasoning_summary_empty", "summary"}
		}
		return common.Marshal(map[string]string{"role": "assistant", "content": strings.Join(parts, "\n")})
	case "additional_tools":
		tools := item.Get("tools")
		if item.Get("role").Str != "developer" || !tools.IsArray() {
			return nil, retailFieldError{"history_tools_shape", "tools"}
		}
		// 旧工具定义是历史资料。能否调用工具只取决于本轮顶层 tools，不能从历史恢复权限。
		return common.Marshal(map[string]string{"role": "assistant", "content": "Previously available tool definitions:\n" + tools.Raw})
	case "image_generation_call":
		result, prompt := item.Get("result"), item.Get("revised_prompt")
		// 整个 input 在进入历史转换前已校验大小；回放生成图不应有比直接上传更小的字节预算。
		if item.Get("status").Str != "completed" || result.Type != gjson.String || (prompt.Exists() && prompt.Type != gjson.String) {
			return nil, retailFieldError{"image_history_shape", "result"}
		}
		data, err := base64.StdEncoding.DecodeString(result.Str)
		if err != nil || len(data) == 0 {
			return nil, retailFieldError{"image_history_encoding", "result"}
		}
		// 生成结果可能是 SVG。把源码当普通文本保留，不执行 XML，也不加载外部资源。
		if utf8.Valid(data) && bytes.HasPrefix(bytes.TrimSpace(data), []byte("<svg")) {
			return common.Marshal(map[string]string{"role": "assistant", "content": "Previous image generation result.\n" + prompt.Str + "\n" + string(data)})
		}
		_, format, err := decodeImageConfig(data)
		if err != nil || (format != "png" && format != "jpeg" && format != "webp") {
			return nil, retailFieldError{"image_history_format", "result"}
		}
		// Responses 用 user/input_image 承载输入图片。重建后的正文仍检查总大小、像素和出站一致性。
		return common.Marshal(retailCodexImageMessage(result.Str, format, "Previous image generation result.\n"+prompt.Str))
	case "tool_search_call", "tool_search_output", "mcp_call", "mcp_list_tools", "mcp_approval_request", "mcp_approval_response", "local_shell_call", "local_shell_call_output", "agent_message":
		// Codex 会回放工具搜索、MCP 和子代理的调用记录。价格守卫只认可计量的标准条目，
		// 这些类型若原样转发会被拒成 400 input.N.type，所以统一折成普通文字上下文。
		return retailCodexItemNote(item)
	default:
		return nil, nil
	}
}

// retailCodexImageMessage 把已校验的生成图片重建为可计量的 user 消息，文本与图片各占一个内容块。
func retailCodexImageMessage(encoded, format, text string) map[string]any {
	parts := []map[string]string{{"type": "input_text", "text": text}, {"type": "input_image", "image_url": "data:image/" + format + ";base64," + encoded}}
	return map[string]any{"role": "user", "content": parts}
}

// retailCodexNoteLimit 限制单条历史说明的字符数。同一会话会反复回放全部历史，说明过长会按轮次重复
// 放大体积并抬高 token 费用；这里的说明只是上下文线索，不需要保存完整载荷。
const retailCodexNoteLimit = 2000

// retailCodexItemNote 将已识别的 Codex 历史条目重建为普通 assistant 消息，供后续计量和转发。
// 工具调用只提取具名标量字段；子代理通过 input_text 交付结果，其余私有载荷留在客户端。
func retailCodexItemNote(item gjson.Result) (common.RawMessage, error) {
	kind := retailCodexScalarNote(item.Get("type"))
	if kind == "" {
		kind = "unknown"
	}
	note := kind
	switch kind {
	case "tool_search_call", "tool_search_output":
		// Codex 的调用把关键词放在 arguments.query，旧记录使用顶层 query。
		// 只读取这两个字符串叶子，参数对象和搜索结果可能包含本地私有数据。
		query := ""
		if kind == "tool_search_call" {
			query = retailCodexScalarNote(item.Get("arguments.query"))
		}
		if query == "" {
			query = retailCodexScalarNote(item.Get("query"))
		}
		if query != "" {
			note += " for " + query
		}
	case "agent_message":
		if text := retailCodexAgentText(item.Get("content")); text != "" {
			note = text
		}
	case "mcp_call", "mcp_list_tools", "mcp_approval_request", "local_shell_call":
		name := retailCodexScalarNote(item.Get("name"))
		if name == "" {
			name = retailCodexScalarNote(item.Get("server_label"))
		}
		if name != "" {
			note = kind + " " + name
		}
	}
	if kind == "mcp_approval_request" || kind == "mcp_approval_response" {
		if approved := item.Get("approve"); approved.Type == gjson.True {
			note += " approved by the user"
		} else if approved.Type == gjson.False {
			note += " rejected by the user"
		}
	}
	return common.Marshal(map[string]string{"role": "assistant", "content": "Earlier Codex " + kind + " record:\n" + note})
}

// retailCodexAgentText 按顺序提取子代理发给主代理的 input_text，返回空串时调用方只记录事件类型。
// 多段正文共用一个字符预算，避免完整复制长会话中的大段输出。
func retailCodexAgentText(content gjson.Result) string {
	if !content.IsArray() {
		// 历史上的无类型字符串或对象无法区分正文和私有载荷。
		return ""
	}
	var body []rune
	content.ForEach(func(_, part gjson.Result) bool {
		if part.Get("type").Str != "input_text" {
			return true
		}
		text := part.Get("text")
		if text.Type != gjson.String || text.Str == "" {
			return true
		}
		if len(body) > 0 {
			body = append(body, '\n')
		}
		for _, char := range text.Str {
			if len(body) >= retailCodexNoteLimit {
				// 遇到第一个放不下的字符才加省略号，恰好满额的完整结果不标记截断。
				body = append(body[:retailCodexNoteLimit], '…')
				return false
			}
			body = append(body, char)
		}
		return true
	})
	return string(body)
}

// retailCodexNoteFieldLimit 限制参与说明的单个字段长度（字节）。工具名、服务名由客户端提供，
// 不设上限时说明长度和内存占用都会随上游数据放大。
const retailCodexNoteFieldLimit = 256

// retailCodexScalarNote 只接受短字符串原文。对象和数组可能夹带文件内容、密钥或地址，一律不取。
func retailCodexScalarNote(value gjson.Result) string {
	if value.Type != gjson.String {
		return ""
	}
	text := value.Str
	if len(text) > retailCodexNoteFieldLimit {
		// 按 rune 边界截断，避免把多字节字符切成非法 UTF-8。
		text = text[:retailCodexNoteFieldLimit]
		for len(text) > 0 && !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
	}
	return strings.TrimSpace(text)
}
