package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"
	"testing/synctest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestStudioProbeAdmission 验证同组跨页限并发、低余额仅等待预扣释放、取消后不会再触发预扣。
func TestStudioProbeAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		product := retailprice.Product{ID: "one", ProbeConcurrency: 2}
		first, _ := gin.CreateTestContext(httptest.NewRecorder())
		second, _ := gin.CreateTestContext(httptest.NewRecorder())
		first.Set("id", 7)
		second.Set("id", 7)
		release := BeginStudioProbe(first, product)
		require.NotNil(t, release)
		// 单笔上限在钱包预扣之前就可能生效，不能把未发送的探测显示为模型故障。
		first.Request = httptest.NewRequest("POST", "/api/retail/studio/probe", nil)
		denied := retailRejection(first, "pricing", "initial_quote", retailprice.RequestBudget)
		require.Equal(t, 403, denied.StatusCode)
		require.Equal(t, "budget", first.Writer.Header().Get("X-Retail-Probe-Skipped"))
		finish := BeginStudioProbe(second, product)
		require.NotNil(t, finish)
		defer finish()
		other, _ := gin.CreateTestContext(httptest.NewRecorder())
		other.Set("id", 7)
		require.Nil(t, BeginStudioProbe(other, product))
		freeGroup := BeginStudioProbe(other, retailprice.Product{ID: "two"})
		require.NotNil(t, freeGroup)
		freeGroup()
		other.Set("id", 8)
		freeUser := BeginStudioProbe(other, product)
		require.NotNil(t, freeUser)
		freeUser()

		holder := first.MustGet(probeSlotKey).(*probeSlot)
		waiter := second.MustGet(probeSlotKey).(*probeSlot)
		_, err := holder.reserve(t.Context(), func() (int, error) { return 100, nil })
		require.NoError(t, err)
		cancelled, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := waiter.reserve(cancelled, func() (int, error) { return 0, retailprice.DailyBudget })
			done <- err
		}()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)

		// 不用计时推测并发。等待第二笔明确阻塞后再结束第一笔，只有此时才应重新检查本地余额。
		calls := 0
		go func() {
			_, err := waiter.reserve(t.Context(), func() (int, error) {
				calls++
				if calls == 1 {
					return 0, model.ErrRetailQuota
				}
				return 100, nil
			})
			done <- err
		}()
		synctest.Wait()
		require.Equal(t, 1, calls)
		release()
		require.NoError(t, <-done)
		require.Equal(t, 2, calls)
	})
}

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
