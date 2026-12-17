package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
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

// 小时预计算覆盖全部模型和分组。只有直接按模型读取账号明细时才隔离模型，
// 避免窄查询覆盖完整结果。客户账单不能复用包含采购数据的管理员小计。
type usageHistoryKey struct {
	db          *gorm.DB
	user        string
	chargesOnly bool
	firstHour   int64
	model       string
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

// usageHistoryRevision 校验完整小时区间 [firstHour, endHour)，不依赖写入时钟。
// 小时行只增不删且版本单调递增，区间内的补单、改属和清理都会改变版本和。
func usageHistoryRevision(tx *gorm.DB, firstHour, endHour int64) (int64, error) {
	var revision int64
	if firstHour > 0 {
		// 近几小时和自定义范围只按主键读取选中区间的版本，不加载汇总 JSON 或其他时段。
		err := tx.Table("retail_usage_hours").Where("hour >= ? AND hour < ?", firstHour, endHour).
			Select("COALESCE(SUM(revision), 0)").Row().Scan(&revision)
		return revision, err
	}
	// 全部历史仍用版本总和减去尾部，通常只读当前小时一行。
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

// usePersonalHours 判断指定账号能否只读实扣小计。调用方必须在读取收据的同一快照内判断，
// 且仍按原始查询口径隔离缓存；首笔采购入账会触发对应小时失效。
func usePersonalHours(tx *gorm.DB, filter RetailUsageFilter) (bool, error) {
	if filter.ChargesOnly {
		return true, nil
	}
	// 全站有独立汇总，旧客户端传来的历史用户名不能推断成当前账号 ID。
	if id, err := strconv.Atoi(filter.User); err != nil || id <= 0 {
		return false, nil
	}
	// 没有任何采购凭据时，经营数据的已核实笔数必为零，不需要逐笔核对。
	hasCosts, err := hasUsageCosts(tx)
	return !hasCosts, err
}

// readHistory 在同一读快照复用从首个完整小时开始的小计。结束整点向后移动时只追加增量，
// 起点变化或结束时间缩短时重新计算；首尾两个零散区间始终按秒回查，不写入缓存。
func (totals usageTotals) readHistory(ctx context.Context, tx *gorm.DB, filter RetailUsageFilter) ([]retailUsageHour, error) {
	first, end := (filter.Start+3599)/3600, filter.End/3600
	key := usageHistoryKey{db: DB, user: filter.User, chargesOnly: filter.ChargesOnly, firstHour: first}
	cached, found := usageHistory.MustGet(key)
	personal, err := usePersonalHours(tx, filter)
	if err != nil {
		return nil, err
	}
	revision, err := usageHistoryRevision(tx, first, end)
	if err != nil {
		return nil, err
	}
	fullHit := found && cached.endHour == end && cached.revision == revision
	if filter.User != "" && !personal && filter.Model != "" && !fullHit {
		// 已有完整结果时直接筛选。明细首查则把模型条件下推到 SQL，跳过无关收据及采购核算。
		key.model = strings.ToLower(filter.Model)
		cached, found = usageHistory.MustGet(key)
	}
	if !found || cached.endHour > end {
		cached = usageHistorySnapshot{endHour: first}
	}
	previous := revision
	if cached.endHour > first && cached.endHour < end {
		// 追加前单独核验旧前缀，避免覆盖跨整点时迟到的历史补单。
		previous, err = usageHistoryRevision(tx, first, cached.endHour)
		if err != nil {
			return nil, err
		}
	}
	if cached.revision != previous {
		cached = usageHistorySnapshot{endHour: first}
	}
	history := cached.totals.cloneHistory()
	var updates []retailUsageHour
	if cached.endHour < end {
		window := RetailUsageFilter{Start: cached.endHour * 3600, End: end * 3600, User: filter.User, ChargesOnly: personal, Model: key.model}
		if filter.User == "" {
			if err := history.collectHours(ctx, tx, window, &updates); err != nil {
				return nil, err
			}
		} else if personal {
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
	// 两端可能在同一缓存键下逐秒移动。保留账号和经营口径，不把本次模型过滤带入完整汇总。
	for _, edge := range [][2]int64{{filter.Start, first * 3600}, {end * 3600, filter.End}} {
		if edge[0] >= edge[1] {
			continue
		}
		window := RetailUsageFilter{Start: edge[0], End: edge[1], User: filter.User, ChargesOnly: personal, Model: filter.Model}
		if err := totals.readReceipts(ctx, tx.Unscoped().Where("+logs.deleted_at IS NULL"), tx, window, nil); err != nil {
			return nil, err
		}
	}
	return updates, nil
}

// readHours 仅处理包含完整小时的窗口，在同一快照读取小计与原始收据。
func (totals usageTotals) readHours(ctx context.Context, filter RetailUsageFilter) error {
	var updates []retailUsageHour
	// SQLite 默认 _txlock=immediate 会让只读统计也排队等待写锁。此事务只读，
	// 显式使用延迟读快照，回填一律留到事务结束后，避免阻塞消费结算。
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		updates, err = totals.readHistory(ctx, tx, filter)
		return err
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
