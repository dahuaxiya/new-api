package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/stretchr/testify/require"
	"testing"
)

// TestPriceHistoricalRetailBill 验证旧账单按冻结价格拆分缓存，明确按次计量才允许超过一次搜索预留。
func TestPriceHistoricalRetailBill(t *testing.T) {
	q := retailprice.Quote{Model: retailprice.Model{Kind: "text"}, ActualTextUsage: true, WalletCNYPerUnit: "1", SearchLimit: 1, SearchUnitCNY: "0.01", Sale: []retailprice.Tier{{UpTo: 100000, Prices: retailprice.Prices{Input: "2", Output: "4", CacheRead: "0.5", CacheWrite: "1", CacheWrite1h: "1"}}}}
	input, output, cache, searches := 10000, 100, 8000, 3
	b := model.RetailHistoricalBill{Input: &input, Output: &output, CacheRead: &cache, Searches: &searches}
	require.Nil(t, PriceHistoricalRetailBill(q, b))
	b.SearchByUsage = true
	plan := PriceHistoricalRetailBill(q, b)
	require.NotNil(t, plan)
	require.Equal(t, "0.0384", plan.Actual)
	var receipt struct {
		Input     int
		CacheRead int `json:"cache_read"`
	}
	require.NoError(t, common.Unmarshal(plan.Receipt, &receipt))
	require.Equal(t, 2000, receipt.Input)
	require.Equal(t, 8000, receipt.CacheRead)
}
