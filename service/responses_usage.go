package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/tidwall/gjson"
)

// ResponsesUsageAccumulator owns the accounting facts for one Responses stream.
// HTTP SSE and WebSocket transports feed the same events into it, then settle
// Finish's usage through the normal text billing path, including interrupted
// streams. Observe and Finish must be called by the same stream owner.
type ResponsesUsageAccumulator struct {
	info              *relaycommon.RelayInfo
	usage             *dto.Usage
	outputText        strings.Builder
	imageCounter      relaycommon.ImageGenerationCallCounter
	imageCommitted    bool
	retailSearchIDs   map[string]struct{}
	started           bool
	finished          bool
	retailFinalCounts bool
}

func NewResponsesUsageAccumulator(info *relaycommon.RelayInfo) *ResponsesUsageAccumulator {
	return &ResponsesUsageAccumulator{info: info, usage: &dto.Usage{}}
}

// ObserveResponsesEffort records only an explicit provider value. Unknown or missing values
// must not overwrite a request-side setting or put arbitrary upstream strings into log metadata.
func ObserveResponsesEffort(info *relaycommon.RelayInfo, response *dto.OpenAIResponsesResponse) {
	if info == nil || response == nil || response.Reasoning == nil {
		return
	}
	switch value := response.Reasoning.Effort; value {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		info.ReportedReasoningEffort = value
	}
}

// Observe feeds one decoded stream event. raw is the same event's wire bytes;
// the vendor tool-usage reader runs on it once, at the terminal event.
func (a *ResponsesUsageAccumulator) Observe(event *dto.ResponsesStreamResponse, raw []byte) {
	if a == nil || event == nil || a.finished {
		return
	}
	if event.Response != nil {
		a.info.ObserveResponseModel(event.Response.Model)
	}
	a.started = true
	ObserveResponsesOutcome(a.info, event)
	switch event.Type {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		if event.Response != nil {
			ObserveResponsesEffort(a.info, event.Response)
			if a.info.RetailQuote != nil && event.Response.Usage != nil {
				// JSON 里的显式 0 与缺字段在 Go 结构里相同。只有终帧实报的两项都存在，才排除本地估算。
				u := gjson.GetBytes(raw, "response.usage")
				a.retailFinalCounts = u.Get("input_tokens").Type == gjson.Number && u.Get("output_tokens").Type == gjson.Number
			}
			ApplyResponsesUsage(a.usage, event.Response.Usage)
			if a.outputText.Len() == 0 {
				// Some upstreams carry the output only on the terminal event.
				a.outputText.WriteString(relayconvert.ExtractOutputTextFromResponses(event.Response))
			}
		}
		// Vendor counts are cumulative on the terminal event and replace the
		// web_search_call items counted from output_item.done.
		if event.Response != nil && a.info.RetailQuote != nil && a.info.RetailQuote.SearchLimit > 0 {
			// 部分渠道只在终帧报告工具调用；按调用 ID 与增量事件去重。
			for i := range event.Response.Output {
				a.observeRetailSearch(&event.Response.Output[i])
			}
		}
		a.info.ApplyVendorToolUsage(raw)
		if a.imageCommitted {
			return
		}
		// Images that completed before any terminal, failed ones included,
		// were delivered and stay billable; Observe still skips unfinished
		// image items.
		if event.Response != nil {
			for i := range event.Response.Output {
				a.imageCounter.Observe(&event.Response.Output[i], &i)
			}
		}
		a.imageCounter.Commit(a.info)
		a.imageCommitted = true
	case "response.output_text.delta", "response.function_call_arguments.delta",
		"response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.refusal.delta":
		// Every delta kind here is generated output that upstream bills as
		// output tokens, so all of them feed the missing-usage estimate.
		a.outputText.WriteString(event.Delta)
	case "response.web_search_call.completed":
		// 有的原生搜索流只用 completed 确认工具执行；与 output_item.done、终帧用同一 ID 去重。
		if event.ItemID != "" {
			a.observeRetailSearch(&dto.ResponsesOutput{Type: dto.BuildInCallWebSearchCall, ID: event.ItemID})
		}
	case dto.ResponsesOutputTypeItemDone:
		if event.Item == nil {
			return
		}
		if a.observeRetailSearch(event.Item) {
			return
		}
		switch event.Item.Type {
		case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
			a.info.CountBillableToolCall(event.Item.Type, event.Item.Name)
		case dto.ResponsesOutputTypeImageGenerationCall:
			if !a.imageCommitted {
				a.imageCounter.Observe(event.Item, event.OutputIndex)
			}
		}
	}
}

// observeRetailSearch 记录原生零售搜索的真实调用；重复事件不重复收费，缺少身份凭据时留待复核。
func (a *ResponsesUsageAccumulator) observeRetailSearch(item *dto.ResponsesOutput) bool {
	if item.Type != dto.BuildInCallWebSearchCall || a.info.RetailQuote == nil || a.info.RetailQuote.SearchLimit == 0 {
		return false
	}
	if a.info.RetailSearchUnverified || strings.TrimSpace(item.ID) == "" {
		// 已失去唯一身份时不能再累加，后续完整的 token 终帧也不能清除这项复核标记。
		a.info.RetailSearchUnverified = true
		return true
	}
	if _, seen := a.retailSearchIDs[item.ID]; !seen {
		if a.retailSearchIDs == nil {
			a.retailSearchIDs = make(map[string]struct{})
		}
		if len(a.retailSearchIDs) >= relaycommon.MaxBillableToolCallCount {
			// 达到系统可核算边界后只停止计量，客户端仍然可以收到后续回答。
			a.info.RetailSearchUnverified = true
		} else if a.info.RetailSearchByUsage || len(a.retailSearchIDs) <= a.info.RetailQuote.SearchLimit {
			a.retailSearchIDs[item.ID] = struct{}{}
			a.info.CountBillableToolCall(item.Type, "")
		}
	}
	return true
}

// Finish 返回本轮最终用量。零售确认的零值不补算；缺少凭据时旧统计仍可估算，但不能用于扣费。
func (a *ResponsesUsageAccumulator) Finish() *dto.Usage {
	if a.finished {
		return a.usage
	}
	a.finished = true
	// A final image item can already have reached the client before the stream
	// disconnects, so completed tool usage is retained even without a terminal.
	if !a.imageCommitted {
		a.imageCounter.Commit(a.info)
		a.imageCommitted = true
	}
	if a.info.RetailQuote != nil && a.usage.BillingUsage != nil {
		if a.retailFinalCounts && !a.usage.BillingUsage.Estimated {
			// 即使传输提前结束或输出为零，只要上游终帧有完整计数，就保留原始账单。
			return a.usage
		}
		// 不能把部分 usage 与本地 token 拼成一张看似完整的账单。
		a.usage.BillingUsage.Estimated = true
	}
	if a.usage.CompletionTokens == 0 {
		if output := a.outputText.String(); output != "" {
			a.usage.CompletionTokens = tokenkit.Count(a.info.GetUpstreamModelName(), output)
		}
	}
	// Upstream bills the prompt as soon as it starts generating, so a stream
	// that produced any event but no usage still owes its input tokens unless
	// upstream reported an explicit failure.
	billsPrompt := a.usage.CompletionTokens != 0 || (a.started && !a.info.StreamStatus.ResponseFailed())
	if a.usage.PromptTokens == 0 && billsPrompt {
		a.usage.PromptTokens = a.info.GetEstimatePromptTokens()
	}
	a.usage.TotalTokens = a.usage.PromptTokens + a.usage.CompletionTokens
	if a.usage.BillingUsage != nil {
		a.usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(a.usage.BillingUsage, a.usage.CompletionTokens)
	}
	return a.usage
}

// ObserveResponsesOutcome records the protocol outcome of one Responses event
// on the stream status for health classification. Only codes and types are
// kept; messages never leave the event.
func ObserveResponsesOutcome(info *relaycommon.RelayInfo, event *dto.ResponsesStreamResponse) {
	if info == nil || info.StreamStatus == nil || event == nil {
		return
	}
	var responseStatus string
	if event.Response != nil {
		_ = common.Unmarshal(event.Response.Status, &responseStatus)
	}
	switch {
	case event.Type == "error" || event.Type == "response.failed" || event.Type == "response.error" || responseStatus == "failed":
		code, errorType := event.Code, ""
		if event.Response != nil {
			if oaiErr := event.Response.GetOpenAIError(); oaiErr != nil {
				if oaiErr.Code != nil {
					code = fmt.Sprint(oaiErr.Code)
				}
				errorType = oaiErr.Type
			}
		}
		info.StreamStatus.MarkFailed(code, errorType, 0)
	case event.Type == "response.incomplete" || responseStatus == "incomplete":
		reason := ""
		if event.Response != nil && event.Response.IncompleteDetails != nil {
			reason = event.Response.IncompleteDetails.Reason
		}
		info.StreamStatus.MarkIncomplete(reason)
	case event.Type == "response.cancelled" || event.Type == "response.canceled" || responseStatus == "cancelled":
		info.StreamStatus.MarkCancelled()
	case event.Type == "response.completed" || event.Type == "response.done" || responseStatus == "completed":
		info.StreamStatus.MarkCompleted()
	}
}

func ApplyResponsesUsage(dst *dto.Usage, src *dto.Usage) {
	if dst == nil || src == nil {
		return
	}
	incoming := relayconvert.NormalizeResponsesUsage(src)
	if src.InputTokensDetails != nil {
		inputDetails := src.InputTokensDetails.Clone()
		incoming.InputTokensDetails = &inputDetails
	}
	if src.OutputTokensDetails != nil {
		incoming.CompletionTokenDetails = *src.OutputTokensDetails
	}
	incoming.PromptCacheHitTokens = src.PromptCacheHitTokens
	dto.MergeUsageNonZero(dst, incoming)
	outputDetails := dst.CompletionTokenDetails
	if outputDetails != (dto.OutputTokenDetails{}) {
		dst.OutputTokensDetails = &outputDetails
	}
}
