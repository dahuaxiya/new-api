package service

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/relaycapture"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// retailFieldError carries only a server-defined rule and a safe schema path; never retain the rejected value.
type retailFieldError struct{ rule, field string }

// Error identifies the rule to internal callers without serializing the request.
func (e retailFieldError) Error() string { return e.rule }

// Unwrap preserves the fail-closed sentinel used by validators shared with the dispatch guard.
func (e retailFieldError) Unwrap() error { return retailprice.ErrConfig }

// retailPictureSizeError carries only measured sizes and a server-defined field; never retain image data.
type retailPictureSizeError struct {
	retailFieldError
	size, limit int
}

// Unwrap preserves the field and configuration classification for the dispatch guard.
func (e *retailPictureSizeError) Unwrap() error { return e.retailFieldError }

// retailOutputLimitError 只保留已解析的 token 数和接口字段，用于区分输出容量和金额预算。
type retailOutputLimitError struct {
	field     string
	requested uint
	limit     int
}

// Error 用固定描述供 errors.As 分类；输出值仅在专用日志分支格式化。
func (e *retailOutputLimitError) Error() string { return "invalid output token limit" }

// retailInputLimitError 只保存本站估算出的数量，不保留请求内容或计数器报错原文。
type retailInputLimitError struct{ estimated, limit int }

// Error 返回固定描述，便于诊断分类且不会透出用户数据。
func (e *retailInputLimitError) Error() string { return "invalid input token estimate or limit" }

// retailItemField reconstructs the offending array position only on rejection. Object keys outside
// the protocol vocabulary may be user data; fall back to the schema field instead of echoing them.
func retailItemField(raw []byte, item gjson.Result, suffix string) string {
	path := item.Path(string(raw))
	fallback := suffix
	if fallback == "" {
		fallback = "body"
	}
	if path == "" || len(path) > 160 {
		return fallback
	}
	for _, part := range strings.Split(path, ".") {
		switch part {
		case "tools", "messages", "system", "input", "content", "output":
			continue
		}
		if _, err := strconv.ParseUint(part, 10, 32); err != nil {
			return fallback
		}
	}
	if suffix == "" {
		return path
	}
	return path + "." + suffix
}

// retailQuoteRejection 区分模型容量和金额预算；只有客户端明确给出的输出字段才能报参数错误。
func retailQuoteRejection(c *gin.Context, rule string, err error, field string, requested uint) *types.NewAPIError {
	var limit *retailprice.OutputLimitError
	if field != "" && errors.As(err, &limit) {
		return retailRejection(c, "input", "model_output_limit", &retailOutputLimitError{field, requested, limit.MaxOutput})
	}
	if err == nil {
		err = retailprice.ErrConfig
	}
	return retailRejection(c, "pricing", rule, err)
}

// retailInputEstimateRejection 区分计数失败、模型输入容量与金额折算后的输入上限。
// 出站估算针对适配和渠道改写后的请求，超限不应归为客户参数错误。
func retailInputEstimateRejection(c *gin.Context, stage string, tokens int, err error, quote *retailprice.Quote) *types.NewAPIError {
	if err != nil || tokens < 0 {
		return retailRejection(c, stage, "input_token_estimation_failed", retailprice.ErrConfig)
	}
	limit := quote.Model.InputTokenLimit()
	if tokens > limit {
		return retailRejection(c, stage, "model_input_limit", &retailInputLimitError{tokens, limit})
	}
	if quote.InputLimit > 0 && tokens > quote.InputLimit {
		return retailRejection(c, stage, "budget_input_limit", &retailInputLimitError{tokens, quote.InputLimit})
	}
	return nil
}

// retailRejection logs one searchable diagnostic without request content. The same field violation is a
// client error before pricing, but a site error after channel overrides have changed the body.
// @param c 本站拒绝请求的上下文，探测入口通过响应头区分未发出与上游失败。
// @param stage 校验阶段，决定是否向用户公开参数问题。
// @param rule 预先定义的诊断规则，不可包含请求正文。
// @param err 本站的计费或参数校验错误，不传入供应商响应。
// @return 可直接返回给调用方的不可重试错误。
func retailRejection(c *gin.Context, stage, rule string, err error) *types.NewAPIError {
	var field retailFieldError
	var api *types.NewAPIError
	var output *retailOutputLimitError
	var input *retailInputLimitError
	var budget retailprice.BudgetRule
	param := ""
	detail := ""
	// The global body limit can reject before the endpoint-specific retail check; do not claim which limit fired.
	if common.IsRequestBodyTooLargeError(err) {
		err = retailFieldError{"body_too_large", "body"}
	}
	var configRule retailprice.ConfigRule
	if errors.As(err, &configRule) {
		rule = string(configRule)
	}
	switch {
	case errors.As(err, &budget):
		rule = string(budget)
		key := i18n.MsgRetailRequestBudget
		if budget == retailprice.DailyBudget {
			key = i18n.MsgRetailDailyBudget
		}
		api = types.NewErrorWithStatusCode(errors.New(i18n.T(c, key)), "retail_budget_exceeded", http.StatusForbidden, types.ErrOptionWithSkipRetry())
	case errors.As(err, &input):
		detail = fmt.Sprintf(" estimated_input_tokens=%d max_input_tokens=%d", input.estimated, input.limit)
		key := i18n.MsgRetailInputLimit
		status, code, kind := http.StatusBadRequest, "context_length_exceeded", "invalid_request_error"
		if stage == "dispatch" {
			key = i18n.MsgRetailSiteValidationFailed
			status, code, kind = http.StatusInternalServerError, "retail_dispatch_validation_failed", "server_error"
		} else if rule == "budget_input_limit" {
			key = i18n.MsgRetailInputBudget
			status, code, kind = http.StatusForbidden, "retail_budget_exceeded", "retail_budget_exceeded"
		}
		msg := i18n.T(c, key, map[string]any{"Estimated": input.estimated, "Limit": input.limit})
		if c.Request.URL.Path == "/v1/messages" && status == http.StatusBadRequest {
			api = types.WithClaudeError(types.ClaudeError{Type: kind, Message: msg}, status, types.ErrOptionWithSkipRetry())
		} else {
			api = types.WithOpenAIError(types.OpenAIError{Type: kind, Code: code, Message: msg}, status, types.ErrOptionWithSkipRetry())
		}
	case errors.As(err, &output):
		param = output.field
		detail = fmt.Sprintf(" requested_output_tokens=%d max_output_tokens=%d", output.requested, output.limit)
		key := i18n.MsgRetailOutputLimit
		if rule == "output_token_range" {
			key = i18n.MsgRetailOutputRange
		}
		msg := i18n.T(c, key, map[string]any{"Field": param, "Requested": output.requested, "Limit": output.limit})
		if c.Request.URL.Path == "/v1/messages" {
			api = types.WithClaudeError(types.ClaudeError{Type: "invalid_request_error", Message: msg}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		} else {
			// Responses 保留 invalid_value 和字段名，供客户端定位自己添加的参数后重试。
			api = types.WithOpenAIError(types.OpenAIError{Type: "invalid_request_error", Code: "invalid_value", Param: param, Message: msg}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	case errors.As(err, &api):
		// Only callers producing fixed schema fields pass an API error here. Preserve SDK recovery hints.
		param = api.ToOpenAIError().Param
	case errors.As(err, &field) && stage != "dispatch":
		rule, param = field.rule, field.field
		status, code, key := http.StatusBadRequest, "invalid_value", i18n.MsgRetailFieldInvalid
		args := map[string]any{"Field": param}
		var sizeErr *retailPictureSizeError
		if errors.As(err, &sizeErr) {
			args["Bytes"], args["LimitMiB"] = sizeErr.size, sizeErr.limit>>20
		}
		switch rule {
		case "image_single_byte_limit":
			key = i18n.MsgRetailImageSingleLimit
		case "image_total_byte_limit":
			key = i18n.MsgRetailImageTotalLimit
		case "chat_image_input_unavailable":
			code, key = "unsupported_parameter", i18n.MsgRetailChatImageUnavailable
		case "unsupported_parameter", "unsupported_content_type", "unsupported_tool":
			code, key = "unsupported_parameter", i18n.MsgRetailFieldUnsupported
		case "body_too_large":
			status, code, key = http.StatusRequestEntityTooLarge, "request_too_large", i18n.MsgRetailBodyTooLarge
		}
		msg := i18n.T(c, key, args)
		api = types.WithOpenAIError(types.OpenAIError{Type: "invalid_request_error", Code: code, Param: param, Message: msg}, status, types.ErrOptionWithSkipRetry())
	case rule == "input_token_estimation_failed" && stage != "dispatch":
		api = types.WithOpenAIError(types.OpenAIError{Type: "server_error", Code: "retail_input_estimation_failed", Message: i18n.T(c, i18n.MsgRetailInputEstimation)}, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	case stage == "dispatch" || errors.Is(err, retailprice.ErrConfig):
		if errors.As(err, &field) {
			rule, param = field.rule, field.field
		}
		code := "retail_price_configuration_invalid"
		if stage == "dispatch" {
			code = "retail_dispatch_validation_failed"
		}
		api = types.WithOpenAIError(types.OpenAIError{Type: "server_error", Code: code, Message: i18n.T(c, i18n.MsgRetailSiteValidationFailed)}, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	default:
		api = retailPriceError(err)
		// A database/storage failure is not a permission denial. Keep known wallet and policy responses intact.
		if api.GetErrorCode() == "retail_price_unavailable" {
			api = types.WithOpenAIError(types.OpenAIError{Type: "server_error", Code: "retail_price_unavailable", Message: i18n.T(c, i18n.MsgRetailSiteValidationFailed)}, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
	}
	// 单笔上限可能在报价时就拦截，日预算和余额则在预扣时拦截。两种情况都没有探测上游。
	if _, probe := c.Get(probeSlotKey); probe && (api.GetErrorCode() == "retail_budget_exceeded" || api.GetErrorCode() == "insufficient_quota") {
		c.Header("X-Retail-Probe-Skipped", "budget")
	}
	// The logger prefixes the request ID. Do not pass err.Error(), upstream URLs, key material or body values.
	relaycapture.Current(c).Rejection(stage, rule, param)
	logger.LogWarn(c, "retail_rejection stage=%s rule=%s field=%q status=%d code=%s channel_id=%d price_version=%d%s", stage, rule, param, api.StatusCode, api.GetErrorCode(), common.GetContextKeyInt(c, constant.ContextKeyChannelId), c.GetInt64("retail_diagnostic_price_version"), detail)
	return api
}

// RetailResponsesInputError classifies failures preparing the shared request body before channel selection.
// Unexpected storage and serialization errors remain internal; never return their text to the client.
func RetailResponsesInputError(c *gin.Context, err error) *types.NewAPIError {
	if errors.Is(err, errRetailPreviousUnavailable) {
		// 返回 Responses 的续接错误代码，让客户端可以携带完整目录与历史重试。
		msg := i18n.T(c, i18n.MsgRetailStateUnsupported, map[string]any{"Field": "previous_response_id"})
		return types.WithOpenAIError(types.OpenAIError{Type: "invalid_request_error", Code: "previous_response_not_found", Param: "previous_response_id", Message: msg}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return retailRejection(c, "normalize", "responses_input", err)
}
