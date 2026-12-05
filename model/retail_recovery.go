package model

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// RetailRecoveryPage 仅扫描已预留、至少五分钟未变的报价；按唯一订单号翻页，跳过的单据不堵塞后续队列。
func RetailRecoveryPage(ctx context.Context, cursor string) ([]string, error) {
	var ids []string
	err := DB.WithContext(ctx).Model(&RetailCharge{}).Where("status = ? AND pricing_version > 0 AND updated_at < ? AND id > ?", "reserved", time.Now().Add(-5*time.Minute).Unix(), cursor).Order("id").Limit(50).Pluck("id", &ids).Error
	return ids, err
}

type recoveryIntent struct {
	Quota   *int            `json:"quota"`
	Receipt json.RawMessage `json:"receipt"`
	Actual  string          `json:"actual_cny"`
	Count   bool            `json:"count_request"`
}
type recoveryFacts struct {
	Status string            `json:"retail_billing_status"`
	Path   string            `json:"request_path"`
	Tools  []json.RawMessage `json:"tool_surcharges"`
	Admin  struct {
		Local      bool            `json:"local_count_tokens"`
		Basis      string          `json:"usage_billing_path"`
		Calculated *int            `json:"retail_calculated_quota"`
		Intent     *recoveryIntent `json:"retail_settlement_intent"`
	} `json:"admin_info"`
}

// RecoverRetailRelay 将一笔已退出的同步文本请求与原日志在同一事务收尾。日志分库时不跨库猜测或伪造原子性。
func RecoverRetailRelay(ctx context.Context, id string) (string, error) {
	if DB != LOG_DB {
		return "skipped", nil
	}
	outcome := "skipped"
	var charge RetailCharge
	// 筛选放在事务外：进行中的流和其他类型的任务不争抢全站报价锁。
	if err := DB.WithContext(ctx).First(&charge, "id = ?", id).Error; err != nil {
		return "failed", err
	}
	if charge.Status != "reserved" || charge.PricingVersion <= 0 {
		return outcome, nil
	}
	var q retailprice.Quote
	if json.Unmarshal([]byte(charge.PriceSnapshot), &q) != nil || q.Version != charge.PricingVersion || !q.ActualTextUsage || q.Model.Kind != "text" || q.ImageToolLimit != 0 || q.Video != nil {
		return outcome, nil
	}
	// 旧版本无进程标记，仅允许已查明执行进程退出的具名订单，不支持通配符。
	retired := q.RelayOwner == "" && id != "" && slices.Contains(strings.Split(os.Getenv("RETAIL_RETIRED_RELAYS"), ","), id)
	if !retired && !retailRelayStopped(q.RelayOwner, id) {
		return outcome, nil
	}
	frozen := charge.PriceSnapshot
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 与实时结算及人工退款保持相同加锁顺序，锁内重读状态；重复任务不能再次记用量或释放余额。
		if _, err := lockRetailPriceState(tx); err != nil {
			return err
		}
		if err := lockForUpdate(tx).First(&charge, "id = ?", id).Error; err != nil {
			return err
		}
		if charge.Status != "reserved" || charge.UpdatedAt >= time.Now().Add(-5*time.Minute).Unix() || charge.Actual != 0 || charge.FinalBalance != nil {
			return nil
		}
		if charge.PriceSnapshot != frozen || charge.WalletCNYPerUnit != q.WalletCNYPerUnit {
			return nil
		}
		var attempts []RetailAttempt
		if err := tx.Where("request_id = ?", id).Limit(2).Find(&attempts).Error; err != nil {
			return err
		}
		if len(attempts) > 1 {
			return nil
		}
		var logs []Log
		if err := tx.Unscoped().Where("request_id = ? AND type = ?", id, LogTypeConsume).Limit(2).Find(&logs).Error; err != nil {
			return err
		}
		if len(logs) == 0 && (len(attempts) == 0 && q.RelayOwner != "" || len(attempts) == 1 && attempts[0].State == "started" && attempts[0].CompletedAt == 0 && (attempts[0].Usage == "" || attempts[0].Usage == "null")) {
			// 无用量、无消费日志且执行者已退出。异步图片、视频和仍在执行的请求无法到达此分支。
			outcome = "released"
			return changeRetailChargeTx(tx, id, charge.UserID, charge.TokenID, 0, "refunded")
		}
		if len(attempts) != 1 || len(logs) != 1 {
			return nil
		}
		a, l := attempts[0], logs[0]
		if l.DeletedAt.Valid || a.CompletedAt <= 0 || l.UserId != charge.UserID || l.TokenId != charge.TokenID || l.ChannelId != a.ChannelID || l.Quota != 0 {
			return nil
		}
		var facts recoveryFacts
		if json.Unmarshal([]byte(l.Other), &facts) != nil || facts.Status != "pending_review" || (facts.Path != "/v1/responses" && facts.Path != "/v1/chat/completions") {
			return nil
		}
		plan := facts.Admin.Intent
		if plan == nil {
			// 旧日志只保留工具汇总，不足以证明单次完成。非零工具汇总留待核对，绝不换算成收费或直接抹掉。
			if !retired || (a.State != "interrupted" && a.State != "failed") || !facts.Admin.Local || facts.Admin.Basis != "local" || facts.Admin.Calculated == nil || *facts.Admin.Calculated != 0 {
				return nil
			}
			plan = retiredRelayIntent(id, q, facts.Tools)
		}
		if plan == nil || plan.Quota == nil || facts.Admin.Calculated == nil || facts.Admin.Intent != nil && *plan.Quota != *facts.Admin.Calculated || len(plan.Receipt) == 0 {
			return nil
		}
		var receipt struct {
			Before string `json:"before_rounding_cny"`
		}
		if json.Unmarshal(plan.Receipt, &receipt) != nil {
			return nil
		}
		// 逐项费用相加可超过八位小数，须先以完整精度计算，再按钱包单位取整。
		if len(receipt.Before) > 64 || strings.ContainsAny(receipt.Before, "eE") {
			return nil
		}
		amount, err := decimal.NewFromString(receipt.Before)
		if err != nil || amount.IsNegative() || amount.String() != receipt.Before {
			return nil
		}
		target, actual, err := RetailCNYQuota(amount, q.WalletCNYPerUnit)
		if err != nil || target != *plan.Quota || actual.String() != plan.Actual {
			return nil
		}
		if err = changeRetailChargeTx(tx, id, charge.UserID, charge.TokenID, target, "settled"); err != nil {
			return err
		}
		// 修改原消费凭据；用 RawMessage 保留与本次结算无关字段的数值精度及权限分层。
		var other map[string]json.RawMessage
		if err = json.Unmarshal([]byte(l.Other), &other); err != nil {
			return err
		}
		other["retail_billing_status"] = json.RawMessage(`"settled"`)
		other["retail_actual_cny"], _ = json.Marshal(plan.Actual)
		other["retail_charge_breakdown"] = plan.Receipt
		other["retail_recovery"] = json.RawMessage(`"local_evidence"`)
		encoded, err := json.Marshal(other)
		if err != nil {
			return err
		}
		result := tx.Model(&Log{}).Where("id = ? AND request_id = ? AND user_id = ? AND quota = 0", l.Id, id, charge.UserID).Updates(map[string]any{"other": string(encoded), "quota": target})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRetailSettlement
		}
		if plan.Count {
			if err = tx.Model(&User{}).Where("id = ?", charge.UserID).Updates(map[string]any{"used_quota": gorm.Expr("used_quota + ?", target), "request_count": gorm.Expr("request_count + 1")}).Error; err != nil {
				return err
			}
			if err = tx.Model(&Channel{}).Where("id = ?", l.ChannelId).UpdateColumn("used_quota", gorm.Expr("used_quota + ?", target)).Error; err != nil {
				return err
			}
		}
		outcome = "settled"
		return nil
	})
	if err != nil {
		return "failed", err
	}
	if outcome != "skipped" {
		invalidateRetailCaches(charge.UserID, charge.TokenID)
	}
	return outcome, nil
}

// retiredRelayIntent 回放已退出的旧版本请求。收费必须同时有原消费日志和发布时逐个核对的完成帧；没有凭据不采信日志汇总数。
func retiredRelayIntent(id string, q retailprice.Quote, tools []json.RawMessage) *recoveryIntent {
	receipt := map[string]any{"context": 0, "input": 0, "output": 0, "cache_read": 0, "cache_write": 0, "cache_write_1h": 0, "token_cny": "0"}
	amount := decimal.Zero
	if len(tools) > 0 {
		var evidence map[string]int
		var tool struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
		}
		if len(tools) != 1 || q.SearchLimit <= 0 || json.Unmarshal(tools[0], &tool) != nil || tool.Name != "web_search" || tool.Count <= 0 || tool.Count > 10000 || json.Unmarshal([]byte(os.Getenv("RETAIL_RETIRED_SEARCH_PROOFS")), &evidence) != nil || evidence[id] != tool.Count {
			return nil
		}
		unit, err := retailprice.Amount(q.SearchUnitCNY)
		if err != nil || !unit.IsPositive() {
			return nil
		}
		amount = unit.Mul(decimal.NewFromInt(int64(tool.Count)))
		line := map[string]any{"count": tool.Count, "unit": q.SearchUnitCNY, "amount": amount.String()}
		if q.SearchBaseCNY != "" && q.SearchSaleFactor != "" {
			line["base_unit"], line["sale_factor"] = q.SearchBaseCNY, q.SearchSaleFactor
			base, err := retailprice.Amount(q.SearchBaseCNY)
			if err != nil {
				return nil
			}
			receipt["original_cny"] = base.Mul(decimal.NewFromInt(int64(tool.Count))).String()
		}
		receipt["search"] = line
	} else {
		receipt["original_cny"] = "0"
	}
	receipt["before_rounding_cny"] = amount.String()
	quota, actual, err := RetailCNYQuota(amount, q.WalletCNYPerUnit)
	if err != nil {
		return nil
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return nil
	}
	return &recoveryIntent{Quota: &quota, Actual: actual.String(), Receipt: raw, Count: quota > 0}
}
