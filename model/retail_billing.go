package model

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrRetailQuota = common.NewMessage("Retail balance or API key quota is insufficient")
var ErrRetailSettlement = common.NewMessage("Retail settlement requires review")

// RetailCharge 是钱包和 Key 同事务的持久化凭据；进程退出后保留预留，供管理员核对。
// 请求 ID 由服务器生成，只用于防重复结算，不承诺客户端请求重放去重。
type RetailCharge struct {
	// 与钱包结算同时设置，独立日志库恢复后可按订单号补记一次。
	VideoLogPending  bool   `json:"-" gorm:"default:false;index"`
	InitialHold      *int   `json:"-"`
	HeldBalance      *int64 `json:"-" gorm:"index:idx_wallet_hold_trend,priority:3"`
	FinalBalance     *int64 `json:"-" gorm:"index:idx_wallet_final_trend,priority:4"`
	PricingVersion   int64  `json:"pricing_version"`
	WalletCNYPerUnit string `json:"wallet_cny_per_unit" gorm:"type:varchar(40)"`
	ReservedCNY      string `json:"reserved_cny" gorm:"type:varchar(40)"`
	ActualCNY        string `json:"actual_cny" gorm:"type:varchar(40)"`
	BudgetID         string `json:"-" gorm:"type:varchar(64)"`
	ReviewedBy       int    `json:"reviewed_by"`
	ReviewReason     string `json:"review_reason" gorm:"type:text"`
	ID               string `json:"id" gorm:"primaryKey;type:varchar(80)"`
	UserID           int    `json:"user_id" gorm:"index;index:idx_wallet_hold_trend,priority:1;index:idx_wallet_final_trend,priority:1"`
	TokenID          int    `json:"token_id"`
	Reserved         int    `json:"reserved"`
	Actual           int    `json:"actual"`
	Status           string `json:"status" gorm:"type:varchar(24);index;index:idx_wallet_final_trend,priority:2"`
	PriceSnapshot    string `json:"-" gorm:"type:text"`
	CreatedAt        int64  `json:"created_at" gorm:"index;index:idx_wallet_hold_trend,priority:2"`
	UpdatedAt        int64  `json:"updated_at" gorm:"index:idx_wallet_final_trend,priority:3"`
}

// ReserveRetailCharge 同时检查并预留钱包及 Key 额度，任何一步失败均回滚。
// 不使用异步批量余额写回，避免进程退出丢失预留来源。
func ReserveRetailCharge(id string, userID, tokenID, quota int, snapshot string) error {
	_, err := ReserveRetailChargeWithTrust(id, userID, tokenID, quota, snapshot, false)
	return err
}

// ReserveRetailChargeWithTrust 供未启用零售价表的旧钱包路径使用，返回实际冻结额度。
// 快照仍保留原价；免费调用与免预扣调用都需要凭据关闭订单。
func ReserveRetailChargeWithTrust(id string, userID, tokenID, quota int, snapshot string, allowTrust bool) (int, error) {
	if id == "" || len(id) > 80 || userID <= 0 || tokenID <= 0 || quota < 0 || quota > common.MaxWalletQuota {
		return 0, ErrRetailQuota
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		now := time.Now().Unix()
		if allowTrust {
			trusted, err := retailAdmissionWithoutHold(tx, userID, tokenID, quota, true)
			if err != nil {
				return err
			}
			if trusted {
				quota = 0
			}
		}
		charge := RetailCharge{ID: id, UserID: userID, TokenID: tokenID, Reserved: quota, Status: "reserved", PriceSnapshot: snapshot, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&charge).Error; err != nil {
			return err
		}
		return reserveRetailWithBalance(tx, &charge)
	})
	invalidateRetailCaches(userID, tokenID)
	if err != nil {
		return 0, err
	}
	return quota, nil
}

// applyRetailDelta 在调用方事务中调整余额。settling 只用于已执行请求的尾款，
// 此时 Key 可以记负额度；预扣和追加预留仍以钱包、Key 余额为准。
func applyRetailDelta(tx *gorm.DB, userID, tokenID, delta int, settling bool) error {
	if delta == 0 {
		return nil
	}
	wallet := tx.Model(&User{}).Where("id = ?", userID)
	if delta > 0 {
		wallet = wallet.Where("quota >= ?", delta)
	} else {
		wallet = wallet.Where("quota <= ?", common.MaxWalletQuota+delta)
	}
	result := wallet.Update("quota", gorm.Expr("quota - ?", delta))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRetailQuota
	}
	token := tx.Unscoped().Model(&Token{}).Where("id = ? AND user_id = ?", tokenID, userID)
	if delta > 0 && !settling {
		token = token.Where("unlimited_quota = ? OR remain_quota >= ?", true, delta)
	}
	result = token.Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota - ?", delta), "used_quota": gorm.Expr("used_quota + ?", delta), "accessed_time": time.Now().Unix()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrRetailQuota
	}
	return nil
}

// ChangeRetailCharge 追加预留或完成结算；状态锁保证重复完成、退款竞争最多一次影响余额。
// 已执行请求不因 Key 限额拒付；钱包不足或违反冻结的业务预算时仍保留预留，供核对。
func ChangeRetailCharge(id string, userID, tokenID, target int, finalStatus string) error {
	if target < 0 || target > common.MaxWalletQuota || (finalStatus != "" && finalStatus != "settled" && finalStatus != "refunded") || finalStatus == "refunded" && target != 0 {
		return ErrRetailSettlement
	}
	var pricing RetailCharge
	// 版本不可变。在事务外读取，避免 MySQL 在取得预算锁之前建立旧的一致性快照。
	if err := DB.Select("pricing_version").First(&pricing, "id = ? AND user_id = ? AND token_id = ?", id, userID, tokenID).Error; err != nil {
		return err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if pricing.PricingVersion > 0 {
			if _, err := lockRetailPriceState(tx); err != nil {
				return err
			}
		}
		return changeRetailChargeTx(tx, id, userID, tokenID, target, finalStatus)
	})
	invalidateRetailCaches(userID, tokenID)
	return err
}

// changeRetailChargeTx 在调用者取得报价锁并验证目标金额后，原子更新钱包、密钥和预算；恢复任务可在同一事务修正消费日志。
func changeRetailChargeTx(tx *gorm.DB, id string, userID, tokenID, target int, finalStatus string) error {
	var charge RetailCharge
	if err := lockForUpdate(tx).First(&charge, "id = ? AND user_id = ? AND token_id = ?", id, userID, tokenID).Error; err != nil {
		return err
	}
	if charge.Status != "reserved" {
		if charge.Status == finalStatus && charge.Actual == target {
			return nil
		}
		return ErrRetailSettlement
	}
	if finalStatus == "" && target <= charge.Reserved {
		return nil
	}
	actualCNY := ""
	if charge.PricingVersion > 0 {
		// A frozen quote never silently expands its monetary reservation after execution.
		if finalStatus == "" {
			return ErrRetailSettlement
		}
		var err error
		actualCNY, err = settleRetailPriceBudget(tx, charge, target)
		if err != nil {
			return err
		}
	}
	if err := applyRetailDelta(tx, userID, tokenID, target-charge.Reserved, finalStatus == "settled"); err != nil {
		return err
	}
	updates := map[string]any{"updated_at": time.Now().Unix()}
	// 余额写入与结算同一事务；后续请求不能改变这笔凭据上的余额。
	var owner User
	if err := lockForUpdate(tx).Select("quota").First(&owner, userID).Error; err != nil {
		return err
	}
	if finalStatus == "" {
		// 升级前的累计预留仍按旧凭据展示；从首次追加起冻结该基数，后续差额各自入账。
		if charge.InitialHold == nil {
			updates["initial_hold"] = charge.Reserved
		}
		if err := recordRetailMovement(tx, userID, "extra_hold", id, charge.Reserved-target, owner.Quota); err != nil {
			return err
		}
		updates["reserved"] = target
	} else {
		if finalStatus == "settled" && strings.HasPrefix(id, "studio-video/") && common.LogConsumeEnabled {
			updates["video_log_pending"] = true
		}
		updates["status"] = finalStatus
		updates["final_balance"] = owner.Quota
		updates["actual"] = target
		if charge.PricingVersion > 0 {
			updates["actual_cny"] = actualCNY
		}
	}
	return tx.Model(&charge).Updates(updates).Error
}

// invalidateRetailCaches 金额以数据库事务为准；删除缓存让后续读者重新载入，不向缓存重复加减金额。
func invalidateRetailCaches(userID, tokenID int) {
	_ = invalidateUserCache(userID)
	var token Token
	if DB.Unscoped().Select("id", "key").First(&token, tokenID).Error == nil {
		_ = invalidateTokenCacheForMutation(token.Key)
	}
}
