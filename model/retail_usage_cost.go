package model

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// RetailUsageFilter 时间为 Unix 秒，左闭右开；全历史从 0 开始，仍尊重日志删除和保留策略。
type RetailUsageFilter struct {
	Start, End         int64
	Model, Group, User string
	ChargesOnly        bool
}

// RetailUsageCost 以历史产品 ID 和模型为粒度。金额均为人民币元，缺失与已确认零成本不同。
type RetailUsageCost struct {
	Product   string           `json:"product"`
	Group     string           `json:"group"`
	Model     string           `json:"model"`
	Requests  int64            `json:"requests"`
	Input     int64            `json:"input"`
	Cached    int64            `json:"cached"`
	Output    int64            `json:"output"`
	Sales     decimal.Decimal  `json:"sales"`
	Confirmed int64            `json:"confirmed"`
	Cost      *decimal.Decimal `json:"cost"`
	Profit    *decimal.Decimal `json:"profit"`
}

type usageReceipt struct {
	Product string `json:"retail_product"`
	Status  string `json:"retail_billing_status"`
	Actual  string `json:"retail_actual_cny"`
	Detail  *struct {
		Context *int64 `json:"context"`
		Cached  int64  `json:"cache_read"`
		Output  int64  `json:"output"`
	} `json:"retail_charge_breakdown"`
}

type usageTotals map[[2]string]*RetailUsageCost

// matches 按当前目录名称或历史产品 ID 匹配，不能用改名后的标签作为汇总键。
func (row *RetailUsageCost) matches(names logProductNames, modelText, groupText string) bool {
	row.Group = names[row.Product]
	if row.Group == "" {
		row.Group = row.Product
	}
	return (modelText == "" || strings.Contains(strings.ToLower(row.Model), modelText)) &&
		(groupText == "" || strings.Contains(strings.ToLower(row.Group), groupText) ||
			strings.Contains(strings.ToLower(row.Product), groupText))
}

// QueryRetailUsageCosts 按收据统计文本请求，不能按 Key 当前归属或当前售价重算过去的账。
// 个人查询只复用同一身份的历史小计，不从全站小时汇总推断个人费用。
func QueryRetailUsageCosts(ctx context.Context, filter RetailUsageFilter) ([]*RetailUsageCost, error) {
	if filter.ChargesOnly {
		// 客户入口只允许正整数 ID，不能因身份缺失而回退到全站或用户名查询。
		if id, err := strconv.Atoi(filter.User); err != nil || id <= 0 {
			return nil, ErrRetailSettlement
		}
	}
	names, err := readLogProductNames(ctx)
	if err != nil {
		return nil, err
	}
	totals := make(usageTotals)
	// 时间范围内至少包含一个完整小时才值得复用。版本表与账号归属触发器同时安装，
	// 蓝绿交接遇到旧库时宁可读原始收据，也不能缓存无法感知账号变更的小计。
	canReuse := DB == LOG_DB && common.UsingMainDatabase(common.DatabaseTypeSQLite) &&
		common.IsRetailSite() && (filter.Start+3599)/3600 < filter.End/3600 &&
		DB.WithContext(ctx).Migrator().HasTable("retail_usage_hours") &&
		DB.WithContext(ctx).Migrator().HasTable("retail_usage_history_state")
	if canReuse {
		err = totals.readHours(ctx, filter)
	} else {
		err = totals.readReceipts(ctx, visibleUsageLogs(true), DB, filter, nil)
	}
	if err != nil {
		return nil, err
	}
	modelText, groupText := strings.ToLower(filter.Model), strings.ToLower(filter.Group)
	rows := make([]*RetailUsageCost, 0, len(totals))
	for _, row := range totals {
		if !row.matches(names, modelText, groupText) {
			continue
		}
		// 覆盖率必须在跨小时合并后判断；任一小时缺账都不能对外展示部分毛利。
		if row.Confirmed == row.Requests && row.Cost != nil {
			profit := row.Sales.Sub(*row.Cost)
			row.Profit = &profit
		} else {
			row.Cost = nil
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(left, right int) bool {
		if rows[left].Product != rows[right].Product {
			return rows[left].Product < rows[right].Product
		}
		return rows[left].Model < rows[right].Model
	})
	return rows, nil
}

// addReceipt 让个人预计算与实时查询共用结算口径。无效或非文本收据不计入请求数，
// 只有有效记录才返回所属行，供管理员查询继续核对采购凭据。
func (totals usageTotals) addReceipt(model string, other []byte) *RetailUsageCost {
	var receipt usageReceipt
	if common.Unmarshal(other, &receipt) != nil || receipt.Status != "settled" || receipt.Product == "" {
		return nil
	}
	detail := receipt.Detail
	amount, parseErr := decimal.NewFromString(receipt.Actual)
	// 图片、视频和缺失计量字段的旧收据不能当作零输入文本。断流后实际结算的费用仍须计入。
	if detail == nil || detail.Context == nil || detail.Cached < 0 || detail.Cached > *detail.Context ||
		detail.Output < 0 || parseErr != nil || amount.IsNegative() {
		return nil
	}
	key := [2]string{receipt.Product, model}
	row := totals[key]
	if row == nil {
		row = &RetailUsageCost{Product: receipt.Product, Model: model}
		totals[key] = row
	}
	row.Requests++
	row.Input += *detail.Context
	row.Cached += detail.Cached
	row.Output += detail.Output
	row.Sales = row.Sales.Add(amount)
	return row
}

// hasUsageCosts 仅探测一条采购凭据。按账号查经营数据时必须在同一读快照内判断，
// 查询失败不能当作没有凭据，否则会错误地隐藏已核实的采购和利润。
func hasUsageCosts(db *gorm.DB) (bool, error) {
	var marker int
	err := db.Model(&RetailCost{}).Select("1").Limit(1).Scan(&marker).Error
	return marker != 0, err
}

// readReceipts 流式累加真实结算收据。需要预计算的小时独立存放，边界散单直接加入本次结果。
func (totals usageTotals) readReceipts(ctx context.Context, logs, main *gorm.DB, filter RetailUsageFilter, pending map[int64]usageTotals) error {
	query := logs.WithContext(ctx).Model(&Log{}).
		Where("type = ? AND created_at >= ? AND created_at < ?", LogTypeConsume, filter.Start, filter.End)
	if filter.User != "" {
		// 数字按用户 ID 精确查，用户名不作模糊匹配，避免混入相似账号的账单。
		if id, parseErr := strconv.Atoi(filter.User); parseErr == nil && id > 0 {
			if query.Dialector.Name() == "sqlite" && filter.End-filter.Start <= 24*3600 {
				// SQLite 偏好 user_id 等值索引，导致 6/24 小时经营查询也回表查完个人历史。
				// 日内窗口限制在时间索引内，长窗口保留用户索引，避免稀疏账号扫描全站历史。
				query = query.Where("+logs.user_id = ?", id)
			} else {
				query = query.Where("user_id = ?", id)
			}
		} else {
			query = query.Where("username = ?", filter.User)
		}
	}
	modelText := strings.ToLower(filter.Model)
	if modelText != "" && query.Dialector.Name() == "sqlite" {
		// instr 按字面匹配 % 和 _。SQLite lower 只处理 ASCII，非 ASCII 仍交给 Go 复核。
		query = query.Where("instr(lower(model_name), ?) > 0 OR length(CAST(model_name AS BLOB)) <> length(model_name)", modelText)
	}
	// 客户查询不接触采购表；管理员也只需探测一条凭据，空表无需逐请求关联尝试。
	var hasCosts bool
	if !filter.ChargesOnly {
		var err error
		hasCosts, err = hasUsageCosts(main.WithContext(ctx))
		if err != nil {
			return err
		}
	}
	split := hasCosts && DB != LOG_DB
	switch {
	case split:
		// 独立日志库（包括 ClickHouse）不能引用业务表，按固定数量的请求号回查主库。
		query = query.Select("model_name, other, request_id, 0, created_at")
	case hasCosts:
		// 由 request_id、attempt_id 索引定位本次请求，避免短时间窗口也先聚合全站历史尝试。
		cost := confirmedUsageCosts(ctx).Select(confirmedMinorSQL).Where("attempt.request_id = logs.request_id AND logs.request_id <> ''")
		query = query.Select("model_name, other, '', (?), created_at", cost)
	default:
		query = query.Select("model_name, other, '', 0, created_at")
	}
	stream, err := query.Rows()
	if err != nil {
		return err
	}
	defer stream.Close()
	requests := make(map[string]*RetailUsageCost)
	var model, requestID sql.NullString
	var other sql.RawBytes
	var minor sql.NullInt64
	var createdAt int64
	for stream.Next() {
		if err := stream.Scan(&model, &other, &requestID, &minor, &createdAt); err != nil {
			return err
		}
		if modelText != "" && !strings.Contains(strings.ToLower(model.String), modelText) {
			continue
		}
		target := totals
		if hour := pending[createdAt/3600]; hour != nil {
			target = hour
		}
		row := target.addReceipt(model.String, other)
		if row == nil {
			continue
		}
		if hasCosts && !split && minor.Valid {
			row.addConfirmedCost(minor.Int64)
		} else if split && requestID.String != "" {
			requests[requestID.String] = row
			if len(requests) == 500 {
				if err := addSplitUsageCosts(ctx, requests); err != nil {
					return err
				}
				clear(requests)
			}
		}
	}
	// 取消或读失败时绝不能把已经累加的部分记录作为完整结果返回。
	if err := stream.Err(); err != nil {
		return err
	}
	return addSplitUsageCosts(ctx, requests)
}

// 无尝试或任一重试缺账时返回 NULL。分库批查与同库标量子查询必须采用相同核算规则。
const confirmedMinorSQL = `CASE WHEN MIN(CASE WHEN attempt.cost_state = 'confirmed' AND cost.currency = 'CNY'
	AND cost.amount_minor >= 0 THEN 1 ELSE 0 END) = 1 THEN SUM(cost.amount_minor) END AS minor`

// confirmedUsageCosts 关联全部尝试和对应凭据，调用方必须限定请求号并按请求聚合。
func confirmedUsageCosts(ctx context.Context) *gorm.DB {
	// LEFT JOIN 保留未入账的失败重试。只有全部匹配人民币逐次凭据才允许求和，不能提前 WHERE 掉未知成本。
	return DB.WithContext(ctx).Table("retail_attempts AS attempt").
		Joins("LEFT JOIN retail_costs AS cost ON cost.attempt_id = attempt.id AND cost.kind = ? AND cost.channel_id = attempt.channel_id", "attempt")
}

// addConfirmedCost 仅接收完整核实的单笔请求金额；零分凭据也计入覆盖笔数。
func (row *RetailUsageCost) addConfirmedCost(minor int64) {
	amount := decimal.New(minor, -2)
	if row.Cost != nil {
		amount = amount.Add(*row.Cost)
	}
	row.Cost = &amount
	row.Confirmed++
}

// addSplitUsageCosts 日志独立部署时，用业务库聚合当前批次，避免跨库连接或持有全部请求号。
func addSplitUsageCosts(ctx context.Context, requests map[string]*RetailUsageCost) error {
	if len(requests) == 0 {
		return nil
	}
	ids := make([]string, 0, len(requests))
	for id := range requests {
		ids = append(ids, id)
	}
	var costs []struct {
		RequestID string
		Minor     *int64
	}
	err := confirmedUsageCosts(ctx).Select("attempt.request_id, "+confirmedMinorSQL).
		Where("attempt.request_id IN ?", ids).Group("attempt.request_id").Scan(&costs).Error
	if err != nil {
		return err
	}
	for _, cost := range costs {
		if row := requests[cost.RequestID]; row != nil && cost.Minor != nil {
			row.addConfirmedCost(*cost.Minor)
		}
	}
	return nil
}
