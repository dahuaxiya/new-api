package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/samber/hot"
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

// 历史小计不按模型或分组拆缓存；这两个条件可以在最终合并后应用。
// 同一账号的客户账单也不能复用包含采购数据的管理员小计。
type usageHistoryKey struct {
	db          *gorm.DB
	user        string
	chargesOnly bool
}

type usageHistorySnapshot struct {
	endHour  int64
	revision int64
	totals   usageTotals
}

var usageHistory = hot.NewHotCache[usageHistoryKey, usageHistorySnapshot](hot.LRU, 128).
	WithTTL(2 * time.Hour).Build()

// WarmRetailUsageHistory 只在接管后台任务后预计算完整小时，不阻塞启动，也不加载客户目录。
// 失败时仍可按需查询；每轮限制时间，停机或失去任务所有权时沿用调用方的取消信号。
func WarmRetailUsageHistory(ctx context.Context) {
	if !common.OwnsScheduledTasks() || !common.IsRetailSite() || DB != LOG_DB || !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return
	}
	for ctx.Err() == nil {
		now := time.Now()
		window := RetailUsageFilter{End: now.Truncate(time.Hour).Unix()}
		err := prepareRetailUsageHistory(ctx, window)
		if err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("failed to prepare retail usage history: %s", err.Error()))
		}
		// 以本轮截止点为准，避免首次回填跨过整点后漏掉下一个小时。
		next := now.Truncate(time.Hour).Add(time.Hour + time.Minute)
		if err != nil {
			next = time.Now().Add(time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
	}
}

// prepareRetailUsageHistory 仅由任务持有者调用。蓝绿槽位以从节点启动，不会执行主库迁移；
// 旧进程退出后才允许在已有小时索引上补建版本表和通知，不能在候选预热期间改库。
func prepareRetailUsageHistory(ctx context.Context, window RetailUsageFilter) error {
	run, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db := DB.WithContext(run)
	if !db.Migrator().HasTable("retail_usage_history_state") || !db.Migrator().HasTable("retail_user_usage_hours") {
		// 缺失旧索引或触发器时不能在接管过程中扫描全库修复。保留明细查询，等待单独处理。
		var installed int64
		if err := db.Table("sqlite_master").Where("type='trigger' AND name GLOB 'usage_hour_v1_*'").Count(&installed).Error; err != nil {
			return err
		}
		if installed != 9 || !db.Migrator().HasTable("retail_usage_hours") {
			return fmt.Errorf("retail usage hour index is incomplete")
		}
		if err := migrateRetailUsageHours(db); err != nil {
			return err
		}
	}
	// 表和触发器就绪后，两类汇总互不依赖。全站核算采购超时不能让个人回填永远排不上，
	// 个人任务沿用外层的停机信号并按小时限时。任一失败都要通知调度器重试。
	siteErr := make(usageTotals).readHours(run, window)
	cancel()
	return errors.Join(siteErr, preparePersonalHours(ctx, window.End/3600))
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
		if err := tx.Exec(`CREATE TABLE IF NOT EXISTS retail_usage_history_state (
			id INTEGER PRIMARY KEY CHECK (id = 1), revision INTEGER NOT NULL
		)`).Error; err != nil {
			return err
		}
		// 新表只存个人计量与实扣，不在大日志表上同步建索引。user_id=0 是整小时完成标记，
		// 用来区分“该账号没有消费”和“尚未回填”，绝不作为查询账号。
		if err := tx.Exec(`CREATE TABLE IF NOT EXISTS retail_user_usage_hours (
			hour INTEGER NOT NULL, user_id INTEGER NOT NULL, revision INTEGER NOT NULL,
			payload TEXT NOT NULL, PRIMARY KEY(hour, user_id)
		) WITHOUT ROWID`).Error; err != nil {
			return err
		}
		// 小时索引只增不删。首次升级时一次性记录版本总和，之后只累加变更量；
		// 不重建旧小时，也不为每笔采购再查一次日志。仅回填 payload 不改变版本。
		for _, statement := range []string{
			`INSERT OR IGNORE INTO retail_usage_history_state(id, revision)
			 SELECT 1, (SELECT COALESCE(SUM(revision), 0) FROM retail_usage_hours)
			 WHERE NOT EXISTS (SELECT 1 FROM retail_usage_history_state WHERE id=1)`,
			`CREATE TRIGGER IF NOT EXISTS usage_history_insert AFTER INSERT ON retail_usage_hours
			 BEGIN UPDATE retail_usage_history_state SET revision=revision+NEW.revision WHERE id=1; END`,
			`CREATE TRIGGER IF NOT EXISTS usage_history_update AFTER UPDATE OF revision ON retail_usage_hours
			 BEGIN UPDATE retail_usage_history_state SET revision=revision+NEW.revision-OLD.revision WHERE id=1; END`,
		} {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		// 旧触发器只跟踪金额和时间。个人汇总还须在收据归属改变时失效；
		// 独立安装可保留已预计算的小时，旧进程写入也会触发。
		if err := tx.Exec(`CREATE TRIGGER IF NOT EXISTS usage_owner_v1
			AFTER UPDATE OF user_id,username ON logs
			WHEN OLD.user_id IS NOT NEW.user_id OR OLD.username IS NOT NEW.username
			BEGIN
				UPDATE retail_usage_hours SET revision=revision+1
				WHERE hour IN (OLD.created_at / 3600, NEW.created_at / 3600);
			END`).Error; err != nil {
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

// usageHistoryRevision 读取截止整点之前的版本。按小时主键只扣除缓存范围之外的尾部，
// 通常仅一行。以查询快照为准，不依赖写入时钟，避免整点前写、整点后提交导致漏账。
func usageHistoryRevision(tx *gorm.DB, endHour int64) (int64, error) {
	var revision int64
	err := tx.Table("retail_usage_history_state").Where("id = 1").
		Select("revision - (SELECT COALESCE(SUM(revision), 0) FROM retail_usage_hours WHERE hour >= ?)", endHour).
		Row().Scan(&revision)
	return revision, err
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

// cloneHistory 隔离每次查询可变的分组合计。Decimal 的加减返回新值，Cost 也只替换指针。
func (totals usageTotals) cloneHistory() usageTotals {
	copyTotals := make(usageTotals, len(totals))
	for key, row := range totals {
		value := *row
		copyTotals[key] = &value
	}
	return copyTotals
}

// readHistory 在同一个 SQLite 快照内校验历史版本、补齐跨过的整小时并读取当前小时。
// 只在跨整点时额外校验旧前缀。不能拿新窗口的版本号验证旧缓存，否则每小时都得重算。
func (totals usageTotals) readHistory(ctx context.Context, tx *gorm.DB, filter RetailUsageFilter) ([]retailUsageHour, error) {
	key := usageHistoryKey{DB, filter.User, filter.ChargesOnly}
	cached, found := usageHistory.MustGet(key)
	end := filter.End / 3600
	if !found || cached.endHour > end {
		cached = usageHistorySnapshot{}
	}
	revision, err := usageHistoryRevision(tx, end)
	if err != nil {
		return nil, err
	}
	previous := revision
	if cached.endHour > 0 && cached.endHour < end {
		previous, err = usageHistoryRevision(tx, cached.endHour)
		if err != nil {
			return nil, err
		}
	}
	if cached.revision != previous {
		cached = usageHistorySnapshot{}
	}
	history := cached.totals.cloneHistory()
	var updates []retailUsageHour
	if cached.endHour < end {
		// 全站小计不能拆分到个人。个人查询按登录 ID 取小时小计，管理员筛选用户还需从明细核对采购。
		window := RetailUsageFilter{Start: cached.endHour * 3600, End: end * 3600, User: filter.User, ChargesOnly: filter.ChargesOnly}
		if filter.User == "" {
			if err := history.collectHours(ctx, tx, window, &updates); err != nil {
				return nil, err
			}
		} else if filter.ChargesOnly {
			if err := history.collectPersonalHours(ctx, tx, window); err != nil {
				return nil, err
			}
		} else if err := history.readReceipts(ctx, tx.Unscoped().Where("+logs.deleted_at IS NULL"), tx, window, nil); err != nil {
			return nil, err
		}
		// 限制高基数账号占用；不缓存半小时或查询失败的结果。并发旧快照即使后写也须重新验版本。
		if len(history) <= 2048 {
			usageHistory.Set(key, usageHistorySnapshot{end, revision, history.cloneHistory()})
		}
	}
	maps.Copy(totals, history)
	if filter.End > end*3600 {
		filter.Start, filter.Model = end*3600, ""
		if err := totals.readReceipts(ctx, tx.Unscoped().Where("+logs.deleted_at IS NULL"), tx, filter, nil); err != nil {
			return nil, err
		}
	}
	return updates, nil
}

// readHours 在同一快照读取已算小时与原始收据。两端不完整的小时只读取指定秒数，绝不回填。
func (totals usageTotals) readHours(ctx context.Context, filter RetailUsageFilter) error {
	var updates []retailUsageHour
	// SQLite 默认 _txlock=immediate 会让只读统计也排队等待写锁。此事务只读，
	// 显式使用延迟读快照，回填一律留到事务结束后，避免阻塞消费结算。
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if filter.Start == 0 {
			var err error
			updates, err = totals.readHistory(ctx, tx, filter)
			return err
		}
		if filter.ChargesOnly {
			return totals.collectPersonalHours(ctx, tx, filter)
		}
		return totals.collectHours(ctx, tx, filter, &updates)
	}, &sql.TxOptions{ReadOnly: true})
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

// collectHours 仅合并全站窗口，待回填的完整小时交给调用者在释放读快照后写入。
func (totals usageTotals) collectHours(ctx context.Context, tx *gorm.DB, filter RetailUsageFilter, updates *[]retailUsageHour) error {
	first, end := (filter.Start+3599)/3600, filter.End/3600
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
			*updates = append(*updates, hour)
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
	for index := range *updates {
		hour := &(*updates)[index]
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
