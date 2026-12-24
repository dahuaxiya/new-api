package openai

import (
	"errors"
	"fmt"
	"github.com/tidwall/gjson"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
)

// OaiResponsesHandler 转发完整 Responses 响应；商业请求缺失实报用量时不按工具附加价收费。
func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	// A buffered HTTP 200 can carry a terminal failure and its own invoice, just like SSE.
	// Forward that terminal once so retries cannot bill the same client request twice.
	status := gjson.ParseBytes(responsesResponse.Status).String()
	terminalFailure := info.RetailQuote != nil && info.RetailQuote.ActualTextUsage && (status == "failed" || status == "incomplete" || status == "cancelled" || status == "canceled")
	if terminalFailure {
		info.StreamStatus = relaycommon.NewStreamStatus()
		service.ObserveResponsesOutcome(info, &dto.ResponsesStreamResponse{Type: "response." + status, Response: &responsesResponse})
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		if raw := responsesResponse.Usage; raw != nil {
			wire := gjson.GetBytes(responseBody, "usage")
			if wire.Get("input_tokens").Type != gjson.Number || wire.Get("output_tokens").Type != gjson.Number {
				c.Set("retail_metering_unverified", true)
			} else {
				raw.BillingUsage = dto.NewOpenAIResponsesBillingUsage(raw)
			}
		}
	}
	if oaiError := responsesResponse.GetOpenAIError(); !terminalFailure && oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	service.ObserveResponsesEffort(info, &responsesResponse)
	if c.GetBool("retail_serial_client_tools") {
		var turn retailSerialToolTurn
		if err := turn.observeOutput(gjson.GetBytes(responseBody, "output")); err != nil {
			return nil, types.NewOpenAIError(err, "retail_serial_tool_conflict", http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	if limit := c.GetInt("retail_search_stream_limit"); limit > 0 {
		// 完整响应每个输出只有一个槽位；没有增量绑定可以补 ID。同一 ID 占用两个槽位也不能按一次结算。
		seen := make(map[string]struct{})
		for _, item := range responsesResponse.Output {
			if item.Type != dto.BuildInCallWebSearchCall {
				continue
			}
			if _, duplicate := seen[item.ID]; duplicate || strings.TrimSpace(item.ID) == "" || len(seen) >= limit {
				return nil, types.NewOpenAIError(fmt.Errorf("search usage exceeded the quoted limit or lacks a call ID"), "retail_search_usage_unverified", http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
			seen[item.ID] = struct{}{}
		}
	}
	info.ObserveResponseModel(responsesResponse.Model)
	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", responsesResponse.CreatedAt)

	// 写入前记录归属，客户端收到回复即可用该 ID 续接。
	// 上游明确返回 store:false 时不能只凭成功状态登记可续接的 ID。
	if gjson.ParseBytes(responsesResponse.Status).String() == "completed" {
		service.RememberRetailResponse(c, responsesResponse.ID, gjson.ParseBytes(responseBody))
	}
	service.IOCopyBytesGracefully(c, resp, responseBody)

	// compute usage
	usage := &dto.Usage{}
	service.ApplyResponsesUsage(usage, responsesResponse.Usage)
	if c.GetBool("retail_request") && !dto.HasOpenAIUsageTokens(responsesResponse.Usage) {
		// 空 usage 不能证明采购或消费量，工具调用计数也不能替代上游用量凭据。
		common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
	}
	// JSON 没有增量绑定：未设上限的搜索只能用终包中有身份、已执行的项目结算。
	var searchIDs map[string]struct{}
	for _, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			if info.RetailSearchByUsage {
				if info.RetailSearchUnverified || strings.TrimSpace(output.ID) == "" || output.Status != "" && output.Status != "completed" {
					info.RetailSearchUnverified = true
					continue
				}
				if searchIDs == nil {
					searchIDs = make(map[string]struct{})
				}
				if _, seen := searchIDs[output.ID]; seen {
					continue
				}
				if len(searchIDs) >= relaycommon.MaxBillableToolCallCount {
					info.RetailSearchUnverified = true
					continue
				}
				searchIDs[output.ID] = struct{}{}
			}
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)
	if info.RetailSearchByUsage && info.ResponsesUsageInfo != nil {
		// 供应商汇总与可去重的调用清单不符时，不能任意挑一个扣款。
		if tool := info.BuiltInTools[dto.BuildInToolWebSearch]; tool == nil || tool.CallCount != len(searchIDs) {
			info.RetailSearchUnverified = true
		}
	}

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range responsesResponse.Output {
		imageCounter.Observe(&responsesResponse.Output[i], &i)
	}
	imageCounter.Commit(info)

	return usage, nil
}

// retailProgressUsage 保存同一条 Responses 流里上游实报的累计用量，只在没有最终用量时使用。
// 不跨请求缓存，不从文本、HTTP 状态或预留金额推算客户消费。
type retailProgressUsage struct {
	id       string
	usage    *dto.Usage
	unusable bool
}

// observe 只接受纯文本进度帧内能独立定价的计数；重复帧覆盖，不累加。
// 有最终用量、回复归属冲突或用量倒退时，不再拿旧快照替代最终账单。
func (p *retailProgressUsage) observe(event *dto.ResponsesStreamResponse, raw string) {
	r := event.Response
	if p.unusable || r == nil {
		return
	}
	if r.ID != "" {
		if p.id != "" && p.id != r.ID {
			p.unusable = true
			return
		}
		p.id = r.ID
	}
	if r.Usage == nil {
		return
	}
	switch event.Type {
	case "response.completed", "response.done", "response.incomplete", "response.failed", "response.cancelled", "response.canceled":
		// 即使终帧只给出部分字段，也不能用更早的数字掩盖它；由原结算路径处理。
		p.unusable = true
		return
	case "response.in_progress":
	default:
		return
	}
	u := r.Usage
	wire := gjson.Get(raw, "response.usage")
	// DTO 的零值不能区分“缓存为零”和“未报告缓存”。缺少拆分时按普通输入扣会多收。
	if r.ID == "" || wire.Get("input_tokens").Type != gjson.Number || wire.Get("output_tokens").Type != gjson.Number ||
		wire.Get("input_tokens_details.cached_tokens").Type != gjson.Number || u.InputTokensDetails == nil ||
		u.InputTokens < 0 || u.OutputTokens < 0 || u.InputTokens > 2_000_000 || u.OutputTokens > 2_000_000 ||
		u.InputTokensDetails.CachedTokens < 0 || u.InputTokensDetails.CachedTokens > u.InputTokens {
		p.unusable = true
		return
	}
	if total := wire.Get("total_tokens"); total.Exists() && (total.Type != gjson.Number || u.TotalTokens != u.InputTokens+u.OutputTokens) {
		p.unusable = true
		return
	}
	// 此回退只处理已知的文本及缓存读；音频、图片、缓存写和不认识的计费字段留待复核。
	for key := range wire.Map() {
		switch key {
		case "input_tokens", "output_tokens", "total_tokens", "input_tokens_details", "output_tokens_details":
		default:
			p.unusable = true
			return
		}
	}
	for key := range wire.Get("input_tokens_details").Map() {
		if key != "cached_tokens" {
			p.unusable = true
			return
		}
	}
	for key, value := range wire.Get("output_tokens_details").Map() {
		if key != "reasoning_tokens" || value.Type != gjson.Number || value.Int() < 0 || value.Int() > int64(u.OutputTokens) {
			p.unusable = true
			return
		}
	}
	if prev := p.usage; prev != nil && (prev.InputTokens != u.InputTokens || prev.InputTokensDetails.CachedTokens != u.InputTokensDetails.CachedTokens || prev.OutputTokens > u.OutputTokens) {
		p.unusable = true
		return
	}
	// 全零通常是进度占位；它本身不能把预留核销成零元。
	if u.InputTokens+u.OutputTokens > 0 {
		p.usage = u
	}
}

// OaiResponsesStreamHandler 转发原生 SSE，分别记录上游用量与终帧交付结果。
// 显式搜索上限约束交付；未设上限的搜索只核对用量，不截断回答。
func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := service.NewResponsesUsageAccumulator(info)
	limit := c.GetInt("retail_search_stream_limit")
	q := info.RetailQuote
	if info.RetailSearchByUsage {
		limit = 0
	} else if q != nil && q.SearchLimit > 0 {
		// 显式上限仍发给上游；即使供货方未执行该上限，也不能把超出本次预留的调用交给客户。
		limit = q.SearchLimit
	}
	var search *retailSearchStream
	if limit > 0 || info.RetailSearchByUsage {
		search = &retailSearchStream{limit: limit, calls: make(map[string]retailSearchCall), slots: make(map[int]string)}
	}
	nextSequence := 0
	var rejected bool
	var partialSearch bool
	serial := c.GetBool("retail_serial_client_tools")
	var serialTurn retailSerialToolTurn
	// 文本进度和按次搜索各自计量；图片、硬上限工具及混合媒体仍需各自的完整凭据。
	trackProgress := c.GetBool("retail_request") && q != nil && (q.Model.Kind == "text" || q.Model.Kind == "") && (q.SearchLimit == 0 || info.RetailSearchByUsage) && q.ImageToolLimit == 0 && !service.HasStudioVision(c.Request)
	var progress retailProgressUsage

	helper.EnableResponsesWriteBudget(c)
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		var issue *retailSearchIssue
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			progress.unusable = true
			if search == nil || info.RetailSearchByUsage && serial {
				logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
				if serial {
					// 无法检查串行约束，不能释放已缓存的客户端工具；保持原线路的错误语义。
					rejected = true
					sr.Error(helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "error"}, retailSerialToolErrorFrame))
					sr.Stop(errRetailSerialTools)
					return
				}
				sr.Error(err)
				return
			}
			issue = &retailSearchIssue{reason: "malformed_event"}
		} else if search != nil && info.RetailSearchUnverified && partialSearch {
			// 坏帧之前已确认的搜索可以独立使用；之后若又出现计量数据，不能跨越缺口把两段账单拼在一起。
			if streamResponse.Item != nil || strings.HasPrefix(streamResponse.Type, "response.web_search_call.") || streamResponse.Response != nil && (streamResponse.Response.Usage != nil || len(streamResponse.Response.Output) > 0 || streamResponse.Response.ID != "" && streamResponse.Response.ID != search.responseID) {
				partialSearch = false
			}
		} else if search != nil && !info.RetailSearchUnverified {
			issue = search.inspect(&streamResponse, &data)
			if streamResponse.SequenceNumber != nil {
				nextSequence = max(nextSequence, *streamResponse.SequenceNumber)
			}
		}
		if issue != nil && info.RetailSearchByUsage {
			// 仅缺终帧或无法解码的新帧不推翻此前的完成事件。身份冲突则不能使用这份计数。
			if !info.RetailSearchUnverified {
				partialSearch = issue.reason == "malformed_event" || issue.reason == "search_completion_missing"
			}
			// 身份无法确认时，不能借用旧槽位继续补 ID，也不能让账单问题截断一条有效回答。
			if !info.RetailSearchUnverified {
				logger.LogWarn(c, common.LogText("retail search metering unverified: reason=%s", issue.reason))
			}
			info.RetailSearchUnverified = true
			if issue.reason == "malformed_event" {
				// 无法解码的帧不能发送给客户端；仍等待上游自己的正文和协议终帧。
				return
			}
		} else if issue != nil {
			// Codex 会重试顶层 error。发送一个明确的未完成终帧，只给客户端，不作为上游用量或可续接回复。
			rejected = true
			_ = resp.Body.Close()
			sr.Error(search.sendIncomplete(c, info, issue, nextSequence))
			reason := issue.diagnostic(streamResponse.Type, len(search.calls), limit)
			logger.LogWarn(c, reason.Error())
			sr.Stop(reason)
			return
		}
		if search != nil && nextSequence < math.MaxInt {
			nextSequence++
		}
		deliver := true
		var deliveryErr error
		if serial {
			deliver, deliveryErr = serialTurn.release(c, streamResponse.Type, data)
			if errors.Is(deliveryErr, errRetailSerialTools) {
				rejected = true
				sr.Error(helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "error"}, retailSerialToolErrorFrame))
				sr.Stop(deliveryErr)
				return
			}
		}
		if trackProgress {
			progress.observe(&streamResponse, data)
		}
		if streamResponse.Response != nil {
			data = string(rewriteSGLangResponsesCreatedAt(info, []byte(data), "response.created_at", streamResponse.Response.CreatedAt))
			if c.GetBool("retail_request") && streamResponse.Response.Usage != nil {
				// 原始 Responses usage 不一定携带内部快照；在补算前保存，供 Finish 标记估算。
				streamResponse.Response.Usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(streamResponse.Response.Usage)
				if !trackProgress && streamResponse.Type != "response.in_progress" {
					wire := gjson.Get(data, "response.usage")
					if wire.Get("input_tokens").Type != gjson.Number || wire.Get("output_tokens").Type != gjson.Number {
						c.Set("retail_metering_unverified", true)
					}
				}
			}
		}
		// 已收到的供应商凭据独立于客户端写入是否成功。保留原有实报计量，
		// 但不能把写失败记成成功交付，也不能让失败的回复获得续聊授权。
		accumulator.Observe(&streamResponse, common.StringToByteSlice(data))
		if deliveryErr == nil && deliver {
			deliveryErr = helper.ResponseChunkData(c, streamResponse, data)
		}
		if deliveryErr != nil {
			sr.Stop(deliveryErr)
			return
		}
		if !deliver {
			return
		}
		completed := (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") &&
			streamResponse.Response != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted)
		if completed && streamResponse.Type == "response.completed" && !info.RetailSearchUnverified {
			service.RememberRetailResponse(c, streamResponse.Response.ID, gjson.Get(data, "response"))
		}
		if completed || search != nil && isRetailSearchTerminal(streamResponse.Type) {
			// 不等上游关 TCP。搜索仍只交付一次既有终帧，失败或不完整的结果不会改记为完成。
			sr.Done()
		}
	})

	if serial && !rejected && len(serialTurn.pending) > 0 {
		// 断流时没有机会证明只产生一个调用。不能把已缓冲的本机操作当成成功交付。
		rejected = true
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "error"}, retailSerialToolErrorFrame); err != nil {
			info.StreamStatus.RecordError(err.Error())
		}
	}
	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	info.StreamStatus.RequireTerminal()
	usage := accumulator.Finish()
	if trackProgress && !rejected && !progress.unusable && progress.usage != nil && info.StreamStatus.ResponseOutcome() != string(relaycommon.ResponseOutcomeCompleted) {
		// 使用完整的一帧，不与 Finish 为旧计费估算的字段拼接。仍由冻结报价和钱包既有事务结算一次。
		usage = &dto.Usage{}
		service.ApplyResponsesUsage(usage, progress.usage)
		usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(progress.usage)
		c.Set("retail_progress_usage", true)
	}
	// 分开记录交付拒绝和计量不完整；已验证的搜索结果不能被尚未完成的其他搜索覆盖。
	deliveryRejected := rejected
	if search != nil && !rejected && !info.RetailSearchUnverified {
		pending := search.hasPendingCalls()
		rejected = pending || info.ResponsesUsageInfo == nil
		if !rejected {
			tool := info.BuiltInTools[dto.BuildInToolWebSearch]
			rejected = tool == nil || tool.CallCount != len(search.calls)
		}
		if rejected {
			issue := retailSearchIssue{reason: "meter_count_mismatch", hasID: len(search.calls) > 0}
			if pending {
				partialSearch = true
				issue.reason = "search_completion_missing"
				// EOF 或 [DONE] 也可能只留下搜索开始帧。只在客户端仍连接且没有协议终帧时告知它用量待核。
				outcome := info.StreamStatus.OutcomeSnapshot()
				if !info.RetailSearchByUsage && outcome.Response == relaycommon.ResponseOutcomeUnknown && (outcome.EndReason == relaycommon.StreamEndReasonEOF || outcome.EndReason == relaycommon.StreamEndReasonDone) && c.Request.Context().Err() == nil {
					if err := search.sendIncomplete(c, info, &issue, nextSequence); err != nil {
						info.StreamStatus.RecordError(err.Error())
					}
				}
			}
			if info.RetailSearchByUsage {
				info.RetailSearchUnverified = true
				logger.LogWarn(c, common.LogText("retail search metering unverified: reason=%s", issue.reason))
			} else {
				logger.LogWarn(c, issue.diagnostic("stream_end", len(search.calls), limit).Error())
			}
		}
	}
	if !deliveryRejected && partialSearch && info.RetailSearchByUsage && info.RetailSearchUnverified && search != nil && (info.StreamStatus.ResponseOutcome() != string(relaycommon.ResponseOutcomeCompleted) || usage.BillingUsage != nil && !usage.BillingUsage.Estimated) {
		// 只对已经结束的异常流使用逐 ID 完成数；预留上限和供应商汇总都不代表已完成。
		count := 0
		for _, call := range search.calls {
			if call.completed {
				count++
			}
		}
		if info.ResponsesUsageInfo != nil && info.BuiltInTools[dto.BuildInToolWebSearch] != nil {
			info.SetBillableToolCount(dto.BuildInToolWebSearch, count)
		}
		c.Set("retail_confirmed_partial_search", count)
		rejected = false
	}
	// An unparseable meter or ambiguous tool count is not evidence of zero usage.
	if rejected || progress.unusable && (usage.BillingUsage == nil || usage.BillingUsage.Estimated) {
		c.Set("retail_metering_unverified", true)
	}
	if rejected || c.GetBool("retail_request") && (usage.BillingUsage == nil || usage.BillingUsage.Estimated) {
		// Finish 为旧计费补算 token，但商业钱包只能依据上游明确返回的用量结算。
		common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
	}
	return usage, nil
}

func rewriteSGLangResponsesCreatedAt(info *relaycommon.RelayInfo, payload []byte, path string, createdAt dto.IntValue) []byte {
	if info.GetChannelType() != constant.ChannelTypeSGLang {
		return payload
	}
	if !ojson.GetBytes(payload, path).Exists() {
		return payload
	}
	patched, err := ojson.SetBytes(payload, path, int(createdAt))
	if err != nil {
		return payload
	}
	return patched
}
