package model

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type retailUserUsageHour struct {
	Hour     int64
	UserID   int
	Revision int64
	Payload  string
}

// preparePersonalHours 仅由 SQLite 同库的任务持有者调用。按小时由近到远补齐缺口，
// 每个小时只读一次日志，不按用户逐个扫描，也不把客户数据加载到全站缓存。
func preparePersonalHours(ctx context.Context, endHour int64) error {
	var missing []retailUsageHour
	err := DB.WithContext(ctx).Raw(`SELECT h.hour, h.revision FROM retail_usage_hours h
		LEFT JOIN retail_user_usage_hours done ON done.hour=h.hour AND done.user_id=0
		WHERE h.hour < ? AND (done.revision IS NULL OR done.revision <> h.revision)
		ORDER BY h.hour DESC`, endHour).Scan(&missing).Error
	if err != nil {
		return err
	}
	for _, hour := range missing {
		run, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := preparePersonalHour(DB.WithContext(run), hour)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// preparePersonalHour 仅在写回时短暂持有写锁。读取期间的补单或转移会递增小时版本，
// 旧结果不能覆盖新版本；即使空小时也要原子发布完成标记。
func preparePersonalHour(db *gorm.DB, hour retailUsageHour) error {
	stream, err := db.Raw(`SELECT user_id, model_name, other FROM logs
		WHERE type=? AND created_at>=? AND created_at<? AND +deleted_at IS NULL AND +user_id>0`,
		LogTypeConsume, hour.Hour*3600, (hour.Hour+1)*3600).Rows()
	if err != nil {
		return err
	}
	defer stream.Close()
	byUser := make(map[int]usageTotals)
	for stream.Next() {
		var id int
		var model sql.NullString
		var other sql.RawBytes
		if err := stream.Scan(&id, &model, &other); err != nil {
			return err
		}
		if byUser[id] == nil {
			byUser[id] = make(usageTotals)
		}
		byUser[id].addReceipt(model.String, other)
	}
	if err := stream.Err(); err != nil {
		return err
	}
	records := []retailUserUsageHour{{Hour: hour.Hour, Revision: hour.Revision}}
	for id, totals := range byUser {
		if len(totals) == 0 {
			continue
		}
		payload, err := common.Marshal(slices.Collect(maps.Values(totals)))
		if err != nil {
			return err
		}
		records = append(records, retailUserUsageHour{hour.Hour, id, hour.Revision, string(payload)})
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var current int64
		if err := tx.Table("retail_usage_hours").Select("revision").Where("hour = ?", hour.Hour).Row().Scan(&current); err != nil {
			return err
		}
		if current != hour.Revision {
			// 这段时间内的消费记录已改变，前台暂时读明细，下一轮重新计算。
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "hour"}, {Name: "user_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"revision", "payload"}),
		}).CreateInBatches(records, 128).Error
	})
}

// collectPersonalHours 在同一读快照内核对小时版本与账号。仅查询当前登录 ID 的实扣，
// 绝不能使用全站 payload 或按用户名猜测归属。非整点边界及未就绪的连续区间一次性回查明细。
func (totals usageTotals) collectPersonalHours(ctx context.Context, tx *gorm.DB, filter RetailUsageFilter) error {
	id, err := strconv.Atoi(filter.User)
	if err != nil || id <= 0 || !filter.ChargesOnly {
		return ErrRetailSettlement
	}
	readGap := func(start, end int64) error {
		if start >= end {
			return nil
		}
		// 保留账号和个人模式；模型、分组在合并后过滤，避免部分结果污染全历史缓存。
		window := RetailUsageFilter{Start: start, End: end, User: filter.User, ChargesOnly: true}
		return totals.readReceipts(ctx, tx.Unscoped().Where("+logs.deleted_at IS NULL"), tx, window, nil)
	}
	if !tx.Migrator().HasTable("retail_user_usage_hours") {
		// 蓝绿候选尚未接管任务，不能在查询时对正在服务的旧库执行迁移。
		return readGap(filter.Start, filter.End)
	}
	var hours []retailUsageHour
	err = tx.Raw(`SELECT h.hour, CASE WHEN done.revision=h.revision
			THEN COALESCE(personal.payload,'[]') ELSE '' END AS payload
		FROM retail_usage_hours h
		LEFT JOIN retail_user_usage_hours done ON done.hour=h.hour AND done.user_id=0
		LEFT JOIN retail_user_usage_hours personal ON personal.hour=h.hour
			AND personal.user_id=? AND personal.revision=h.revision
		WHERE h.hour>=? AND h.hour<? ORDER BY h.hour`,
		id, (filter.Start+3599)/3600, filter.End/3600).Scan(&hours).Error
	if err != nil {
		return err
	}
	// 单独查开头的不足一小时，避免它和远处的缺口拼成长窗口而放弃时间索引。
	start := (filter.Start + 3599) / 3600 * 3600
	if err := readGap(filter.Start, start); err != nil {
		return err
	}
	stop := start
	for _, hour := range hours {
		var rows []*RetailUsageCost
		if hour.Payload == "" || common.UnmarshalJsonStr(hour.Payload, &rows) != nil || rows == nil || slices.Contains(rows, nil) {
			// 无小时索引行表示该时段没有消费，可跨过空白合并回查。只在首个缺口确定起点，
			// 避免从 1970 年开始查，也避免每段有消费的日期都用 user_id 重扫个人历史。
			if start == stop {
				start = hour.Hour * 3600
			}
			stop = (hour.Hour + 1) * 3600
			continue
		}
		if err := readGap(start, stop); err != nil {
			return err
		}
		totals.mergeHour(rows)
		start = (hour.Hour + 1) * 3600
		stop = start
	}
	if err := readGap(start, stop); err != nil {
		return err
	}
	return readGap(filter.End/3600*3600, filter.End)
}
