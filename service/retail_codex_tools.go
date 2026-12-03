package service

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

const retailCodexLiteHeader = "X-OpenAI-Internal-Codex-Responses-Lite"

// retailDiscoverySignature 冻结本轮工具目录以及按顺序回放的原生发现记录。
// 只比较会影响工具派发的内容，允许供应商适配器照常改写模型名、指令和预算。
func retailDiscoverySignature(raw []byte) ([sha256.Size]byte, error) {
	body := gjson.ParseBytes(raw)
	parts := []common.RawMessage{common.RawMessage(body.Get("tools").Raw)}
	for _, item := range body.Get("input").Array() {
		switch item.Get("type").Str {
		case "tool_search_call", "tool_search_output":
			parts = append(parts, common.RawMessage(item.Raw))
		}
	}
	// 保留有序数组和 Schema 数字原文。对象字段可以被适配器重排，只对比排序后的副本，不改实际出站字节。
	data, err := common.Marshal(parts)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	canonical := gjson.GetBytes(data, `@pretty:{"sortKeys":true,"indent":"","width":0}`)
	return sha256.Sum256([]byte(canonical.Raw)), nil
}

// retailClientToolField 返回客户端工具定义中不受支持的字段路径。工具发现和顶层目录共用
// 同一套命名空间约束，避免把需要服务端执行和单独计价的工具藏在发现结果中。
func retailClientToolField(tool gjson.Result) string {
	switch tool.Get("type").Str {
	case "function", "custom":
		if strings.TrimSpace(tool.Get("name").Str) == "" {
			return "name"
		}
	case "namespace":
		if strings.TrimSpace(tool.Get("name").Str) == "" {
			return "name"
		}
		members := tool.Get("tools")
		if !members.IsArray() || len(members.Array()) == 0 {
			return "tools"
		}
		for index, member := range members.Array() {
			if !slices.Contains([]string{"function", "custom"}, member.Get("type").Str) {
				return fmt.Sprintf("tools.%d.type", index)
			}
			if strings.TrimSpace(member.Get("name").Str) == "" {
				return fmt.Sprintf("tools.%d.name", index)
			}
		}
	default:
		return "type"
	}
	return ""
}

// retailClientOnlyCatalog 判断目录是否只包含由 Codex 自己执行的操作。
// 托管工具可能已经在供应商处执行，网关不能通过过滤返回帧来约束它们。
func retailClientOnlyCatalog(tools gjson.Result) bool {
	if !tools.IsArray() || tools.Get("#").Int() == 0 {
		return false
	}
	for _, tool := range tools.Array() {
		if tool.Get("type").Str == "tool_search" && tool.Get("execution").Str == "client" {
			continue
		}
		if retailClientToolField(tool) != "" {
			return false
		}
	}
	return true
}

// retailDiscoveredTool 只转发 Codex 公开的定义字段，保留用户 JSON Schema 的原始数字和属性名。
// 调用方已经校验过命名空间的成员类型，因此递归只会再进入一层。
func retailDiscoveredTool(tool gjson.Result) map[string]any {
	kind := tool.Get("type").Str
	result := map[string]any{"type": kind, "name": tool.Get("name").Str}
	if description := tool.Get("description"); description.Type == gjson.String {
		result["description"] = description.Str
	}
	if kind == "namespace" {
		var members []map[string]any
		for _, member := range tool.Get("tools").Array() {
			members = append(members, retailDiscoveredTool(member))
		}
		result["tools"] = members
		return result
	}
	fields := []string{"parameters", "strict", "defer_loading"}
	if kind == "custom" {
		fields = []string{"format", "defer_loading"}
	}
	for _, field := range fields {
		if value := tool.Get(field); value.Exists() {
			result[field] = common.RawMessage(value.Raw)
		}
	}
	return result
}

// retailClientSearchReplay 重建 Codex 原生工具发现的调用和结果。调用由客户端执行，
// 下一轮通过 call_id 和公开的工具定义继续；私有执行元数据不进入供应商请求。
func retailClientSearchReplay(item gjson.Result) (common.RawMessage, error) {
	callID := item.Get("call_id")
	if strings.TrimSpace(callID.Str) == "" {
		return nil, retailFieldError{"tool_search_call_id", "call_id"}
	}
	kind := item.Get("type").Str
	normalized := map[string]any{"type": kind, "execution": "client", "call_id": callID.Str}
	for _, field := range []string{"id", "status"} {
		if scalar := item.Get(field); scalar.Type == gjson.String {
			normalized[field] = scalar.Str
		}
	}
	if kind == "tool_search_call" {
		arguments := item.Get("arguments")
		query := arguments.Get("query")
		if !arguments.IsObject() || query.Type != gjson.String {
			return nil, retailFieldError{"tool_search_arguments", "arguments.query"}
		}
		// Codex 的原生查找参数只有 query 和可选的整数 limit。旧客户端可能在同一对象中存放私有字段。
		public := map[string]any{"query": query.Str}
		if limit := arguments.Get("limit"); limit.Type != gjson.Null {
			count, err := strconv.ParseUint(limit.Raw, 10, 64)
			if limit.Type != gjson.Number || err != nil {
				return nil, retailFieldError{"tool_search_arguments", "arguments.limit"}
			}
			public["limit"] = count
		}
		normalized["arguments"] = public
	} else {
		tools := item.Get("tools")
		if !tools.IsArray() {
			return nil, retailFieldError{"tool_search_result", "tools"}
		}
		if item.Get("status").Str != "completed" {
			return nil, retailFieldError{"tool_search_result", "status"}
		}
		definitions := make([]map[string]any, 0, tools.Get("#").Int())
		for index, tool := range tools.Array() {
			if field := retailClientToolField(tool); field != "" {
				return nil, retailFieldError{"unsupported_tool", fmt.Sprintf("tools.%d.%s", index, field)}
			}
			definitions = append(definitions, retailDiscoveredTool(tool))
		}
		normalized["tools"] = definitions
	}
	return common.Marshal(normalized)
}
