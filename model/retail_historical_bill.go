package model

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
)

// RetailHistoricalBill 由管理员按本站订单和上游请求 ID 对账导入。只接受用量，不接受供应商金额作为客户扣款。
type RetailHistoricalBill struct {
	UpstreamID string `json:"upstream_id"`
	Model      string `json:"model"`
	Channel    int    `json:"channel"`
	Input      *int   `json:"input"`
	Output     *int   `json:"output"`
	CacheRead  *int   `json:"cache_read"`
	Searches   *int   `json:"searches"`
	// SearchByUsage 只在原始执行记录明确走按次计量分支时填 true。历史报价本身不能区分默认预留和客户硬上限。
	SearchByUsage bool `json:"search_by_usage,omitempty"`
}

// RetailBillPricer 用原请求的冻结售价和已核验的 OpenAI 文本计数生成结算凭据。
type RetailBillPricer func(retailprice.Quote, RetailHistoricalBill) *RetailRecoveryIntent

// matches 将账单绑定到原日志，显式零与缺失字段分开。搜索次数冲突时整笔留待核实。
func (b RetailHistoricalBill) matches(l Log, q retailprice.Quote, tools []json.RawMessage) bool {
	if b.UpstreamID == "" || b.UpstreamID != l.UpstreamRequestId || b.Channel <= 0 || b.Channel != l.ChannelId || b.Model == "" || b.Model != l.ModelName || b.Model != q.Model.ID {
		return false
	}
	if b.Input == nil || b.Output == nil || b.CacheRead == nil || b.Searches == nil || *b.Input < 0 || *b.Input > 2000000 || *b.Output < 0 || *b.Output > 2000000 || *b.CacheRead < 0 || *b.CacheRead > *b.Input || *b.Searches < 0 {
		return false
	}
	if len(tools) == 0 {
		return *b.Searches == 0
	}
	var tool struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	return len(tools) == 1 && q.SearchLimit > 0 && common.Unmarshal(tools[0], &tool) == nil && tool.Name == "web_search" && tool.Count > 0 && tool.Count == *b.Searches
}
