package service

import (
	"bytes"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestRetailRejectionBoundary verifies public attribution and private diagnostics for the same malformed content
// before and after channel overrides, as well as configuration, wallet, and storage failures.
func TestRetailRejectionBoundary(t *testing.T) {
	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	old := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() { common.LogWriterMu.Lock(); gin.DefaultErrorWriter = old; common.LogWriterMu.Unlock() })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set(common.RequestIdKey, "fixture-request-42")
	const secret = "SENSITIVE_FIXTURE_VALUE"
	raw := []byte(`{"input":[{"role":"user","content":[{"type":"SENSITIVE_FIXTURE_VALUE"}]}]}`)
	bad := validateRetailChat(raw, nil, true, "")
	require.Error(t, bad)
	for _, tc := range []struct {
		stage, rule          string
		err                  error
		status               int
		code, field, logRule string
	}{
		{"input", "request_contract", bad, 400, "unsupported_parameter", "input.0.content.0.type", "unsupported_content_type"},
		{"dispatch", "request_contract", bad, 500, "retail_dispatch_validation_failed", "", "unsupported_content_type"},
		{"pricing", "price_book_load", retailprice.ConfigRule("tier_price"), 500, "retail_price_configuration_invalid", "", "tier_price"},
		{"storage", "body_read", errors.New(secret), 503, "retail_price_unavailable", "", "body_read"},
		{"wallet", "reserve_charge", model.ErrRetailQuota, 402, "insufficient_quota", "", "reserve_charge"},
		{"pricing", "initial_quote", retailprice.RequestBudget, 403, "retail_budget_exceeded", "", "request_spending_limit"},
		{"wallet", "reserve_charge", retailprice.DailyBudget, 403, "retail_budget_exceeded", "", "daily_spending_limit"},
		{"pricing", "initial_quote", retailprice.ErrAccess, 403, retailprice.ErrAccess.Error(), "", "initial_quote"},
		{"input", "body_too_large", retailFieldError{"body_too_large", "body"}, 413, "request_too_large", "body", "body_too_large"},
	} {
		logs.Reset()
		api := retailRejection(c, tc.stage, tc.rule, tc.err)
		response := api.ToOpenAIError()
		require.Equal(t, tc.status, api.StatusCode)
		require.EqualValues(t, tc.code, api.GetErrorCode())
		require.Equal(t, tc.field, response.Param)
		require.True(t, types.IsSkipRetryError(api))
		require.Contains(t, logs.String(), "fixture-request-42")
		require.Contains(t, logs.String(), "stage="+tc.stage+" rule="+tc.logRule)
		require.NotContains(t, logs.String(), secret)
		require.NotContains(t, response.Message, secret)
	}

	// 同一个报价错误应按接口返回 400；真实的金额预算不足仍然返回 403。
	for _, tc := range []struct{ path, field, code string }{
		{"/v1/messages", "max_tokens", "invalid_request_error"},
		{"/v1/responses", "max_output_tokens", "invalid_value"},
	} {
		c.Request = httptest.NewRequest("POST", tc.path, nil)
		logs.Reset()
		api := retailQuoteRejection(c, "initial_quote", &retailprice.OutputLimitError{MaxOutput: 128000}, tc.field, 128001)
		require.Equal(t, 400, api.StatusCode)
		require.EqualValues(t, tc.code, api.GetErrorCode())
		require.True(t, types.IsSkipRetryError(api))
		if tc.path == "/v1/messages" {
			require.Equal(t, tc.code, api.ToClaudeError().Type)
		} else {
			require.Equal(t, tc.field, api.ToOpenAIError().Param)
		}
		require.Contains(t, api.Error(), tc.field)
		require.Contains(t, api.Error(), "128000")
		require.Contains(t, api.Error(), "128001")
		require.Contains(t, logs.String(), `stage=input rule=model_output_limit field="`+tc.field+`"`)
		require.Contains(t, logs.String(), "requested_output_tokens=128001 max_output_tokens=128000")
	}
	logs.Reset()
	api := retailQuoteRejection(c, "initial_quote", retailprice.ErrBudget, "max_tokens", 128000)
	require.Equal(t, 403, api.StatusCode)
	require.EqualValues(t, retailprice.ErrBudget.Error(), api.GetErrorCode())
	require.Contains(t, logs.String(), "stage=pricing rule=initial_quote")
	require.NotContains(t, logs.String(), "requested_output_tokens")

	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	quote := &retailprice.Quote{Model: retailprice.Model{Tiers: []retailprice.Tier{{UpTo: 1000}}}, InputLimit: 800}
	require.Nil(t, retailInputEstimateRejection(c, "input", 800, nil, quote))
	for _, tc := range []struct {
		stage, rule, code string
		tokens, limit     int
		err               error
		status            int
	}{
		{"input", "input_token_estimation_failed", "retail_input_estimation_failed", 0, 0, errors.New(secret), 500},
		{"input", "model_input_limit", "context_length_exceeded", 1001, 1000, nil, 400},
		{"input", "budget_input_limit", "retail_budget_exceeded", 801, 800, nil, 403},
		{"dispatch", "model_input_limit", "retail_dispatch_validation_failed", 1001, 1000, nil, 500},
	} {
		logs.Reset()
		api := retailInputEstimateRejection(c, tc.stage, tc.tokens, tc.err, quote)
		require.NotNil(t, api)
		require.Equal(t, tc.status, api.StatusCode)
		require.EqualValues(t, tc.code, api.GetErrorCode())
		require.Contains(t, logs.String(), "stage="+tc.stage+" rule="+tc.rule)
		if tc.limit > 0 {
			require.Contains(t, logs.String(), fmt.Sprintf("estimated_input_tokens=%d max_input_tokens=%d", tc.tokens, tc.limit))
		} else {
			require.NotContains(t, logs.String(), "estimated_input_tokens")
		}
		require.NotContains(t, logs.String(), secret)
		require.NotContains(t, api.Error(), secret)
	}
}
