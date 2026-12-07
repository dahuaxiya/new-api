package model

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// RetailRecoveryPage 扫描至少五分钟未变的预留和待补记日志的视频订单；按唯一订单号翻页，跳过的单据不堵塞后续队列。
func RetailRecoveryPage(ctx context.Context, cursor string) ([]string, error) {
	var ids []string
	query := DB.WithContext(ctx).Model(&RetailCharge{}).Where("pricing_version > 0 AND updated_at < ? AND id > ?", time.Now().Add(-5*time.Minute).Unix(), cursor)
	// 钱包事务留下的补记标记同时适用于同库和分库，不需要逐轮扫描全部历史消费。
	query = query.Where("status = ? OR (status = ? AND video_log_pending = ?)", "reserved", "settled", true)
	err := query.Order("id").Limit(50).Pluck("id", &ids).Error
	return ids, err
}

// RetailRecoveryIntent 保存已计价金额和收据，最终金额由钱包事务重新校验。
type RetailRecoveryIntent struct {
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
		Local      bool                  `json:"local_count_tokens"`
		Basis      string                `json:"usage_billing_path"`
		Calculated *int                  `json:"retail_calculated_quota"`
		Intent     *RetailRecoveryIntent `json:"retail_settlement_intent"`
	} `json:"admin_info"`
}

// RecoverRetailRelay 在同一事务收尾已退出的同步请求。priceBill 只接收已核对身份的历史账单，
// 调用方用原报价复算；缺少计价器时有账单的订单保持待核，不能退回本地估算。
func RecoverRetailRelay(ctx context.Context, id string, priceBill RetailBillPricer) (string, error) {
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
	if common.Unmarshal([]byte(charge.PriceSnapshot), &q) != nil || q.Version != charge.PricingVersion || q.Video != nil {
		return outcome, nil
	}
	image := q.Model.Kind == "image"
	legacyText := q.Model.Kind == "text" && q.ImageToolLimit == 0 && q.RelayOwner == ""
	listed := legacyText && id != "" && slices.Contains(strings.Split(os.Getenv("RETAIL_RETIRED_RELAYS"), ","), id)
	// 时间边界由部署者在核实所有旧实例退出后固定设置，不能用本机启动时间或订单年龄推断集群已停。
	cutoff, _ := strconv.ParseInt(os.Getenv("RETAIL_LEGACY_TEXT_RETIRED_BEFORE"), 10, 64)
	beforeCutoff := legacyText && cutoff > 0 && cutoff <= common.StartTime && charge.CreatedAt > 0 && charge.CreatedAt < cutoff && charge.UpdatedAt < cutoff
	retired := listed || beforeCutoff
	if !image && (q.Model.Kind != "text" || !q.ActualTextUsage && q.ImageToolLimit == 0 && !retired) {
		return outcome, nil
	}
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
		if beforeCutoff && !listed && charge.UpdatedAt >= cutoff {
			return nil
		}
		if charge.PriceSnapshot != frozen || charge.WalletCNYPerUnit != q.WalletCNYPerUnit {
			return nil
		}
		var attempts []RetailAttempt
		if err := tx.Where("request_id = ?", id).Limit(2).Find(&attempts).Error; err != nil {
			return err
		}
		var logs []Log
		if err := tx.Unscoped().Where("request_id = ? AND type = ?", id, LogTypeConsume).Limit(2).Find(&logs).Error; err != nil {
			return err
		}
		// 旧实例退出后若出现新的上游尝试，原退出证明已不再适用。
		if beforeCutoff && !listed && slices.ContainsFunc(attempts, func(a RetailAttempt) bool {
			return a.CreatedAt <= 0 || a.CreatedAt >= cutoff || a.CompletedAt >= cutoff
		}) {
			return nil
		}
		if len(logs) == 0 && (len(attempts) == 0 && q.RelayOwner != "" ||
			!image && q.ImageToolLimit == 0 && len(attempts) == 1 && attempts[0].State == "started" && attempts[0].CompletedAt == 0 && (attempts[0].Usage == "" || attempts[0].Usage == "null") ||
			image && len(attempts) == 1 && attempts[0].State == "failed" && attempts[0].CompletedAt > 0 && (attempts[0].Usage == "" || attempts[0].Usage == "null")) {
			// 已结束的旧文本没有消费日志时按零收尾，仍保留上游尝试记录。
			// 图片可能在上游继续生成，已派发的图片必须有明确的失败终态。
			if retired {
				var linked int64
				if err := tx.Unscoped().Model(&Log{}).Where("request_id = ? AND upstream_request_id <> ?", id, "").Count(&linked).Error; err != nil {
					return err
				}
				if linked > 0 {
					return nil
				}
			}
			outcome = "released"
			return changeRetailChargeTx(tx, id, charge.UserID, charge.TokenID, 0, "refunded")
		}
		// 无按实协议的老报价只允许走上方无用量释放分支，不改变原订单的收费约定。
		if !image && !q.ActualTextUsage && q.ImageToolLimit == 0 {
			return nil
		}
		if len(attempts) != 1 || len(logs) != 1 {
			return nil
		}
		a, l := attempts[0], logs[0]
		if l.DeletedAt.Valid || a.CompletedAt <= 0 || l.UserId != charge.UserID || l.TokenId != charge.TokenID || l.ChannelId != a.ChannelID || l.Quota != 0 {
			return nil
		}
		var facts recoveryFacts
		if common.Unmarshal([]byte(l.Other), &facts) != nil || facts.Status != "pending_review" {
			return nil
		}
		if image {
			if (facts.Path != "/v1/images/generations" && facts.Path != "/v1/images/edits") || a.State != "completed" || facts.Admin.Local || a.Usage == "" || a.Usage == "null" {
				return nil
			}
		} else if facts.Path != "/v1/responses" && facts.Path != "/v1/chat/completions" {
			return nil
		}
		source := "local_evidence"
		plan := facts.Admin.Intent
		if plan == nil {
			// 旧日志只保留工具汇总，不足以证明单次完成。非零工具汇总留待核对，绝不换算成收费或直接抹掉。
			if !retired || (a.State != "interrupted" && a.State != "failed") || !facts.Admin.Local || facts.Admin.Basis != "local" || facts.Admin.Calculated == nil || *facts.Admin.Calculated != 0 {
				return nil
			}
			var bills map[string]RetailHistoricalBill
			if raw := os.Getenv("RETAIL_RETIRED_TEXT_BILLS"); raw != "" && common.UnmarshalJsonStr(raw, &bills) != nil {
				return nil
			}
			if bill, ok := bills[id]; ok {
				// 同一供应商请求只能用于一笔订单；重复配置或原日志身份冲突均留待核实。
				for otherID, other := range bills {
					if otherID != id && bill.UpstreamID == other.UpstreamID {
						return nil
					}
				}
				if priceBill == nil || (bill.SearchByUsage && facts.Path != "/v1/responses") || !bill.matches(l, q, facts.Tools) {
					return nil
				}
				var duplicates int64
				if err := tx.Unscoped().Model(&Log{}).Where("upstream_request_id = ? AND request_id <> ?", bill.UpstreamID, id).Count(&duplicates).Error; err != nil {
					return err
				}
				if duplicates > 0 {
					return nil
				}
				plan = priceBill(q, bill)
				source = "upstream_bill"
			} else if listed || l.UpstreamRequestId == "" && len(facts.Tools) == 0 {
				// 已核过的原名单沿用旧规则。有上游 ID 的其他旧单不能因尚未导入账单而先按零元关闭。
				plan = retiredRelayIntent(id, q, facts.Tools)
			}
		}
		if plan == nil || plan.Quota == nil || facts.Admin.Calculated == nil || facts.Admin.Intent != nil && *plan.Quota != *facts.Admin.Calculated || len(plan.Receipt) == 0 {
			return nil
		}
		var receipt struct {
			Before         string `json:"before_rounding_cny"`
			Context        int    `json:"context"`
			Input          int    `json:"input"`
			Output         int    `json:"output"`
			CacheRead      int    `json:"cache_read"`
			ImageInput     int    `json:"image_input"`
			ImageCacheRead int    `json:"image_cache_read"`
		}
		if common.Unmarshal(plan.Receipt, &receipt) != nil {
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
		if image {
			// 校验图片日志保留的分类计量能按冻结单价复算，避免把零值或不同单价的凭据用于扣费。
			verified, err := q.ChargeImage(receipt.Context, [5]int{receipt.Input, receipt.Output, receipt.CacheRead}, receipt.ImageInput, receipt.ImageCacheRead)
			if err != nil || receipt.Context <= 0 || receipt.Output <= 0 || !verified.Equal(amount) {
				return nil
			}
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
		if err = common.Unmarshal([]byte(l.Other), &other); err != nil {
			return err
		}
		other["retail_billing_status"] = json.RawMessage(`"settled"`)
		other["retail_actual_cny"], _ = common.Marshal(plan.Actual)
		if !image {
			// 图片的参考图计量保留在后台恢复凭据，避免前台拿文本费率展示不完整的明细。
			other["retail_charge_breakdown"] = plan.Receipt
		}
		other["retail_recovery"], _ = common.Marshal(source)
		encoded, err := common.Marshal(other)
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
func retiredRelayIntent(id string, q retailprice.Quote, tools []json.RawMessage) *RetailRecoveryIntent {
	receipt := map[string]any{"context": 0, "input": 0, "output": 0, "cache_read": 0, "cache_write": 0, "cache_write_1h": 0, "token_cny": "0"}
	amount := decimal.Zero
	if len(tools) > 0 {
		var evidence map[string]int
		var tool struct {
			Name  string `json:"name"`
			Count int    `json:"count"`
		}
		if len(tools) != 1 || q.SearchLimit <= 0 || common.Unmarshal(tools[0], &tool) != nil || tool.Name != "web_search" || tool.Count <= 0 || tool.Count > 10000 || common.Unmarshal([]byte(os.Getenv("RETAIL_RETIRED_SEARCH_PROOFS")), &evidence) != nil || evidence[id] != tool.Count {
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
	raw, err := common.Marshal(receipt)
	if err != nil {
		return nil
	}
	return &RetailRecoveryIntent{Quota: &quota, Actual: actual.String(), Receipt: raw, Count: quota > 0}
}
