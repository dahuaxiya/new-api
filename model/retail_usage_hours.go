package model

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// retailUsageHour 只存按产品和模型合计的数值，不保存用户、请求号或日志正文。
// 空 payload 表示待计算，JSON 空数组则表示已核对且没有已结算文本收据。
type retailUsageHour struct {
	Hour     int64
	Revision int64
	Payload  string
}

// migrateRetailUsageHours 仅用于 SQLite 同库。先建按小时的主键索引，首次查询才解析存量收据。
// 在原业务事务内失效，才能覆盖其他进程补单、重试和日志清理，不能只依赖进程内计时器。
func migrateRetailUsageHours(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		existed := tx.Migrator().HasTable("retail_usage_hours")
		if err := tx.Exec(`CREATE TABLE IF NOT EXISTS retail_usage_hours (
			hour INTEGER PRIMARY KEY, revision INTEGER NOT NULL DEFAULT 1, payload TEXT NOT NULL DEFAULT ''
		)`).Error; err != nil {
			return err
		}
		// 触发器只改版本和清除旧汇总，不在写入日志时解析 JSON，也不改变钱包或采购账本。
		// 表名、动作和 OLD/NEW 均来自下列固定模板；SQLite 建触发器不支持绑定参数。
		const logChange = `INSERT INTO retail_usage_hours(hour)
			SELECT $.created_at / 3600 WHERE $.type = %d AND $.created_at >= 0
			ON CONFLICT(hour) DO UPDATE SET revision=revision+1, payload='';`
		const invalid = `UPDATE retail_usage_hours SET revision=revision+1, payload=''
			WHERE hour IN (SELECT created_at / 3600 FROM logs WHERE request_id <> '' AND request_id = `
		specs := []struct{ table, columns, change string }{
			{"logs", "created_at,type,deleted_at,other,model_name,request_id", fmt.Sprintf(logChange, LogTypeConsume)},
			{"retail_attempts", "id,request_id,channel_id,cost_state", invalid + `$.request_id);`},
			{"retail_costs", "attempt_id,channel_id,kind,currency,amount_minor", invalid + `(SELECT request_id FROM retail_attempts WHERE id=$.attempt_id));`},
		}
		var installed int64
		if err := tx.Table("sqlite_master").Where("type='trigger' AND name GLOB 'usage_hour_v1_*'").Count(&installed).Error; err != nil {
			return err
		}
		if existed && installed == int64(3*len(specs)) {
			return nil
		}
		// SQLite 重建源表可能移除触发器；恢复时不能信任缺少失效通知期间留下的汇总。
		if err := tx.Exec("UPDATE retail_usage_hours SET revision=revision+1, payload=''").Error; err != nil {
			return err
		}
		// 仅枚举可能有消费的小时，复用 (created_at,type) 覆盖索引。软删除在读取明细时过滤。
		if err := tx.Exec(`INSERT OR IGNORE INTO retail_usage_hours(hour)
			SELECT DISTINCT created_at / 3600 FROM logs WHERE type=? AND created_at>=0`, LogTypeConsume).Error; err != nil {
			return err
		}
		for _, spec := range specs {
			before := strings.ReplaceAll(spec.change, "$", "OLD")
			after := strings.ReplaceAll(spec.change, "$", "NEW")
			// 更新可能迁移时间或请求号，必须同时清除新旧归属。
			for _, action := range []struct{ event, body string }{
				{"INSERT", after}, {"DELETE", before}, {"UPDATE OF " + spec.columns, before + after},
			} {
				event, _, _ := strings.Cut(action.event, " ")
				ddl := fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS usage_hour_v1_%s_%s AFTER %s ON %s BEGIN %s END`,
					spec.table, event, action.event, spec.table, action.body)
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// mergeHour 累加而非平均命中率和单价。采购金额仍是内部小计，最终是否可见由全窗口的覆盖笔数决定。
func (totals usageTotals) mergeHour(rows []*RetailUsageCost) {
	for _, row := range rows {
		key := [2]string{row.Product, row.Model}
		sum := totals[key]
		if sum == nil {
			totals[key] = row
			continue
		}
		sum.Requests += row.Requests
		sum.Input += row.Input
		sum.Cached += row.Cached
		sum.Output += row.Output
		sum.Sales = sum.Sales.Add(row.Sales)
		sum.Confirmed += row.Confirmed
		if row.Cost != nil {
			amount := *row.Cost
			if sum.Cost != nil {
				amount = amount.Add(*sum.Cost)
			}
			sum.Cost = &amount
		}
	}
}

// readHours 在同一快照读取已算小时与原始收据。两端不完整的小时只读取指定秒数，绝不回填。
func (totals usageTotals) readHours(ctx context.Context, filter RetailUsageFilter) error {
	first, end := (filter.Start+3599)/3600, filter.End/3600
	var updates []retailUsageHour
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var hours []retailUsageHour
		if err := tx.Where("hour >= ? AND hour < ?", first, end).Order("hour").Find(&hours).Error; err != nil {
			return err
		}
		pending := make(map[int64]usageTotals)
		// 合并连续缺口，首次查询整段只扫一次。没有消费日志的完整小时没有索引行，无需查明细。
		start, stop := filter.Start, first*3600
		for _, hour := range hours {
			var rows []*RetailUsageCost
			if hour.Payload == "" || common.UnmarshalJsonStr(hour.Payload, &rows) != nil || rows == nil || slices.Contains(rows, nil) {
				pending[hour.Hour] = make(usageTotals)
				updates = append(updates, hour)
				stop = (hour.Hour + 1) * 3600
				continue
			}
			if err := totals.readGap(ctx, tx, start, stop, pending); err != nil {
				return err
			}
			totals.mergeHour(rows)
			start, stop = (hour.Hour+1)*3600, (hour.Hour+1)*3600
		}
		if end*3600 < filter.End {
			if start == stop {
				start = end * 3600
			}
			stop = filter.End
		}
		if err := totals.readGap(ctx, tx, start, stop, pending); err != nil {
			return err
		}
		for index := range updates {
			hour := &updates[index]
			rows := slices.Collect(maps.Values(pending[hour.Hour]))
			if rows == nil {
				rows = []*RetailUsageCost{}
			}
			// 合并会修改小计对象，必须先序列化单小时数据，以免把前面小时的金额写回。
			payload, err := common.Marshal(rows)
			if err != nil {
				return err
			}
			hour.Payload = string(payload)
			totals.mergeHour(rows)
		}
		return nil
	})
	if err != nil || len(updates) == 0 {
		return err
	}
	// 释放读快照后每批只发一条语句，避免升级读锁或长时间占用 SQLite 唯一写连接。
	for batch := range slices.Chunk(updates, 64) {
		if err := saveUsageHours(DB.WithContext(ctx), batch); err != nil {
			// 写入冲突或只读库不影响已核对的结果，下次查询重新计算。取消则不能返回成功。
			return ctx.Err()
		}
	}
	return nil
}

// saveUsageHours 只在来源版本仍与读快照相同时回填。并发补账或删除已递增版本，不能覆盖新账。
func saveUsageHours(db *gorm.DB, hours []retailUsageHour) error {
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "hour"}},
		DoUpdates: clause.AssignmentColumns([]string{"payload"}),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "retail_usage_hours.revision = excluded.revision"}}},
	}).Create(&hours).Error
}

// readGap 只在时间窗口存在未覆盖的秒数时读取明细。始终使用同一事务和 SQLite 软删除条件。
func (totals usageTotals) readGap(ctx context.Context, tx *gorm.DB, start, end int64, pending map[int64]usageTotals) error {
	if start >= end {
		return nil
	}
	logs := tx.Unscoped().Where("+logs.deleted_at IS NULL")
	return totals.readReceipts(ctx, logs, tx, RetailUsageFilter{Start: start, End: end}, pending)
}
