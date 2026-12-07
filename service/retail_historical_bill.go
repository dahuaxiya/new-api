package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// PriceHistoricalRetailBill 复用实时结算所用的缓存拆分、阶梯售价和钱包舍入。仅处理经恢复器核对的原生文本计量。
func PriceHistoricalRetailBill(q retailprice.Quote, b model.RetailHistoricalBill) *model.RetailRecoveryIntent {
	if !q.ActualTextUsage || q.Model.Kind != "text" || q.ImageToolLimit != 0 || b.Input == nil || b.Output == nil || b.CacheRead == nil || b.Searches == nil {
		return nil
	}
	c := &gin.Context{}
	// 只有原执行记录确认走按次计量分支，才允许搜索次数超过默认预留。
	info := &relaycommon.RelayInfo{
		RetailQuote: &q, RetailSearchByUsage: b.SearchByUsage,
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
			dto.BuildInToolWebSearch: {CallCount: *b.Searches},
		}},
	}
	usage := &dto.Usage{PromptTokens: *b.Input, CompletionTokens: *b.Output, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: *b.CacheRead}}
	quota, err := SettleRetailTextPrice(c, info, usage, false)
	if err != nil {
		return nil
	}
	receipt, ok := c.Get("retail_charge_breakdown")
	if !ok {
		return nil
	}
	raw, err := common.Marshal(receipt)
	if err != nil {
		return nil
	}
	return &model.RetailRecoveryIntent{Quota: &quota, Receipt: raw, Actual: c.GetString("retail_actual_cny"), Count: true}
}
