package openai

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// retailSerialToolTurn 只服务于无法执行 parallel_tool_calls:false 的线路。
// Codex 会在 output_item.done 时启动本机工具，因此第一项调用也必须等到确认本轮总数后才能交付。
type retailSerialToolTurn struct {
	callID   string
	position int64
	done     bool
	pending  []string
	bytes    int
}

var errRetailSerialTools = errors.New("supplier did not deliver a verifiable single client tool call")

const retailSerialToolErrorFrame = `{"type":"error","code":"retail_serial_tool_conflict","message":"Could not verify single-tool execution on the selected route."}`

// observeItem 核对调用在各事件中的关联和位置。同一调用的快照可以重复，可执行的 done 事件只能出现一次。
func (turn *retailSerialToolTurn) observeItem(item gjson.Result, position int64, done bool) error {
	switch item.Get("type").Str {
	case "message", "reasoning", "compaction":
		return nil
	case "tool_search_call":
		if item.Get("execution").Str != "client" {
			return errRetailSerialTools
		}
	case "custom_tool_call", "function_call":
	default:
		return errRetailSerialTools
	}
	callID := item.Get("call_id").Str
	if callID == "" || position < 0 || (turn.callID != "" && (turn.callID != callID || turn.position != position)) || (done && turn.done) {
		return errRetailSerialTools
	}
	turn.callID, turn.position = callID, position
	turn.done = turn.done || done
	return nil
}

// observeOutput 同时检查普通 JSON 与流式快照的整个 output，覆盖供应商只发送终帧的情形。
func (turn *retailSerialToolTurn) observeOutput(output gjson.Result) error {
	if output.Exists() && !output.IsArray() {
		return errRetailSerialTools
	}
	for position, item := range output.Array() {
		if err := turn.observeItem(item, int64(position), false); err != nil {
			return err
		}
	}
	return nil
}

// release 核对单帧，返回调用方是否应立即交付这一帧。普通文本照常流式转发；
// 从第一条工具事件起限量暂存后续原帧，确认后按原顺序交付，避免失败重试重复执行本地动作。
func (turn *retailSerialToolTurn) release(c *gin.Context, kind, data string) (bool, error) {
	event := gjson.Parse(data)
	if item := event.Get("item"); item.Exists() {
		position := event.Get("output_index")
		if position.Type != gjson.Number && item.Get("call_id").Exists() {
			return false, errRetailSerialTools
		}
		if err := turn.observeItem(item, position.Int(), kind == "response.output_item.done"); err != nil {
			return false, err
		}
	}
	if err := turn.observeOutput(event.Get("response.output")); err != nil {
		return false, err
	}
	switch kind {
	case "error", "response.failed", "response.cancelled", "response.canceled", "response.incomplete":
		turn.pending = nil
		return true, nil
	case "response.completed", "response.done":
		// 解绑后只交付一次。写到一半断开时不能重放之前的本地工具，也不应再发协议冲突帧。
		pending := turn.pending
		turn.pending = nil
		for _, frame := range pending {
			if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: gjson.Get(frame, "type").Str}, frame); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	if turn.callID == "" && turn.pending == nil && !strings.HasPrefix(kind, "response.function_call_arguments.") && !strings.HasPrefix(kind, "response.custom_tool_call_input.") && !strings.HasPrefix(kind, "response.tool_search_call.") {
		return true, nil
	}
	// 一个超长工具参数流不能无限占用内存。超限时所有待执行的调用仍在本地缓冲中。
	if len(turn.pending) >= 8192 || len(data) > 8<<20-turn.bytes {
		return false, errRetailSerialTools
	}
	turn.pending = append(turn.pending, data)
	turn.bytes += len(data)
	return false, nil
}
