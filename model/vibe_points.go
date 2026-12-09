package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrVibePoints = common.NewMessage("Vibe Pay points are temporarily unavailable")

// VibePointExchange 保存不可撤销的支付宝核销和对应的站内额度。ActiveBuyer 在终态清空，数据库保证每人最多一笔未决兑换。
type VibePointExchange struct {
	ID           string `json:"-" gorm:"primaryKey;type:varchar(72)"`
	Intent       string `json:"intent" gorm:"type:varchar(36)"`
	UserID       int    `json:"-" gorm:"index"`
	ActiveBuyer  *int   `json:"-" gorm:"uniqueIndex"`
	Merchant     string `json:"-" gorm:"type:varchar(120);index:idx_vibe_pending,priority:1"`
	Product      string `json:"-" gorm:"type:varchar(128)"`
	Reason       string `json:"-" gorm:"type:varchar(128)"`
	Consumed     *int   `json:"consumed,omitempty"`
	Remaining    *int   `json:"remaining,omitempty"`
	Points       int    `json:"points"`
	Quota        int    `json:"quota"`
	Status       string `json:"status" gorm:"type:varchar(16);index:idx_vibe_pending,priority:2"`
	BalanceAfter *int64 `json:"-"`
	UpdatedAt    int64  `json:"-"`
}

// VibePointAccount tracks an account rather than a checkout: Alipay pools all packs for the same buyer and product.
// The quoted rate is kept with the merchant binding so delayed payments survive a restart or suspension of sales.
type VibePointAccount struct {
	ID         string `gorm:"primaryKey;type:varchar(72)"`
	UserID     int    `gorm:"index"`
	Merchant   string `gorm:"type:varchar(120);index:idx_vibe_due,priority:1"`
	Product    string `gorm:"type:varchar(128)"`
	Rate       int
	NextCheck  int64 `gorm:"index:idx_vibe_due,priority:2"`
	WatchUntil int64
}

// TrackVibePointAccount 在交付付款码前持久化买家。重试只唤醒同一账户，不能把历史购买切换到新商户或新报价。
func TrackVibePointAccount(ctx context.Context, a VibePointAccount) error {
	if a.UserID <= 0 || a.ID == "" || a.Product == "" || a.Merchant == "" || a.Rate <= 0 || a.Rate > common.MaxWalletQuota {
		return ErrVibePoints
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&a).Error; err != nil {
			return err
		}
		var current VibePointAccount
		if err := lockForUpdate(tx).First(&current, "id = ?", a.ID).Error; err != nil {
			return err
		}
		if current.UserID != a.UserID || current.Merchant != a.Merchant || current.Product != a.Product || current.Rate != a.Rate {
			return ErrVibePoints
		}
		return tx.Model(&current).Updates(map[string]any{"next_check": 0, "watch_until": max(current.WatchUntil, a.WatchUntil)}).Error
	})
}

// ScheduleVibePointCheck 为本次已读快照安排下一次检查。付款码有效期和宽限期内加快检查，之后仍每天补查迟到的积分。
func ScheduleVibePointCheck(ctx context.Context, a VibePointAccount, now time.Time) error {
	delay := 24 * time.Hour
	if now.Unix() <= a.WatchUntil {
		delay = time.Minute
	}
	// 新购买可在查余额期间延长活跃窗口；旧任务不能将被唤醒的账户推迟到次日。
	return DB.WithContext(ctx).Model(&VibePointAccount{}).Where("id = ? AND watch_until = ? AND next_check = ?", a.ID, a.WatchUntil, a.NextCheck).Update("next_check", now.Add(delay).Unix()).Error
}

// PendingVibePointExchange 返回登录用户唯一的未决兑换，供刷新页面后继续查原单。
func PendingVibePointExchange(user int) (*VibePointExchange, error) {
	var r VibePointExchange
	err := DB.Where("active_buyer = ? AND user_id = ?", user, user).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &r, err
}

// StartVibePointExchange 冻结本次积分与额度的换算。并发或浏览器重试只能恢复原单，不能再开一笔未决兑换。
func StartVibePointExchange(user int, id, intent, merchant, product string, points, quota int) (*VibePointExchange, bool, error) {
	if user <= 0 || len(id) != 66 || len(intent) != 36 || merchant == "" || product == "" || points < 1 || points > 99999999 || quota <= 0 || quota > common.MaxWalletQuota {
		return nil, false, ErrVibePoints
	}
	// 同一浏览器意图即使已经结算也返回原单。不同意图遇到未决单时不能冒用其原请求号。
	lookup := func() (*VibePointExchange, bool, error) {
		old, err := GetVibePointExchange(user, id)
		if err != nil {
			return nil, false, err
		}
		if old.Merchant != merchant || old.Product != product || old.Points != points || old.Quota != quota {
			return nil, false, ErrVibePoints
		}
		return old, false, nil
	}
	if old, fresh, err := lookup(); !errors.Is(err, gorm.ErrRecordNotFound) {
		return old, fresh, err
	}
	if err := ValidateTopUpQuotaCapacity(user, quota); err != nil {
		return nil, false, err
	}
	r := &VibePointExchange{ID: id, Intent: intent, UserID: user, ActiveBuyer: &user, Merchant: merchant, Product: product, Reason: "兑换萝卜 API 调用额度", Points: points, Quota: quota, Status: "pending"}
	if err := DB.Create(r).Error; err != nil {
		// 唯一键竞争后仅接受同一买家的原意图；其他未决单会阻止创建，需另行查单。
		if old, fresh, readErr := lookup(); readErr == nil {
			return old, fresh, nil
		}
		return nil, false, err
	}
	return r, true, nil
}

// CloseMissingVibePointExchange 封存尚未落库的意图；若原请求抢先建单，则返回实际订单。
// 查不到加锁无法阻止晚到的原请求；用同一主键竞争，才可以让用户放心重新发起。
func CloseMissingVibePointExchange(user int, id, intent, merchant, product string) (*VibePointExchange, error) {
	row := &VibePointExchange{ID: id, UserID: user, Intent: intent, Merchant: merchant, Product: product, Status: "missing"}
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
		return nil, err
	}
	return GetVibePointExchange(user, id)
}

// GetVibePointExchange 只读取用户本人的兑换，避免查询或结算别人的权益。
func GetVibePointExchange(user int, id string) (*VibePointExchange, error) {
	var r VibePointExchange
	err := DB.Where("id = ? AND user_id = ?", id, user).Take(&r).Error
	return &r, err
}

// SaveVibePointReceipt 单独提交已验签的成功回执。即使钱包上限使后续入账回滚，也不能丢失已扣积分的事实。
func SaveVibePointReceipt(user int, id, merchant string, consumed, remaining int) error {
	if consumed < 1 || remaining < 0 {
		return ErrVibePoints
	}
	return DB.Model(&VibePointExchange{}).Where("id = ? AND user_id = ? AND merchant = ? AND points = ? AND status = ? AND consumed IS NULL", id, user, merchant, consumed, "pending").Updates(map[string]any{"consumed": consumed, "remaining": remaining}).Error
}

// FinishVibePointExchange 在一个事务中完成站内入账和流水。核销成功必须有已保存的回执；超限时下次只重试本地入账。
func FinishVibePointExchange(user int, id string, merchant string, succeeded bool) error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		var r VibePointExchange
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND merchant = ?", id, user, merchant).Take(&r).Error; err != nil {
			return err
		}
		if r.Status != "pending" {
			return nil
		}
		status := "failed"
		if succeeded {
			if r.Consumed == nil || *r.Consumed != r.Points || r.Remaining == nil || *r.Remaining < 0 {
				return ErrVibePoints
			}
			status = "credited"
		} else if r.Consumed != nil {
			// 成功回执已固化，迟到的失败响应不得覆盖。
			return ErrVibePoints
		}
		// 条件更新也是 SQLite 下的并发保护；后续额度写入失败会回滚占用状态。
		changed := tx.Model(&r).Where("status = ?", "pending").Updates(map[string]any{"status": status, "active_buyer": nil})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 || !succeeded {
			return nil
		}
		if err := creditTopUpQuota(tx, user, r.Quota, nil); err != nil {
			return err
		}
		var buyer User
		if err := tx.Select("quota").First(&buyer, user).Error; err != nil {
			return err
		}
		if err := tx.Model(&r).Update("balance_after", buyer.Quota).Error; err != nil {
			return err
		}
		return recordRetailMovement(tx, user, "vibe_redeem", r.ID, r.Quota, buyer.Quota)
	})
	if err == nil && succeeded {
		_ = invalidateUserCache(user)
	}
	return err
}
