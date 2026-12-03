package openai

import (
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type retailSearchCall struct {
	index     int // -1 表示只见过 ID，上游尚未给出位置。
	completed bool
}

// retailSearchStream 只属于一次上游 Responses 请求。输出位置可以补全已知 ID，不能单独证明一次搜索。
type retailSearchStream struct {
	limit        int // 0 表示只核实计量；显式上限仍在转发前执行。
	responseID   string
	highestIndex int // 已观察到的最大位置；稀疏增量不能用槽位个数推断最终清单的完整性。
	calls        map[string]retailSearchCall
	slots        map[int]string // 空字符串标识此位置属于非搜索输出。
}

type retailSearchIssue struct {
	reason string
	hasID  bool
}

// inspect 在转发前核对调用，把可证实的缺失 ID 同时补进原始帧和计费 DTO，保留供应商扩展字段。
func (stream *retailSearchStream) inspect(event *dto.ResponsesStreamResponse, data *string) *retailSearchIssue {
	if event.Type == "" {
		return &retailSearchIssue{reason: "malformed_event"}
	}
	// 标准响应在 response.id 携带身份；部分渠道在增量帧附带 response_id。两处都不能跨回复借用槽位。
	responseID := gjson.Get(*data, "response_id")
	if responseID.Exists() && responseID.Type != gjson.String && responseID.Type != gjson.Null {
		return &retailSearchIssue{reason: "invalid_response_id"}
	}
	id := responseID.Str
	if event.Response != nil && event.Response.ID != "" {
		if id != "" && id != event.Response.ID {
			return &retailSearchIssue{reason: "response_id_changed"}
		}
		id = event.Response.ID
	}
	if id != "" {
		if stream.responseID != "" && stream.responseID != id {
			return &retailSearchIssue{reason: "response_id_changed"}
		}
		stream.responseID = id
	}
	if event.Item != nil {
		if issue := stream.observeItem(event.Item, event.OutputIndex, "item.id", data, event.Type == dto.ResponsesOutputTypeItemDone); issue != nil {
			return issue
		}
		if event.Item.Type == dto.BuildInCallWebSearchCall && event.ItemID != "" && event.ItemID != event.Item.ID {
			return &retailSearchIssue{reason: "conflicting_call_id", hasID: true}
		}
	}
	if strings.HasPrefix(event.Type, "response.web_search_call.") {
		if issue := stream.resolve(&event.ItemID, event.OutputIndex, "item_id", data, event.Type == "response.web_search_call.completed"); issue != nil {
			return issue
		}
	}
	terminal := isRetailSearchTerminal(event.Type)
	if event.Response != nil {
		// 有的终帧只重报最后几个输出。短清单的下标不是原 output_index，只能凭显式 ID 对账。
		// 显式上限沿用严格的位置核对；完整清单仍可依原槽位修复缺失 ID。
		partial := stream.limit == 0 && terminal && (len(event.Response.Output) <= stream.highestIndex || len(event.Response.Output) < len(stream.calls))
		for index := range event.Response.Output {
			item := &event.Response.Output[index]
			position := &index
			if partial {
				position = nil
			}
			if issue := stream.observeItem(item, position, "response.output."+strconv.Itoa(index)+".id", data, terminal); issue != nil {
				return issue
			}
		}
	}
	if terminal && stream.hasPendingCalls() {
		return &retailSearchIssue{reason: "search_completion_missing", hasID: true}
	}
	return nil
}

// isRetailSearchTerminal 识别含最终工具清单的 Responses 终帧，也用于停止转发终帧后的数据。
func isRetailSearchTerminal(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	}
	return false
}

// hasPendingCalls 区分仅开始的工具和已确认的执行；终帧可省略已经收到完成事件的项目。
func (stream *retailSearchStream) hasPendingCalls() bool {
	for _, call := range stream.calls {
		if !call.completed {
			return true
		}
	}
	return false
}

// observeItem 校验输出槽位的类型，防止搜索借用消息或其他工具占用的位置。
func (stream *retailSearchStream) observeItem(item *dto.ResponsesOutput, index *int, path string, data *string, done bool) *retailSearchIssue {
	if item.Type == dto.BuildInCallWebSearchCall {
		if done && item.Status != "" && item.Status != "completed" {
			// done 与项目自身的状态矛盾时，早先的完成事件也不能代替最终凭据。
			return &retailSearchIssue{reason: "search_status_unverified", hasID: item.ID != ""}
		}
		return stream.resolve(&item.ID, index, path, data, done)
	}
	if _, known := stream.calls[item.ID]; known || index != nil && stream.slots[*index] != "" {
		return &retailSearchIssue{reason: "conflicting_output", hasID: item.ID != ""}
	}
	if index != nil {
		if _, known := stream.slots[*index]; !known && stream.limit == 0 && len(stream.slots) >= relaycommon.MaxBillableToolCallCount {
			// 上游非搜索项目同样会占槽；只停止自动核算，不限制回答的长度。
			return &retailSearchIssue{reason: "meter_capacity"}
		}
		stream.highestIndex = max(stream.highestIndex, *index)
		stream.slots[*index] = ""
	}
	return nil
}

// resolve 建立一对一的位置和搜索 ID 绑定。不同 ID 消耗独立预算；仅当已有绑定唯一时才修复缺失字段。
func (stream *retailSearchStream) resolve(id *string, index *int, path string, data *string, done bool) *retailSearchIssue {
	position := -1
	if index != nil {
		position = *index
		if position < 0 {
			return &retailSearchIssue{reason: "invalid_output_index", hasID: *id != ""}
		}
	}
	boundID, occupied := stream.slots[position]
	if *id == "" {
		if position < 0 || !occupied || boundID == "" {
			return &retailSearchIssue{reason: "missing_call_id"}
		}
		patched, err := sjson.Set(*data, path, boundID)
		if err != nil {
			return &retailSearchIssue{reason: "unrepairable_event"}
		}
		*id, *data = boundID, patched
	}
	call, known := stream.calls[*id]
	if strings.TrimSpace(*id) == "" || occupied && boundID != *id || known && position >= 0 && call.index >= 0 && position != call.index {
		return &retailSearchIssue{reason: "conflicting_call_id", hasID: true}
	}
	if !known {
		if stream.limit > 0 && len(stream.calls) >= stream.limit {
			return &retailSearchIssue{reason: "max_tool_calls", hasID: true}
		}
		if len(stream.calls) >= relaycommon.MaxBillableToolCallCount {
			return &retailSearchIssue{reason: "meter_capacity", hasID: true}
		}
		call.index = -1
	}
	if position >= 0 {
		stream.highestIndex = max(stream.highestIndex, position)
		call.index, stream.slots[position] = position, *id
	}
	call.completed = call.completed || done
	stream.calls[*id] = call
	return nil
}

// diagnostic 仅记录网关识别的事件类型和计数。上游事件名、调用 ID 及搜索内容均不直接写入日志。
func (issue *retailSearchIssue) diagnostic(eventType string, seen, limit int) error {
	switch eventType {
	case "response.created", "response.in_progress", "response.output_item.added", "response.output_item.done",
		"response.web_search_call.in_progress", "response.web_search_call.searching", "response.web_search_call.completed",
		"response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "stream_end":
	default:
		eventType = "other"
	}
	return errors.New(common.LogText("retail search stopped: reason=%s event=%s has_call_id=%t accepted_calls=%d limit=%d", issue.reason, eventType, issue.hasID, seen, limit))
}

// sendIncomplete 结束已开始的客户端响应；本地中止不携带上游用量，不触发结算或回复归属登记。
func (stream *retailSearchStream) sendIncomplete(ctx *gin.Context, info *relaycommon.RelayInfo, issue *retailSearchIssue, sequence int) error {
	reason := "retail_search_usage_unverified"
	if issue.reason == "max_tool_calls" {
		reason = issue.reason
	}
	responseID := stream.responseID
	if responseID == "" {
		// 有的供应商在 response.created 之前就发送工具事件。该本地 ID 仅供客户端关联终帧。
		responseID = "resp_" + ctx.GetString(common.RequestIdKey)
	}
	event := dto.ResponsesStreamResponse{
		Type: "response.incomplete", SequenceNumber: &sequence,
		Response: &dto.OpenAIResponsesResponse{
			ID: responseID, Object: "response", Status: common.RawMessage(`"incomplete"`),
			Model: info.OriginModelName, CreatedAt: dto.IntValue(info.StartTime.Unix()),
			Output: []dto.ResponsesOutput{}, IncompleteDetails: &dto.IncompleteDetails{Reason: reason},
		},
	}
	payload, err := common.Marshal(event)
	if err != nil {
		return err
	}
	return helper.ResponseChunkData(ctx, event, string(payload))
}
