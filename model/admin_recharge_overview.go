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

// RechargeFigures 的成功笔数和到账额度包含积分核销；实付金额以分为单位，只认官方支付凭据。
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
	DisplayName     string `json:"display_name"`
	RechargeFigures `gorm:"embedded"`
}
type RechargeOverview struct {
	Items           []RechargeAccount `json:"items" gorm:"-"`
	Users           int64             `json:"users"`
	Payers          int64             `json:"payers"`
	RechargeFigures `gorm:"embedded"`
	Unit            float64 `json:"unit" gorm:"-"`
}

// adminRechargeOwners limits financial reports to the same live accounts as the administrator's user overview.
func adminRechargeOwners(tx *gorm.DB, actor int, keyword string) (*gorm.DB, error) {
	var op User
	err := tx.Select("id,role,status").First(&op, actor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (op.Status != common.UserStatusEnabled || op.Role < common.RoleAdminUser)) {
		return nil, ErrAdminTokenForbidden
	}
	if err != nil {
		return nil, err
	}
	owners := tx.Model(&User{})
	if op.Role != common.RoleRootUser {
		owners = owners.Where("(users.id=? OR users.role<?)", actor, op.Role)
	}
	if keyword != "" {
		id, _ := strconv.Atoi(keyword)
		// 昵称可重名，搜索返回全部匹配账户；旧链接仍可按登录名或 ID 查询。
		pattern := rechargeSearchPattern(keyword)
		owners = owners.Where("(LOWER(users.display_name) LIKE ? ESCAPE '!' OR LOWER(users.username) LIKE ? ESCAPE '!' OR users.id=?)", pattern, pattern, id)
	}
	return owners, nil
}

// rechargeSearchPattern treats wildcards in real usernames and order numbers as literal characters across all supported databases.
func rechargeSearchPattern(value string) string {
	return "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(value)) + "%"
}

// rechargeSnapshot keeps counts and details consistent when a payment arrives during pagination queries.
func rechargeSnapshot(ctx context.Context, read func(*gorm.DB) error) error {
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if DB.Dialector.Name() == "sqlite" {
		opts = &sql.TxOptions{}
	}
	return DB.WithContext(ctx).Transaction(read, opts)
}

// RechargeRecord 仅供读取。积分核销没有逐笔支付价格，旧订单金额字段保持零值，展示时只使用实际入账额度。
type RechargeRecord struct {
	TopUp       `gorm:"embedded"`
	CreditQuota int64 `json:"credit_quota,omitempty"`
}

// retailRechargeRecords 合并零售钱包的支付订单与积分入账。owner 和 since 为零分别表示不限用户和时间；
// 全站调用方必须再关联可管理的用户范围。先合并再分页，避免每个来源各取一页导致漏单。
func retailRechargeRecords(tx *gorm.DB, owner int, since int64) *gorm.DB {
	// 订阅购买可能镜像为支付订单，但不会增加钱包余额。
	orders := tx.Model(&TopUp{}).
		Select(`id,user_id,trade_no,create_time,complete_time,amount,money,payment_method,payment_provider,status,NULL AS credit_quota`).
		Where("NOT EXISTS (SELECT 1 FROM subscription_orders s WHERE s.trade_no=top_ups.trade_no)")

	// 一次核销可能覆盖多笔购买。只认同用户、同流水号、同额度的已入账记录；
	// 按核销号合并重复凭据，负数展示 ID 与支付订单隔离，不产生可补单的 top_ups 行。
	credits := tx.Table("retail_wallet_movements m").
		Select(`-MIN(m.id) AS id,m.user_id,m.reference AS trade_no,MIN(m.created_at) AS create_time,
 MIN(m.created_at) AS complete_time,0 AS amount,0 AS money,'vibe_points' AS payment_method,
 'vibe_points' AS payment_provider,'success' AS status,m.delta AS credit_quota`).
		Joins("JOIN vibe_point_exchanges v ON v.id=m.reference AND v.user_id=m.user_id AND v.quota=m.delta").
		Where("m.kind='vibe_redeem' AND m.delta>0 AND v.status='credited'").
		Group("m.user_id,m.reference,m.delta")
	// 指定用户时先限定两个来源的范围，无需汇总整站流水。
	if owner > 0 {
		orders = orders.Where("user_id=?", owner)
		credits = credits.Where("m.user_id=?", owner)
	}
	if since > 0 {
		orders = orders.Where("create_time>=?", since)
		// 只按首次入账时间判断是否在窗口内，不能让补录的重复凭据把历史核销变成新充值。
		credits = credits.Having("MIN(m.created_at)>=?", since)
	}
	return tx.Raw("? UNION ALL ?", orders, credits)
}

// ReadRetailTopUps 读取充值弹窗的一页记录。个人查询必须传本人 ID 且只查最近 30 天；
// 管理员查询必须传操作人 ID，只有全站查询才允许省略目标用户。
func ReadRetailTopUps(ctx context.Context, admin, owner int, keyword string, page *common.PageInfo) ([]RechargeRecord, int64, error) {
	if admin < 0 || owner < 0 || (admin == 0 && owner == 0) || page == nil || page.Page < 1 || page.PageSize < 1 {
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	pattern, err := sanitizeLikePattern(keyword)
	if err != nil {
		return nil, 0, err
	}
	items := []RechargeRecord{}
	var total int64
	err = rechargeSnapshot(ctx, func(tx *gorm.DB) error {
		var since int64
		if admin == 0 {
			since = topUpQueryCutoff()
		}
		query := tx.Table("(?) t", retailRechargeRecords(tx, owner, since))
		if admin > 0 {
			// 钱包弹窗与管理员流水使用相同的可见范围，不能通过旧的全站查单入口看到同级账户。
			owners, err := adminRechargeOwners(tx, admin, "")
			if err != nil {
				return err
			}
			query = query.Where("t.user_id IN (?)", owners.Select("users.id"))
		}
		countQuery := query
		if keyword != "" {
			// 保留原弹窗的精确匹配与显式 % 模糊搜索约定。
			query = query.Where("t.trade_no LIKE ? ESCAPE '!'", pattern)
			// 限制参与计数的匹配行，而不是给 COUNT 的单行结果加 LIMIT；不要改变明细的投影和排序。
			hits := query.Session(&gorm.Session{}).Select("1").Limit(searchTopUpCountHardLimit)
			countQuery = tx.Table("(?) hits", hits)
		}
		if err := countQuery.Count(&total).Error; err != nil {
			return err
		}
		offset := page.GetStartIdx()
		if offset < 0 || int64(offset) >= total {
			return nil
		}
		limit := min(page.GetPageSize(), int(total)-offset)
		return query.Order("t.create_time DESC,t.id DESC").Offset(offset).Limit(limit).Scan(&items).Error
	})
	return items, total, err
}

// ReadAdminRechargeOverview 在同一快照中汇总可见用户的全部充值，保留没有充值的账户，并返回到账额度的换算单位。
func ReadAdminRechargeOverview(ctx context.Context, actor int, keyword string, page int) (RechargeOverview, error) {
	var result RechargeOverview
	err := rechargeSnapshot(ctx, func(tx *gorm.DB) error {
		accounts, err := adminRechargeOwners(tx, actor, keyword)
		if err != nil {
			return err
		}
		// 积分已在合并时核对流水，只参与到账统计；旧支付订单仍按渠道匹配凭据，不能用积分反推实付。
		receipts := tx.Model(&RetailWalletMovement{}).Select("user_id,reference,SUM(delta) AS credit").Where("kind = ?", "other_topup").Group("user_id,reference")
		accounts = accounts.Select(`users.id,users.username,users.display_name,
 SUM(CASE WHEN t.status='success' THEN 1 ELSE 0 END) AS paid,
 SUM(CASE WHEN t.status='pending' THEN 1 ELSE 0 END) AS pending,
 SUM(CASE WHEN t.status='success' THEN COALESCE(t.credit_quota,w.quota,m.credit,0) ELSE 0 END) AS credit,
 SUM(CASE WHEN t.status='success' THEN COALESCE(w.price_cents,0) ELSE 0 END) AS cents,
 SUM(CASE WHEN t.status='success' AND t.credit_quota IS NULL AND w.quota IS NULL AND m.credit IS NULL THEN 1 ELSE 0 END) AS missing`).
			Joins(`LEFT JOIN (?) t ON t.user_id=users.id AND t.status IN ('success','pending')`, retailRechargeRecords(tx, 0, 0)).
			Joins(`LEFT JOIN wallet_payments w ON w.order_id=t.trade_no AND w.user_id=t.user_id AND t.payment_provider=? AND w.status='paid'`, PaymentProviderAlipayOfficial).
			Joins(`LEFT JOIN (?) m ON m.user_id=t.user_id AND m.reference=t.trade_no`, receipts).Group("users.id,users.username,users.display_name")
		// The cards cover every matching account, independently of the current page. Missing receipts contribute to counts only.
		if err := tx.Table("(?) a", accounts).Select(`COUNT(*) AS users,COALESCE(SUM(CASE WHEN paid>0 THEN 1 ELSE 0 END),0) AS payers,COALESCE(SUM(paid),0) AS paid,COALESCE(SUM(pending),0) AS pending,COALESCE(SUM(credit),0) AS credit,COALESCE(SUM(cents),0) AS cents,COALESCE(SUM(missing),0) AS missing`).Scan(&result).Error; err != nil {
			return err
		}
		// GORM 的 Scan 会先清零整个结构体，包括不在查询列中的 Unit。必须在汇总后填入，否则前端会除以零。
		result.Unit = common.QuotaPerUnit
		return tx.Table("(?) a", accounts).Order("credit DESC, paid DESC, id ASC").Offset((page - 1) * 20).Limit(20).Scan(&result.Items).Error
	})
	return result, err
}

// RechargeStreamOrder adds the account name to the same order fields returned by the per-user history.
type RechargeStreamOrder struct {
	RechargeRecord `gorm:"embedded"`
	Username       string `json:"username"`
	DisplayName    string `json:"display_name"`
}
type RechargeStream struct {
	Items []RechargeStreamOrder `json:"items"`
	Total int64                 `json:"total"`
}

// ReadAdminRechargeStream 对可见账户的订单和积分入账统一筛选、计数和分页，同秒按展示 ID 稳定排序。
func ReadAdminRechargeStream(ctx context.Context, actor int, user, trade, status string, page int) (RechargeStream, error) {
	result := RechargeStream{Items: []RechargeStreamOrder{}}
	err := rechargeSnapshot(ctx, func(tx *gorm.DB) error {
		q, err := adminRechargeOwners(tx, actor, user)
		if err != nil {
			return err
		}
		q = q.Joins("JOIN (?) t ON t.user_id=users.id", retailRechargeRecords(tx, 0, 0))
		if trade != "" {
			q = q.Where("LOWER(t.trade_no) LIKE ? ESCAPE '!'", rechargeSearchPattern(trade))
		}
		if status != "" {
			q = q.Where("t.status=?", status)
		}
		if err := q.Count(&result.Total).Error; err != nil {
			return err
		}
		return q.Select("t.*,users.username,users.display_name").Order("t.create_time DESC,t.id DESC").Offset((page - 1) * 20).Limit(20).Scan(&result.Items).Error
	})
	return result, err
}
