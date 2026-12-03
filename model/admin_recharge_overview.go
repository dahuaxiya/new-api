package model

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// RechargeFigures separates successful orders from evidence of cash payment and actual wallet credit.
type RechargeFigures struct {
	Paid    int64 `json:"paid"`
	Pending int64 `json:"pending"`
	Credit  int64 `json:"credit"`
	Cents   int64 `json:"cents"`
	Missing int64 `json:"missing"`
}
type RechargeAccount struct {
	ID              int    `json:"id"`
	Username        string `json:"username"`
	RechargeFigures `gorm:"embedded"`
}
type RechargeOverview struct {
	Items           []RechargeAccount `json:"items" gorm:"-"`
	Users           int64             `json:"users"`
	Payers          int64             `json:"payers"`
	RechargeFigures `gorm:"embedded"`
	Unit            float64 `json:"unit" gorm:"-"`
}

// ReadAdminRechargeOverview includes zero-recharge accounts. Totals and rows share the same authorized scope and database snapshot.
func ReadAdminRechargeOverview(ctx context.Context, actor int, keyword string, page int) (RechargeOverview, error) {
	result := RechargeOverview{Items: []RechargeAccount{}, Unit: common.QuotaPerUnit}
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if DB.Dialector.Name() == "sqlite" {
		opts = &sql.TxOptions{}
	}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var op User
		err := tx.Select("id,role,status").First(&op, actor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (op.Status != common.UserStatusEnabled || op.Role < common.RoleAdminUser)) {
			return ErrAdminTokenForbidden
		}
		if err != nil {
			return err
		}
		// Aggregate wallet receipts per order first. A subscription can mirror a successful top-up, but never credits the wallet.
		receipts := tx.Model(&RetailWalletMovement{}).Select("user_id,reference,SUM(delta) AS credit").Where("kind = ?", "other_topup").Group("user_id,reference")
		accounts := tx.Model(&User{}).Select(`users.id,users.username,
 SUM(CASE WHEN t.status='success' THEN 1 ELSE 0 END) AS paid,
 SUM(CASE WHEN t.status='pending' THEN 1 ELSE 0 END) AS pending,
 SUM(CASE WHEN t.status='success' THEN COALESCE(w.quota,m.credit,0) ELSE 0 END) AS credit,
 SUM(CASE WHEN t.status='success' THEN COALESCE(w.price_cents,0) ELSE 0 END) AS cents,
 SUM(CASE WHEN t.status='success' AND w.quota IS NULL AND m.credit IS NULL THEN 1 ELSE 0 END) AS missing`).
			Joins(`LEFT JOIN top_ups t ON t.user_id=users.id AND t.status IN ('success','pending') AND NOT EXISTS (SELECT 1 FROM subscription_orders s WHERE s.trade_no=t.trade_no)`).
			Joins(`LEFT JOIN wallet_payments w ON w.order_id=t.trade_no AND w.user_id=t.user_id AND t.payment_provider=? AND w.status='paid'`, PaymentProviderAlipayOfficial).
			Joins(`LEFT JOIN (?) m ON m.user_id=t.user_id AND m.reference=t.trade_no`, receipts).Group("users.id,users.username")
		if op.Role != common.RoleRootUser {
			accounts = accounts.Where("(users.id=? OR users.role<?)", actor, op.Role)
		}
		if keyword != "" {
			pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(keyword)) + "%"
			id, _ := strconv.Atoi(keyword)
			accounts = accounts.Where("(LOWER(users.username) LIKE ? ESCAPE '!' OR users.id=?)", pattern, id)
		}
		// The cards cover every matching account, independently of the current page. Missing receipts contribute to counts only.
		if err := tx.Table("(?) a", accounts).Select(`COUNT(*) AS users,COALESCE(SUM(CASE WHEN paid>0 THEN 1 ELSE 0 END),0) AS payers,COALESCE(SUM(paid),0) AS paid,COALESCE(SUM(pending),0) AS pending,COALESCE(SUM(credit),0) AS credit,COALESCE(SUM(cents),0) AS cents,COALESCE(SUM(missing),0) AS missing`).Scan(&result).Error; err != nil {
			return err
		}
		return tx.Table("(?) a", accounts).Order("credit DESC, paid DESC, id ASC").Offset((page - 1) * 20).Limit(20).Scan(&result.Items).Error
	}, opts)
	return result, err
}
