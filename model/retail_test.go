package model

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestRetailUsageCostDatabases 验证密集同秒日志、历史归属、同库与分库采购聚合结果一致。
func TestRetailUsageCostDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			t.Setenv("SITE_MODE", "retail")
			t.Setenv("LOG_SQL_DSN", "")
			// 从空库连续启动两次，非 SQLite 方言不应安装依赖同库触发器的汇总结构。
			require.NoError(t, migrateDB())
			require.NoError(t, migrateDB())
			require.Equal(t, dialect == "sqlite", db.Migrator().HasTable("retail_usage_hours"))
			require.NoError(t, db.Create(&RetailPriceState{ID: 1, Payload: `{"products":[{"id":"p1","name":"Main"}]}`}).Error)
			entry := Log{UserId: 9, Username: "alice", CreatedAt: 100, Type: LogTypeConsume, ModelName: "gpt-test", RequestId: "settled-one",
				Other: `{"retail_product":"p1","retail_billing_status":"settled","retail_actual_cny":"1.014567","retail_charge_breakdown":{"context":100,"cache_read":80,"output":7}}`}
			require.NoError(t, db.Create(&entry).Error)
			// 同一秒超过原来的 500 行批次，夹在两条结算记录中的待审核请求均不能贡献销售额。
			pending := make([]Log, 499)
			for index := range pending {
				pending[index] = Log{CreatedAt: 100, Type: LogTypeConsume, ModelName: "gpt-test",
					Other: `{"retail_product":"p1","retail_billing_status":"pending_review","retail_actual_cny":"2","retail_charge_breakdown":{"context":10}}`}
			}
			require.NoError(t, db.CreateInBatches(&pending, 30).Error)
			second := Log{UserId: 10, Username: "bob", CreatedAt: 100, Type: LogTypeConsume, ModelName: entry.ModelName, RequestId: "unknown",
				Other: `{"retail_product":"p1","retail_billing_status":"settled","retail_actual_cny":"0.01","retail_charge_breakdown":{"context":900,"cache_read":10,"output":3}}`}
			require.NoError(t, db.Create(&second).Error)
			second.Id, second.CreatedAt, second.ModelName = 0, 101, "other"
			require.NoError(t, db.Create(&second).Error)
			filter := RetailUsageFilter{End: 101}
			rows, err := QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Nil(t, rows[0].Cost)
			assert.Equal(t, "1.024567", rows[0].Sales.String())
			require.NoError(t, db.Create(&[]RetailAttempt{
				{ID: 1, RequestID: entry.RequestId, ChannelID: 1, State: "failed", CostState: "confirmed"},
				{ID: 2, RequestID: entry.RequestId, ChannelID: 2, State: "completed", CostState: "confirmed"},
				{ID: 3, RequestID: "unknown", ChannelID: 1, CostState: "unknown"},
				{ID: 4, RequestID: "unknown", ChannelID: 2, CostState: "confirmed"},
			}).Error)
			require.NoError(t, db.Create(&[]RetailCost{
				{Reference: "retry", AttemptID: 1, ChannelID: 1, Kind: "attempt", Currency: "CNY", AmountMinor: 12},
				{Reference: "final", AttemptID: 2, ChannelID: 2, Kind: "attempt", Currency: "CNY", AmountMinor: 38},
				{Reference: "partial", AttemptID: 4, ChannelID: 2, Kind: "attempt", Currency: "CNY", AmountMinor: 1},
			}).Error)
			rows, err = QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.EqualValues(t, 2, rows[0].Requests)
			assert.EqualValues(t, 1000, rows[0].Input)
			assert.EqualValues(t, 90, rows[0].Cached)
			assert.EqualValues(t, 10, rows[0].Output)
			assert.Equal(t, "1.024567", rows[0].Sales.String())
			assert.EqualValues(t, 1, rows[0].Confirmed)
			assert.Nil(t, rows[0].Profit)
			assert.Nil(t, rows[0].Cost)
			// 使用独立 GORM 句柄走分库查询，业务库只允许按已选中的请求号批量核算。
			LOG_DB = db.Session(&gorm.Session{NewDB: true})
			split, err := QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			require.Equal(t, rows, split)
			LOG_DB = db
			for _, user := range []string{"alice", "9"} {
				filter = RetailUsageFilter{Start: 100, End: 102, User: user, Group: "mai", Model: "GPT"}
				rows, err = QueryRetailUsageCosts(t.Context(), filter)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.NotNil(t, rows[0].Cost)
				require.NotNil(t, rows[0].Profit)
				assert.Equal(t, "0.5", rows[0].Cost.String())
				assert.Equal(t, "0.514567", rows[0].Profit.String())
			}
			require.NoError(t, db.Model(&RetailCost{}).Where("attempt_id = ?", 1).Update("currency", "USD").Error)
			rows, err = QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Nil(t, rows[0].Profit)
			require.NoError(t, db.Model(&RetailCost{}).Where("attempt_id IN ?", []int{1, 2}).
				Updates(map[string]any{"currency": "CNY", "amount_minor": 0}).Error)
			rows, err = QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.NotNil(t, rows[0].Cost)
			assert.True(t, rows[0].Cost.IsZero())
			assert.Equal(t, &rows[0].Sales, rows[0].Profit)
			filter.Model = "gpt%"
			rows, err = QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			assert.Empty(t, rows)
			filter.Model = ""
			filter.Group = "unlisted"
			rows, err = QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			assert.Empty(t, rows)
		})
	}
}

// TestRetailUsageHours 验证同库小时汇总经过补账、迟到收据和清理后仍与原始账单一致。
func TestRetailUsageHours(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("LOG_SQL_DSN", "separate")
	// 先在发布版已有的表中写入旧收据，再执行两次正常启动流程，验证历史数据不会漏算。
	require.NoError(t, db.AutoMigrate(&Log{}, &RetailAttempt{}, &RetailCost{}, &RetailPriceState{}))
	entry := Log{Type: LogTypeConsume, UserId: 7, ModelName: "GPT", RequestId: "early", CreatedAt: 3600,
		Other: `{"retail_product":"p1","retail_billing_status":"settled","retail_actual_cny":"0.12345678","retail_charge_breakdown":{"context":50,"cache_read":39}}`}
	require.NoError(t, db.Create(&entry).Error)
	// 分库模式不能维护跨库触发器，切回同库后必须从已有日志初始化。
	require.NoError(t, migrateDB())
	require.False(t, db.Migrator().HasTable("retail_usage_hours"))
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, migrateDB())
	require.NoError(t, migrateDB())
	require.True(t, db.Migrator().HasIndex(&Log{}, "idx_logs_request_id"))
	later := entry
	later.Id, later.UserId, later.CreatedAt, later.RequestId = 0, 8, 7210, "later"
	require.NoError(t, db.Create(&later).Error)
	window := RetailUsageFilter{End: 10800}
	// 第一次就带模型筛选。回填必须保存该小时的所有模型，而不是把筛选结果当作完整汇总。
	rows, err := QueryRetailUsageCosts(t.Context(), RetailUsageFilter{End: 10800, Model: "other"})
	require.NoError(t, err)
	assert.Empty(t, rows)
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "0.24691356", rows[0].Sales.String())
	assert.Nil(t, rows[0].Profit)
	var stale []retailUsageHour
	require.NoError(t, db.Order("hour").Find(&stale).Error)
	require.Len(t, stale, 2)
	require.NotEmpty(t, stale[0].Payload)
	require.NoError(t, db.Create(&[]RetailAttempt{
		{ID: 1, ChannelID: 1, RequestID: entry.RequestId, CostState: "unknown"},
		{ID: 2, ChannelID: 1, RequestID: later.RequestId, CostState: "unknown"},
	}).Error)
	for index, reference := range []string{"first", "second"} {
		attempt := index + 1
		require.NoError(t, RecordRetailCost(RetailCost{ActorID: 1, Reference: reference,
			AttemptID: attempt, Kind: "attempt", Currency: "CNY", ChannelID: 1, AmountMinor: 10}))
		// 模拟另一个查询在补账前取得快照、补账后才批量回填。旧版本不能覆盖已入账的采购成本。
		require.NoError(t, saveUsageHours(db, stale))
		rows, err = QueryRetailUsageCosts(t.Context(), window)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.EqualValues(t, attempt, rows[0].Confirmed)
		if attempt == 1 {
			assert.Nil(t, rows[0].Cost)
		}
	}
	require.NotNil(t, rows[0].Profit)
	assert.Equal(t, "0.04691356", rows[0].Profit.String())
	require.NoError(t, db.Create(&RetailPriceState{ID: 1, Payload: `{"products":[{"id":"p1","name":"Renamed"}]}`}).Error)
	for _, filter := range []RetailUsageFilter{
		{Start: 1, End: 7210, Group: "renamed"}, {Start: 3601, End: 10800}, {End: 10800, User: "7"},
	} {
		rows, err = QueryRetailUsageCosts(t.Context(), filter)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, "Renamed", rows[0].Group)
		assert.EqualValues(t, 1, rows[0].Requests)
		assert.Equal(t, "0.12345678", rows[0].Sales.String())
	}
	// 移动时间和软删除都可能淘汰已有小时，后续补结算还必须让空小时重新生效。
	require.NoError(t, db.Model(&later).Update("created_at", 10900).Error)
	require.NoError(t, db.Delete(&entry).Error)
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	assert.Empty(t, rows)
	late := Log{CreatedAt: 3800, Type: LogTypeConsume, ModelName: "other", Other: `{"retail_billing_status":"pending_review"}`}
	require.NoError(t, db.Create(&late).Error)
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	assert.Empty(t, rows)
	require.NoError(t, db.Model(&late).Update("other", entry.Other).Error)
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "other", rows[0].Model)
	assert.Nil(t, rows[0].Cost)
}

// TestRetailUsageHistory 验证整点增量、边界秒和收据归属变更均不会污染其他账号的历史。
func TestRetailUsageHistory(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, migrateDB())
	first := Log{UserId: 7, Username: "alice", CreatedAt: 3601, Type: LogTypeConsume, ModelName: "m1",
		Other: `{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"0.01","retail_charge_breakdown":{"context":100}}`}
	second := first
	second.UserId, second.Username, second.ModelName = 8, "bob", "m2"
	tail := first
	tail.CreatedAt = 7201
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)
	require.NoError(t, db.Create(&tail).Error)
	require.NoError(t, preparePersonalHours(t.Context(), 2))
	// 首尾两个不完整小时分别回查明细，中间完整小时只取该账号，不能多算边界秒。
	for _, start := range []int64{3599, 3600, 3602} {
		rows, err := QueryRetailUsageCosts(t.Context(), RetailUsageFilter{User: "7", ChargesOnly: true, Start: start, End: 10801})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		if start == 3602 {
			assert.EqualValues(t, 1, rows[0].Requests)
		} else {
			assert.EqualValues(t, 2, rows[0].Requests)
		}
	}
	for _, account := range []string{"", "7", "8", "alice"} {
		rows, err := QueryRetailUsageCosts(t.Context(), RetailUsageFilter{User: account, End: 7201, Model: "m2"})
		require.NoError(t, err)
		if account == "7" || account == "alice" {
			require.Empty(t, rows)
		} else {
			require.Len(t, rows, 1)
			assert.Equal(t, "m2", rows[0].Model)
		}
	}
	for _, end := range []int64{7201, 7202, 7202, 10800, 10801, 7201} {
		rows, err := QueryRetailUsageCosts(t.Context(), RetailUsageFilter{User: "7", End: end, ChargesOnly: true})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, "m1", rows[0].Model)
		if end == 7201 {
			assert.Equal(t, "0.01", rows[0].Sales.String())
		} else {
			assert.Equal(t, "0.02", rows[0].Sales.String())
		}
	}
	// 单独改变归属，不更新金额或时间，必须让旧账号、新账号和用户名条件同时失效。
	require.NoError(t, db.Model(&first).Updates(map[string]any{"user_id": 8, "username": "bob"}).Error)
	for _, account := range []string{"7", "alice", "8", ""} {
		rows, err := QueryRetailUsageCosts(t.Context(), RetailUsageFilter{User: account, End: 7201, ChargesOnly: account == "7"})
		require.NoError(t, err)
		if account == "7" || account == "alice" {
			require.Empty(t, rows)
		} else {
			require.Len(t, rows, 2)
		}
	}
	_, err := QueryRetailUsageCosts(t.Context(), RetailUsageFilter{ChargesOnly: true, End: 10800})
	require.ErrorIs(t, err, ErrRetailSettlement)
	// 回填后旧账号在该小时已无记录，不能因为旧缓存行仍存在而读回改属前的费用。
	require.NoError(t, preparePersonalHours(t.Context(), 3))
	window := RetailUsageFilter{Start: 3600, End: 7200, User: "7", ChargesOnly: true}
	rows, err := QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Empty(t, rows)
	window.User = "8"
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.NoError(t, db.Delete(&first).Error)
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "m2", rows[0].Model)
}

// TestRetailUsageAccountWindows 验证按用户查经营数据时，无采购可用账号小计；
// 补账必须立即恢复真实采购核算，重复查询不能重扫完整小时或污染个人账单。
func TestRetailUsageAccountWindows(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, migrateDB())
	const receipt = `{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"1.25","retail_charge_breakdown":{"context":100}}`
	require.NoError(t, db.Create(&[]Log{
		{UserId: 7, Username: "alice", Type: LogTypeConsume, CreatedAt: 7201, ModelName: "m1", RequestId: "paid", Other: receipt},
		{UserId: 7, Username: "old", Type: LogTypeConsume, CreatedAt: 10801, ModelName: "m2", RequestId: "old", Other: receipt},
		{UserId: 8, Username: "bob", Type: LogTypeConsume, CreatedAt: 7202, ModelName: "m1", RequestId: "other", Other: receipt},
	}).Error)
	require.NoError(t, preparePersonalHours(t.Context(), 4))
	trace := &migrationSQLRecorder{}
	DB = db.Session(&gorm.Session{Logger: trace})
	LOG_DB = DB
	t.Cleanup(func() { DB, LOG_DB = db, db })
	window := RetailUsageFilter{Start: 3600, End: 14400, User: "7", Model: "m2"}
	rows, err := QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "m2", rows[0].Model)
	require.NotContains(t, strings.Join(trace.statements, "\n"), "FROM `logs`")
	window.Model = ""
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.EqualValues(t, 1, rows[0].Requests)
	require.Nil(t, rows[0].Profit)

	// 在相同时间段补入第一笔采购。不能因旧版本缺少采购就永久使用个人口径。
	require.NoError(t, db.Create(&RetailAttempt{ID: 1, ChannelID: 1, RequestID: "paid", CostState: "confirmed"}).Error)
	require.NoError(t, db.Create(&RetailCost{AttemptID: 1, ChannelID: 1, Reference: "paid", Kind: "attempt", Currency: "CNY", AmountMinor: 25}).Error)
	// 先窄后宽，验证缓存不能把其他模型排除在完整账单之外。
	window.Model = "M1"
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].Profit)
	assert.Equal(t, "1", rows[0].Profit.String())
	window.Model = ""
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.NotNil(t, rows[0].Profit)
	assert.Equal(t, "1", rows[0].Profit.String())
	assert.Nil(t, rows[1].Cost)
	trace.reset()
	repeated, err := QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Equal(t, rows, repeated)
	require.NotContains(t, strings.Join(trace.statements, "\n"), "FROM `logs`")

	// 调整采购金额后，模型子集和完整窗口都必须按最新成本核算。
	require.NoError(t, db.Model(&RetailCost{}).Where("attempt_id = ?", 1).Update("amount_minor", 50).Error)
	for _, model := range []string{"m1", ""} {
		window.Model = model
		rows, err = QueryRetailUsageCosts(t.Context(), window)
		require.NoError(t, err)
		require.NotEmpty(t, rows)
		require.NotNil(t, rows[0].Profit)
		assert.Equal(t, "0.75", rows[0].Profit.String())
	}

	window.ChargesOnly = true
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Nil(t, rows[0].Cost)
	assert.Zero(t, rows[0].Confirmed)
	window.ChargesOnly, window.User = false, "alice"
	rows, err = QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "m1", rows[0].Model)
}

// TestRetailUsageMovingWindows 验证同一小时内前后边界按秒变化，跨整点、缩短区间和更改起点不复用错误范围。
func TestRetailUsageMovingWindows(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, migrateDB())
	for _, timestamp := range []int64{3605, 7205, 10805, 14405, 18005} {
		require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: timestamp, ModelName: "m",
			Other: `{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"0.01","retail_charge_breakdown":{"context":10}}`}).Error)
	}
	require.NoError(t, preparePersonalHours(t.Context(), 6))
	for _, filter := range []RetailUsageFilter{{}, {User: "7"}, {User: "7", ChargesOnly: true}} {
		for _, window := range []struct{ start, end, count int64 }{
			{3605, 14405, 3}, {3606, 14405, 2}, {3606, 14406, 3}, {3606, 18006, 4},
			{3606, 10806, 2}, {7206, 18006, 3}, {0, 18006, 5}, {10800, 18006, 3},
		} {
			filter.Start, filter.End = window.start, window.end
			rows, err := QueryRetailUsageCosts(t.Context(), filter)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, window.count, rows[0].Requests, "filter=%+v", filter)
		}
	}
}

// TestRetailUsagePersonalGaps 验证回填前跨多天的空白时段不会触发多次个人历史扫描，
// 回填后若中间已有可用小计，前后缺口也不能覆盖这笔已计算的费用。
func TestRetailUsagePersonalGaps(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, migrateDB())
	for _, hour := range []int64{1, 2, 25, 26, 49, 50} {
		require.NoError(t, db.Create(&Log{UserId: 7, CreatedAt: hour*3600 + 5, Type: LogTypeConsume, ModelName: "gpt",
			Other: `{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"0.01","retail_charge_breakdown":{"context":10}}`}).Error)
	}
	window := RetailUsageFilter{Start: 3600, End: 51 * 3600, User: "7", ChargesOnly: true}
	trace := &migrationSQLRecorder{}
	totals := make(usageTotals)
	require.NoError(t, totals.collectPersonalHours(t.Context(), db.Session(&gorm.Session{Logger: trace}), window))
	require.Len(t, totals, 1)
	assert.Equal(t, "0.06", totals[[2]string{"p", "gpt"}].Sales.String())
	scans := 0
	for _, statement := range trace.statements {
		if strings.Contains(statement, "FROM `logs`") {
			scans++
		}
	}
	assert.Equal(t, 1, scans, "全未回填时不能按有消费的天数重复查询个人历史")

	// 单独发布中间一小时，模拟部分回填。边界外两笔不计入，中间一笔只计一次。
	var middle retailUsageHour
	require.NoError(t, db.Table("retail_usage_hours").Where("hour = ?", 25).Take(&middle).Error)
	require.NoError(t, preparePersonalHour(db, middle))
	window.Start, window.End = 3606, 50*3600+5
	rows, err := QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "0.04", rows[0].Sales.String())
}

// TestRetailUsageHistoryHandoff 验证候选在旧库上仍可读账，接管后补建的索引与明细一致且可重复预热。
func TestRetailUsageHistoryHandoff(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, migrateDB())
	// 仅在隔离测试库恢复旧版结构，保留原有九个小时失效触发器。
	for _, trigger := range []string{"usage_history_insert", "usage_history_update", "usage_owner_v1"} {
		require.NoError(t, db.Exec("DROP TRIGGER "+trigger).Error)
	}
	require.NoError(t, db.Migrator().DropTable("retail_usage_history_state"))
	require.NoError(t, db.Migrator().DropTable("retail_user_usage_hours"))
	entry := Log{UserId: 7, CreatedAt: 3601, Type: LogTypeConsume, ModelName: "gpt",
		Other: `{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"0.01","retail_charge_breakdown":{"context":10}}`}
	require.NoError(t, db.Create(&entry).Error)
	window := RetailUsageFilter{End: 7200}
	before, err := QueryRetailUsageCosts(t.Context(), window)
	require.NoError(t, err)
	require.Len(t, before, 1)
	require.False(t, db.Migrator().HasTable("retail_usage_history_state"))
	for pass := range 3 {
		if pass == 1 {
			// 已发布版本有全站版本表、没有个人表。接管前只读本人明细，不能借查询提前改库。
			require.NoError(t, db.Migrator().DropTable("retail_user_usage_hours"))
			personal, err := QueryRetailUsageCosts(t.Context(), RetailUsageFilter{End: 7200, User: "7", ChargesOnly: true})
			require.NoError(t, err)
			require.Len(t, personal, 1)
			assert.Equal(t, "0.01", personal[0].Sales.String())
			require.False(t, db.Migrator().HasTable("retail_user_usage_hours"))
		}
		require.NoError(t, prepareRetailUsageHistory(t.Context(), window))
		require.True(t, db.Migrator().HasTable("retail_user_usage_hours"))
		revision, err := usageHistoryRevision(db, 0, 2)
		require.NoError(t, err)
		require.Equal(t, int64(1), revision)
		after, err := QueryRetailUsageCosts(t.Context(), window)
		require.NoError(t, err)
		require.Equal(t, before, after)
	}
	// 在临时库模拟全站采购核算不可用。任务应报告失败，同时仍为个人回填新产生的完整小时。
	entry.Id, entry.CreatedAt = 0, 7201
	require.NoError(t, db.Create(&entry).Error)
	require.NoError(t, db.Migrator().DropTable(&RetailCost{}))
	require.Error(t, prepareRetailUsageHistory(t.Context(), RetailUsageFilter{End: 10800}))
	var count int64
	require.NoError(t, db.Table("retail_user_usage_hours").Where("hour = 2 AND user_id = 7").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

// TestRetailUsageHistoryRevision 验证只有缓存范围内的变更才使历史失效，跨小时提交仍能追到账单。
func TestRetailUsageHistoryRevision(t *testing.T) {
	db := useVM2APIEnrollmentDatabase(t, "sqlite")
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, migrateDB())

	const currentHour = 36000
	readRevision := func() int64 {
		revision, err := usageHistoryRevision(db, 0, currentHour/3600)
		require.NoError(t, err)
		return revision
	}
	assertRevisionChanged := func(previous int64) int64 {
		current := readRevision()
		require.Greater(t, current, previous)
		return current
	}
	active := Log{UserId: 7, Username: "alice", CreatedAt: currentHour + 30, Type: LogTypeConsume, ModelName: "gpt",
		RequestId: "active", Other: `{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"0.01","retail_charge_breakdown":{"context":10}}`}
	initial := readRevision()
	require.NoError(t, db.Create(&active).Error)
	assert.Equal(t, initial, readRevision(), "当前小时实时读取，不应导致历史失效")

	historical := active
	historical.Id, historical.CreatedAt, historical.RequestId = 0, currentHour-3600, "historical"
	require.NoError(t, db.Create(&historical).Error)
	version := assertRevisionChanged(initial)

	currentAttempt := RetailAttempt{ID: 1, RequestID: active.RequestId, ChannelID: 1, CostState: "unknown"}
	historicalAttempt := RetailAttempt{ID: 2, RequestID: historical.RequestId, ChannelID: 1, CostState: "unknown"}
	require.NoError(t, db.Create(&currentAttempt).Error)
	assert.Equal(t, version, readRevision())
	require.NoError(t, db.Create(&historicalAttempt).Error)
	version = assertRevisionChanged(version)

	activeCost := RetailCost{Reference: "active-cost", AttemptID: currentAttempt.ID, ChannelID: 1, Kind: "attempt", Currency: "CNY", AmountMinor: 1}
	historicalCost := RetailCost{Reference: "historical-cost", AttemptID: historicalAttempt.ID, ChannelID: 1, Kind: "attempt", Currency: "CNY", AmountMinor: 1}
	require.NoError(t, db.Create(&activeCost).Error)
	assert.Equal(t, version, readRevision())
	require.NoError(t, db.Create(&historicalCost).Error)
	version = assertRevisionChanged(version)
	require.NoError(t, db.Model(&historicalCost).Update("amount_minor", 2).Error)
	version = assertRevisionChanged(version)

	require.NoError(t, db.Model(&historical).Update("user_id", 11).Error)
	version = assertRevisionChanged(version)
	require.NoError(t, db.Model(&active).Update("user_id", 12).Error)
	assert.Equal(t, version, readRevision())

	filter := RetailUsageFilter{User: "11", End: currentHour, ChargesOnly: true}
	rows, err := QueryRetailUsageCosts(t.Context(), filter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "0.01", rows[0].Sales.String())
	require.NoError(t, db.Model(&historical).Update("other",
		`{"retail_product":"p","retail_billing_status":"settled","retail_actual_cny":"0.02","retail_charge_breakdown":{"context":10}}`).Error)
	rows, err = QueryRetailUsageCosts(t.Context(), filter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "0.02", rows[0].Sales.String(), "历史更正后应立即显示实际扣费")

	// 模拟整点后的查询已完成，而上一个小时的收据才提交。不能以触发器执行时的时钟判定归属。
	filter.End += 3600
	rows, err = QueryRetailUsageCosts(t.Context(), filter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, db.Model(&active).Update("user_id", 11).Error)
	rows, err = QueryRetailUsageCosts(t.Context(), filter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "0.03", rows[0].Sales.String())
}

// TestRetailVideoDatabases 在真实三方言验证视频预留、重复恢复结算、退款和消费日志去重。
func TestRetailVideoDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, migrateDB())
			require.NoError(t, db.AutoMigrate(&Log{}))
			user := User{Username: "video-user", AffCode: "video", Group: "default", Status: 1, Quota: 1000000}
			require.NoError(t, db.Create(&user).Error)
			t.Setenv("SITE_MODE", "retail")
			token, err := RetailStudioToken(user.Id, true)
			require.NoError(t, err)
			channel := Channel{Id: 101, Type: 1, Group: "retail", Status: 1, Models: "grok-imagine-video", Key: "test-only"}
			require.NoError(t, channel.Insert())
			cfg := filepath.Join(t.TempDir(), "retail.json")
			require.NoError(t, os.WriteFile(cfg, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
			t.Setenv("RETAIL_RELAY_CONFIG", cfg)
			raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
			require.NoError(t, err)
			var book retailprice.Book
			require.NoError(t, common.Unmarshal(raw, &book))
			now := time.Now().Unix()
			video := &book.Models[0]
			video.ID, video.Kind, video.MaxOutput, video.Tiers = "grok-imagine-video", "video", 0, nil
			video.Video = &retailprice.VideoTariff{MaxDuration: 15, Prices: map[string]string{"480p": "0.4"}}
			video.VerifiedAt, video.ValidUntil = now, now+86400
			book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
			book.Products[0].Routes[0].Models = map[string]string{video.ID: video.ID}
			_, err = PublishRetailPriceBook(0, book, nil, 1)
			require.NoError(t, err)
			token, err = RetailStudioToken(user.Id, true, "standard")
			require.NoError(t, err)
			spec := retailprice.VideoRequest{Duration: 5, Resolution: "480p", AspectRatio: "16:9"}
			quote, err := RetailVideoQuote(user.Id, token.Id, video.ID, spec, []int{101}, "standard")
			require.NoError(t, err)
			originalWallet := user.Quota
			_, err = ReservePricedRetailCharge("video-settle", user.Id, token.Id, quote)
			require.NoError(t, err)
			amount, err := quote.ChargeVideo(3)
			require.NoError(t, err)
			quota, _, err := RetailCNYQuota(amount, quote.WalletCNYPerUnit)
			require.NoError(t, err)
			for range 2 {
				require.NoError(t, ChangeRetailCharge("video-settle", user.Id, token.Id, quota, "settled"))
			}
			require.Error(t, ChangeRetailCharge("video-settle", user.Id, token.Id, 0, "refunded"))
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, originalWallet-quota, user.Quota)
			quote, err = RetailVideoQuote(user.Id, token.Id, video.ID, spec, []int{101}, "standard")
			require.NoError(t, err)
			_, err = ReservePricedRetailCharge("video-refund", user.Id, token.Id, quote)
			require.NoError(t, err)
			for range 2 {
				require.NoError(t, ChangeRetailCharge("video-refund", user.Id, token.Id, 0, "refunded"))
			}
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, originalWallet-quota, user.Quota)
			// 同一个任务的日志写入成功后重启，仍按持久请求号识别，避免重复展示消费。
			oldConsume, oldExport := common.LogConsumeEnabled, common.DataExportEnabled
			common.LogConsumeEnabled, common.DataExportEnabled = true, false
			t.Cleanup(func() { common.LogConsumeEnabled, common.DataExportEnabled = oldConsume, oldExport })
			params := RecordTaskBillingLogParams{UserId: user.Id, LogType: LogTypeConsume, TokenId: token.Id, ModelName: video.ID, Quota: quota, RequestId: "studio-video/test", UpstreamRequestId: "task-test", Other: NewLogOther()}
			for range 2 {
				require.NoError(t, RecordTaskBillingLog(params))
			}
			var count int64
			require.NoError(t, db.Model(&Log{}).Where("request_id = ?", params.RequestId).Count(&count).Error)
			require.EqualValues(t, 1, count)
			// 冻结金额相同也不能更换上游模型名。
			quote, err = RetailVideoQuote(user.Id, token.Id, video.ID, spec, []int{101}, "standard")
			require.NoError(t, err)
			quote.VideoModel = "wrong-model"
			_, err = ReservePricedRetailCharge("video-mapping", user.Id, token.Id, quote)
			require.ErrorIs(t, err, ErrRetailPriceConflict)
		})
	}
}

// TestRetailDatabases 在真实三方言验证发布版升级、权限隔离、并发预留、退款与支付幂等。
func TestRetailDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, migrateDB())
			oldRedis, oldBatch := common.RedisEnabled, common.BatchUpdateEnabled
			common.RedisEnabled, common.BatchUpdateEnabled = false, false
			t.Cleanup(func() { common.RedisEnabled, common.BatchUpdateEnabled = oldRedis, oldBatch })
			user := User{Username: "retail-customer", AffCode: "retail", Status: common.UserStatusEnabled, Group: "acct_12345678901234567890123456789012", Quota: 1000}
			require.NoError(t, db.Create(&user).Error)
			legacy := Token{UserId: user.Id, Key: "legacy-key", Status: 1, HostingSeatID: "existing-seat", ExpiredTime: -1, RemainQuota: 1000}
			require.NoError(t, db.Create(&legacy).Error)
			// 删除本次增量得到发布版 Token 结构，再升级两次，保留原 Key 和唯一索引。
			require.NoError(t, db.Migrator().DropColumn(&Token{}, "service_mode"))
			require.NoError(t, db.Migrator().DropTable(&WalletPayment{}, &RetailCharge{}, &RetailAttempt{}, &RetailCost{}))
			require.NoError(t, migrateDB())
			require.NoError(t, migrateDB())
			require.NoError(t, db.First(&legacy, legacy.Id).Error)
			require.Equal(t, "existing-seat", legacy.HostingSeatID)
			require.Empty(t, legacy.ServiceMode)
			require.Error(t, db.Create(&Token{Key: legacy.Key}).Error)
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"retail":1}`))
			cfg := filepath.Join(t.TempDir(), "retail.json")
			require.NoError(t, os.WriteFile(cfg, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"subscription"},{"channel_id":102,"kind":"reseller"}]}`), 0600))
			t.Setenv("RETAIL_RELAY_CONFIG", cfg)
			for _, ch := range []Channel{{Id: 101, Type: 1, Name: "owner", Group: "retail", Status: 1, Key: "private-owner-key"}, {Id: 102, Type: 1, Name: "customer", Group: "retail,acct_private", Status: 1, Key: "private-customer-key"}} {
				require.NoError(t, db.Create(&ch).Error)
			}
			ids, err := RetailSupplyIDs("retail")
			require.NoError(t, err)
			require.Equal(t, []int{101}, ids)
			require.NoError(t, db.Model(&Channel{}).Where("id = ?", 101).Update("type", constant.ChannelTypeTaskPlugin).Error)
			ids, err = RetailSupplyIDs("retail")
			require.NoError(t, err)
			require.Empty(t, ids, "异步任务插件不能作为普通零售供货渠道")
			require.NoError(t, db.Model(&Channel{}).Where("id = ?", 101).Update("type", 1).Error)
			_, err = NormalizeTokenService(user.Id, "retail", "existing-seat")
			require.Error(t, err)
			_, err = NormalizeTokenService(user.Id, "retail", "")
			require.NoError(t, err)
			token := Token{UserId: user.Id, Key: "retail-key", Status: 1, ServiceMode: "retail", ExpiredTime: -1, RemainQuota: 1000}
			require.NoError(t, db.Create(&token).Error)
			group, err := RetailTokenGroup(user.Id, token.Id)
			require.NoError(t, err)
			require.Equal(t, "retail", group)
			_, err = RetailTokenGroup(user.Id+1, token.Id)
			require.Error(t, err)
			require.NoError(t, db.Model(&token).Update("status", 2).Error)
			_, err = RetailTokenGroup(user.Id, token.Id)
			require.Error(t, err)
			require.NoError(t, db.Model(&token).Update("status", 1).Error)
			// 两笔各 700 的并发预留最多成功一笔；失败事务不留下账单或半边扣费。
			var wg sync.WaitGroup
			results := make(chan string, 2)
			for _, id := range []string{"request-a", "request-b"} {
				wg.Go(func() {
					if ReserveRetailCharge(id, user.Id, token.Id, 700, `{"price":1}`) == nil {
						results <- id
					}
				})
			}
			wg.Wait()
			close(results)
			winning := []string{}
			for id := range results {
				winning = append(winning, id)
			}
			require.Len(t, winning, 1)
			require.NoError(t, ChangeRetailCharge(winning[0], user.Id, token.Id, 200, "settled"))
			require.NoError(t, ChangeRetailCharge(winning[0], user.Id, token.Id, 200, "settled"))
			require.Error(t, ChangeRetailCharge(winning[0], user.Id, token.Id, 0, "refunded"))
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, 800, user.Quota)
			require.NoError(t, db.First(&token, token.Id).Error)
			require.Equal(t, 800, token.RemainQuota)
			require.Equal(t, 200, token.UsedQuota)
			require.NoError(t, ReserveRetailCharge("zero-delta", user.Id, token.Id, 100, "{}"))
			require.NoError(t, ChangeRetailCharge("zero-delta", user.Id, token.Id, 100, "settled"))
			var charge RetailCharge
			require.NoError(t, db.First(&charge, "id = ?", "zero-delta").Error)
			require.Equal(t, "settled", charge.Status)
			// 还原线上旧表的索引集合再升级两次，后续流水断言覆盖这笔既有结算的金额和归属。
			trendIndexes := []string{"idx_wallet_hold_trend", "idx_wallet_final_trend"}
			for _, name := range trendIndexes {
				require.NoError(t, db.Migrator().DropIndex(&RetailCharge{}, name))
			}
			for range 2 {
				require.NoError(t, db.AutoMigrate(&RetailCharge{}))
				for _, name := range trendIndexes {
					require.True(t, db.Migrator().HasIndex(&RetailCharge{}, name))
				}
			}
			require.NoError(t, ReserveRetailCharge("crash-reservation", user.Id, token.Id, 100, "{}"))
			require.NoError(t, ChangeRetailCharge("crash-reservation", user.Id, token.Id, 0, "refunded"))
			require.NoError(t, ChangeRetailCharge("crash-reservation", user.Id, token.Id, 0, "refunded"))
			order, err := CreateWalletPayment(user.Id, "merchant-a", 1234, 500, 1)
			require.NoError(t, err)
			require.Error(t, ApplyWalletPayment(order.OrderID, "merchant-b", "trade-a", 1234, false))
			require.Error(t, ApplyWalletPayment(order.OrderID, "merchant-a", "trade-a", 1, false))
			for range 4 {
				wg.Go(func() { _ = ApplyWalletPayment(order.OrderID, "merchant-a", "trade-a", 1234, false) })
			}
			wg.Wait()
			require.NoError(t, ApplyWalletPayment(order.OrderID, "merchant-a", "trade-a", 1234, false))
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, 1200, user.Quota)
			// 同一支付的并发通知只留下一个到账事件，预留与退款差额按各自发生时的余额展示。
			now := time.Now()
			h, err := ReadRetailWalletHistory(t.Context(), user.Id, 7, now, 0, 0, "")
			require.NoError(t, err)
			require.Equal(t, 1200, h.Available)
			require.EqualValues(t, 300, h.Today)
			require.Zero(t, h.Pending)
			require.Len(t, h.Events, 7)
			var paid int
			for _, row := range h.Events {
				require.NotNil(t, row.After)
				if row.Kind == "topup" {
					paid++
					require.EqualValues(t, 1200, *row.After)
				}
				if row.Kind == "settle" && row.Reference == winning[0] {
					require.EqualValues(t, 500, row.Delta)
					require.EqualValues(t, 200, *row.Actual)
					require.EqualValues(t, 800, *row.After)
				}
			}
			require.Equal(t, 1, paid)
			// 另一账户看不到该请求；升级前已结算记录可以展示实扣，但绝不推算旧余额。
			outsider := User{Username: "wallet-isolation", AffCode: "waliso", Quota: 37}
			require.NoError(t, db.Create(&outsider).Error)
			isolated, err := ReadRetailWalletHistory(t.Context(), outsider.Id, 1, now, 0, 0, "")
			require.NoError(t, err)
			require.Empty(t, isolated.Events)
			require.Equal(t, 37, isolated.Available)
			old := RetailCharge{ID: "wallet-before-upgrade", UserID: outsider.Id, Reserved: 10, Actual: 3, Status: "settled", CreatedAt: now.Add(-25 * time.Hour).Unix(), UpdatedAt: now.Unix()}
			require.NoError(t, db.Create(&old).Error)
			isolated, err = ReadRetailWalletHistory(t.Context(), outsider.Id, 1, now, 0, 0, "")
			require.NoError(t, err)
			require.Len(t, isolated.Events, 1)
			require.Nil(t, isolated.Events[0].After)
			require.EqualValues(t, 3, isolated.Today)
			older, err := ReadRetailWalletHistory(t.Context(), outsider.Id, 7, now, isolated.Events[0].At, isolated.Events[0].Source, isolated.Events[0].EventKey)
			require.NoError(t, err)
			require.Len(t, older.Events, 1)
			require.Equal(t, "hold_total", older.Events[0].Kind)
			// 即使预留在前一天，消费摘要仍完整显示实扣及差额；长期未结算单可以从总额钻取。
			pending := RetailCharge{ID: "wallet-pending-old", UserID: outsider.Id, Reserved: 11, Status: "reserved", CreatedAt: now.Add(-48 * time.Hour).Unix()}
			require.NoError(t, db.Create(&pending).Error)
			activity, err := ReadRetailWalletView(t.Context(), outsider.Id, 1, now, 0, 0, "", "activity")
			require.NoError(t, err)
			require.Len(t, activity.Events, 1)
			require.Equal(t, "settle", activity.Events[0].Kind)
			require.EqualValues(t, -3, activity.Events[0].Delta)
			require.EqualValues(t, 10, *activity.Events[0].Held)
			open, err := ReadRetailWalletView(t.Context(), outsider.Id, 1, now, 0, 0, "", "pending")
			require.NoError(t, err)
			require.Len(t, open.Events, 1)
			require.Equal(t, pending.ID, open.Events[0].Reference)
			require.EqualValues(t, open.Pending, *open.Events[0].Held)

			require.EqualValues(t, 7, *activity.Events[0].WalletDelta)
			// 最近 100 行都会落在今天。切换周期仍应能看到 3 天和 12 天前的真实余额。
			pivot := time.Date(2026, 12, 20, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
			var snapshots []RetailWalletMovement
			for _, age := range []int{12, 3} {
				snapshots = append(snapshots, RetailWalletMovement{UserID: outsider.Id, Kind: "adjustment", CreatedAt: pivot.AddDate(0, 0, -age).Unix(), Balance: int64(age)})
			}
			for i := range 105 {
				snapshots = append(snapshots, RetailWalletMovement{UserID: outsider.Id, Kind: "adjustment", CreatedAt: pivot.Unix() - int64(i+1), Balance: int64(i)})
			}
			require.NoError(t, db.Create(&snapshots).Error)
			for _, days := range []int{1, 7, 30} {
				page, err := ReadRetailWalletView(t.Context(), outsider.Id, days, pivot, 0, 0, "", "activity")
				require.NoError(t, err)
				require.Len(t, page.Events, 100)
				require.True(t, page.More)
				require.NotNil(t, page.Trend)
				for _, age := range []int{3, 12} {
					point := RetailBalancePoint{At: pivot.AddDate(0, 0, -age).Unix(), After: int64(age)}
					if age < days {
						require.Contains(t, page.Trend.Points, point)
					} else {
						require.NotContains(t, page.Trend.Points, point)
					}
				}
				require.Equal(t, RetailBalancePoint{At: pivot.Unix(), After: 37}, page.Trend.Points[len(page.Trend.Points)-1])
			}

			other, err := CreateWalletPayment(user.Id, "merchant-a", 1234, 500, 1)
			require.NoError(t, err)
			require.Error(t, ApplyWalletPayment(other.OrderID, "merchant-a", "trade-a", 1234, false))
			require.Error(t, ManualCompleteTopUp(other.OrderID, "127.0.0.1"))
			_, err = GetWalletPayment(user.Id+1, order.OrderID)
			require.Error(t, err)
			require.NoError(t, ApplyWalletPayment(other.OrderID, "merchant-a", "trade-refund", 1234, true))
			require.Error(t, ApplyWalletPayment(other.OrderID, "merchant-a", "trade-refund", 1234, false))
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, 1200, user.Quota)
			// 崩溃留下的预留只有超过一天、金额一致且注明人工核对原因才允许退回。
			require.NoError(t, ReserveRetailCharge("manual-review", user.Id, token.Id, 100, "{}"))
			require.Error(t, RefundStaleRetailCharge("manual-review", 1, 100, "Confirmed no running request"))
			require.NoError(t, db.Model(&RetailCharge{}).Where("id = ?", "manual-review").Update("updated_at", time.Now().Unix()-90000).Error)
			require.Error(t, RefundStaleRetailCharge("manual-review", 1, 99, "Confirmed no running request"))
			require.NoError(t, RefundStaleRetailCharge("manual-review", 1, 100, "Confirmed no running request"))
			require.NoError(t, RefundStaleRetailCharge("manual-review", 1, 100, "Confirmed no running request"))
			attemptID, err := BeginRetailAttempt("request-cost", 101)
			require.NoError(t, err)
			require.NoError(t, RecordRetailAttemptUsage(attemptID, map[string]int{"input_tokens": 10}))
			require.NoError(t, FinishRetailAttempt(attemptID, 200, "completed"))
			cost := RetailCost{Reference: "invoice-attempt", Kind: "attempt", AttemptID: attemptID, ChannelID: 101, Currency: "USD", AmountMinor: 10, ActorID: 1}
			require.NoError(t, RecordRetailCost(cost))
			require.NoError(t, RecordRetailCost(cost))
			cost.Reference = "duplicate-attempt"
			require.Error(t, RecordRetailCost(cost))
			cost.AttemptID = 0
			require.Error(t, RecordRetailCost(cost))
			cost = RetailCost{Reference: "subscription-invoice", Kind: "subscription", ChannelID: 101, Currency: "USD", AmountMinor: 2000, Period: "2026-11", ActorID: 1}
			require.NoError(t, RecordRetailCost(cost))
			require.NoError(t, RecordRetailCost(cost))
			cost.ChannelID = 102
			require.Error(t, RecordRetailCost(cost))
			var attempt RetailAttempt
			require.NoError(t, db.First(&attempt, attemptID).Error)
			require.Equal(t, "confirmed", attempt.CostState)
			require.NoError(t, migrateDB())
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, 1200, user.Quota)
		})
	}
}

// TestRetailPricingDatabases verifies upgrade, CNY/USD rules, quote freezing and atomic budgets on real engines.
func TestRetailPricingDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, migrateDB())
			// Quotes use live channel abilities as well as a published route. Supply the real admission fixture.
			ch := Channel{Id: 101, Type: 1, Group: "retail", Status: 1, Models: "gpt-4o", Key: "test-only"}
			require.NoError(t, ch.Insert())
			// Reconstruct the latest release's charge columns, keep a real legacy reservation, then upgrade twice.
			user := User{Username: "price-user", AffCode: "price", Group: "default", Status: 1, Quota: 1000000}
			require.NoError(t, db.Create(&user).Error)
			t.Setenv("SITE_MODE", "retail")
			studio, err := RetailStudioToken(user.Id, true)
			require.NoError(t, err)
			reopened, err := RetailStudioToken(user.Id, true)
			require.NoError(t, err)
			assert.Equal(t, studio.Id, reopened.Id)
			_, err = ValidateUserToken(studio.Key)
			require.Error(t, err)
			token := Token{UserId: user.Id, Key: "price-key", ServiceMode: "retail", Status: 1, ExpiredTime: -1, RemainQuota: 1000000}
			require.NoError(t, db.Create(&token).Error)
			visible, err := GetAllUserTokens(user.Id, 0, 100)
			require.NoError(t, err)
			require.Len(t, visible, 1)
			assert.Equal(t, token.Id, visible[0].Id)
			count, err := CountUserTokens(user.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 1, count)
			visible, count, err = SearchUserTokens(user.Id, "", "", 0, 100)
			require.NoError(t, err)
			assert.EqualValues(t, 1, count)
			require.Len(t, visible, 1)
			_, err = GetTokenByIds(studio.Id, user.Id)
			require.Error(t, err)
			deleted, err := BatchDeleteTokens([]int{studio.Id}, user.Id)
			require.NoError(t, err)
			assert.Zero(t, deleted)
			require.Error(t, DeleteTokenById(studio.Id, user.Id))
			keys, err := GetTokenKeysByIds([]int{studio.Id}, user.Id)
			require.NoError(t, err)
			assert.Empty(t, keys)
			require.NoError(t, ReserveRetailCharge("legacy-before-upgrade", user.Id, token.Id, 50, "{}"))
			for _, field := range []string{"pricing_version", "wallet_cny_per_unit", "reserved_cny", "actual_cny", "budget_id"} {
				require.NoError(t, db.Migrator().DropColumn(&RetailCharge{}, field))
			}
			require.NoError(t, db.Migrator().DropTable(&RetailPriceState{}, &RetailPriceVersion{}, &RetailKeyPricePolicy{}, &RetailPriceBudget{}))
			require.NoError(t, migrateDB())
			require.NoError(t, migrateDB())
			require.NoError(t, ChangeRetailCharge("legacy-before-upgrade", user.Id, token.Id, 0, "refunded"))
			require.Error(t, db.Create(&Token{Key: token.Key}).Error)
			cfg := filepath.Join(t.TempDir(), "retail.json")
			require.NoError(t, os.WriteFile(cfg, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
			t.Setenv("RETAIL_RELAY_CONFIG", cfg)
			raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
			require.NoError(t, err)
			var book retailprice.Book
			require.NoError(t, common.Unmarshal(raw, &book))
			now := time.Now().Unix()
			book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
			book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
			version, err := PublishRetailPriceBook(0, book, nil, 1)
			require.NoError(t, err)
			assert.Equal(t, int64(1), version)
			// Published pricebooks use their own products and tariffs. Removing
			// the internal supply group from legacy UI ratios must not block studio.
			previousGroups := ratio_setting.GroupRatio2JSONString()
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"gpt-normal":1}`))
			routed, routeErr := RetailTokenGroup(user.Id, studio.Id)
			require.NoError(t, routeErr)
			require.Equal(t, "retail", routed)
			_, routeErr = NormalizeTokenService(user.Id, "retail", "")
			require.NoError(t, routeErr)
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))

			_, err = PublishRetailPriceBook(0, book, nil, 1)
			require.ErrorIs(t, err, ErrRetailPriceConflict)
			policy := retailprice.KeyPolicy{ProductID: "standard", AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-4o": {Input: "4.5", Output: "9", CacheRead: ".45", CacheWrite: "5.625", CacheWrite1h: "9"}}, MaxRequestCNY: "1", DailyBudgetCNY: "1"}
			// Decimal strings have one canonical syntax; shorthand and exponent forms are rejected.
			require.Error(t, policy.Validate())
			cap := policy.Caps["gpt-4o"]
			cap.CacheRead = "0.45"
			policy.Caps["gpt-4o"] = cap
			require.Error(t, PutRetailKeyPolicy(user.Id+1, token.Id, 0, policy))
			require.NoError(t, PutRetailKeyPolicy(user.Id, token.Id, 0, policy))
			quote, err := RetailQuote(user.Id, token.Id, "gpt-4o", 20, []int{101})
			require.NoError(t, err)
			require.NotNil(t, quote)
			assert.Equal(t, "3", quote.Sale[0].Prices.Input)
			assert.Equal(t, "6", quote.Sale[0].Prices.Output)
			amount, err := quote.Charge(100, [5]int{100, 10, 0, 0, 0})
			require.NoError(t, err)
			assert.Equal(t, "0.00036", amount.String())
			cnyBook := book
			cnyBook.Models = append([]retailprice.Model(nil), book.Models...)
			cnyBook.Models[0].Currency = "CNY"
			cnyQuote, err := cnyBook.MakeQuote(1, "default", policy, "gpt-4o", 20, []int{101}, now)
			require.NoError(t, err)
			assert.Equal(t, quote.Sale, cnyQuote.Sale, "CNY must not pass through an FX conversion")
			giftBook := book
			giftBook.ReceiptRatio = "0.9"
			giftBook.FeeBPS = 60
			factor, err := giftBook.SaleFactor("0.24")
			require.NoError(t, err)
			assert.True(t, factor.GreaterThan(decimal.RequireFromString("0.3")))
			over, err := quote.Charge(1001, [5]int{1001, 21, 0, 0, 0})
			require.NoError(t, err)
			require.Equal(t, "0.003129", over.String())
			_, err = ReservePricedRetailCharge("frozen-quote", user.Id, token.Id, quote)
			require.NoError(t, err)
			rates := append([]retailprice.Rate(nil), book.Rates...)
			rates[0].Multiplier = "0.4"
			version, err = PublishRetailPriceBook(1, retailprice.Book{}, rates, 1)
			require.NoError(t, err)
			_, err = RetailQuote(user.Id, token.Id, "gpt-4o", 20, []int{101})
			require.ErrorIs(t, err, retailprice.ErrCap)
			quota, _, err := RetailCNYQuota(amount, quote.WalletCNYPerUnit)
			require.NoError(t, err)
			require.NoError(t, ChangeRetailCharge("frozen-quote", user.Id, token.Id, quota, "settled"))
			require.NoError(t, ChangeRetailCharge("frozen-quote", user.Id, token.Id, quota, "settled"))
			var charge RetailCharge
			require.NoError(t, db.First(&charge, "id = ?", "frozen-quote").Error)
			assert.Equal(t, "0.00036", charge.ActualCNY)
			version, err = PublishRetailPriceBook(version, book, nil, 1)
			require.NoError(t, err)
			policy.DailyBudgetCNY = "0.03"
			require.NoError(t, PutRetailKeyPolicy(user.Id, token.Id, 1, policy))
			// An invoice above the daily cap must keep the hold until a valid settlement arrives.
			small, err := RetailQuoteWithInput(user.Id, token.Id, "gpt-4o", 20, 1, []int{101})
			require.NoError(t, err)
			supplementHeld, err := ReservePricedRetailCharge("supplement", user.Id, token.Id, small)
			require.NoError(t, err)
			require.ErrorIs(t, ChangeRetailCharge("supplement", user.Id, token.Id, 16000, "settled"), retailprice.ErrBudget)
			var heldReceipt RetailCharge
			require.NoError(t, db.First(&heldReceipt, "id = ?", "supplement").Error)
			require.Equal(t, "reserved", heldReceipt.Status)
			// Simulate other requests exhausting available funds after this request reserved its share.
			var before User
			require.NoError(t, db.First(&before, user.Id).Error)
			balanceBefore := before.Quota
			require.NoError(t, db.Model(&before).Update("quota", 0).Error)
			require.Error(t, ChangeRetailCharge("supplement", user.Id, token.Id, supplementHeld+1, "settled"))
			require.NoError(t, db.First(&heldReceipt, "id = ?", "supplement").Error)
			require.Equal(t, "reserved", heldReceipt.Status)
			require.Equal(t, supplementHeld, heldReceipt.Reserved)
			require.Zero(t, heldReceipt.Actual)
			require.NoError(t, db.Model(&User{}).Where("id = ?", user.Id).Update("quota", balanceBefore).Error)
			var keyBefore Token
			require.NoError(t, db.First(&keyBefore, token.Id).Error)
			keyQuotaBefore := keyBefore.RemainQuota
			require.NoError(t, db.Model(&keyBefore).Update("remain_quota", 0).Error)
			for range 2 {
				require.NoError(t, ChangeRetailCharge("supplement", user.Id, token.Id, supplementHeld+1, "settled"))
			}
			require.NoError(t, db.First(&before, user.Id).Error)
			require.Equal(t, balanceBefore-1, before.Quota, "the wallet must pay the difference exactly once")
			var exhausted Token
			require.NoError(t, db.First(&exhausted, token.Id).Error)
			require.Equal(t, -1, exhausted.RemainQuota)
			require.Equal(t, keyBefore.UsedQuota+1, exhausted.UsedQuota)
			_, err = ValidateUserToken(token.Key)
			require.ErrorIs(t, err, ErrTokenInvalid)
			_, err = ReservePricedRetailCharge("exhausted-key", user.Id, token.Id, small)
			require.ErrorIs(t, err, ErrRetailQuota)
			require.NoError(t, db.Model(&keyBefore).Update("remain_quota", keyQuotaBefore).Error)
			var receipt RetailCharge
			require.NoError(t, db.First(&receipt, "id = ?", "supplement").Error)
			require.Equal(t, supplementHeld+1, receipt.Actual)
			var wg sync.WaitGroup
			results := make(chan string, 2)
			for _, id := range []string{"budget-a", "budget-b"} {
				wg.Go(func() {
					q, e := RetailQuote(user.Id, token.Id, "gpt-4o", 20, []int{101})
					if e == nil {
						if _, e = ReservePricedRetailCharge(id, user.Id, token.Id, q); e == nil {
							results <- id
						}
					}
				})
			}
			wg.Wait()
			close(results)
			winners := []string{}
			for id := range results {
				winners = append(winners, id)
			}
			require.Len(t, winners, 1)
			require.NoError(t, ChangeRetailCharge(winners[0], user.Id, token.Id, 0, "refunded"))
			require.NoError(t, ChangeRetailCharge(winners[0], user.Id, token.Id, 0, "refunded"))
			book.Enabled = false
			_, err = PublishRetailPriceBook(version, book, nil, 1)
			require.NoError(t, err)
			_, err = RetailQuote(user.Id, token.Id, "gpt-4o", 20, []int{101})
			require.Error(t, err, "pause must not fall back to legacy pricing")
			require.NoError(t, migrateDB())
			var versions int64
			require.NoError(t, db.Model(&RetailPriceVersion{}).Count(&versions).Error)
			assert.Equal(t, int64(4), versions)
			// Public call groups retain the same transaction and budget checks for
			// accounts outside the legacy group; there is no account reassignment.
			book.Enabled = true
			book.Products[0].Public = true
			book.Products[0].BindingGroup = "shared"
			book.Products[0].UserGroups = nil
			_, err = PublishRetailPriceBook(4, book, nil, 1)
			require.NoError(t, err)
			require.NoError(t, db.Model(&user).Update("group", "another").Error)
			policy.DailyBudgetCNY = "1"
			require.NoError(t, PutRetailKeyPolicy(user.Id, token.Id, 2, policy))
			publicQuote, err := RetailQuote(user.Id, token.Id, "gpt-4o", 20, []int{101})
			require.NoError(t, err)
			require.Equal(t, quote.Sale, publicQuote.Sale)
			_, err = ReservePricedRetailCharge("public-group", user.Id, token.Id, publicQuote)
			require.NoError(t, err)
			require.NoError(t, ChangeRetailCharge("public-group", user.Id, token.Id, quota, "settled"))
			var publicCharge RetailCharge
			require.NoError(t, db.First(&publicCharge, "id = ?", "public-group").Error)
			require.Equal(t, "0.00036", publicCharge.ActualCNY)
			// Group-only mode removes user pricing forms, but actual funds remain
			// atomic: quote, reserve and settle still debit the wallet, and an empty
			// wallet must fail before a charge or reservation ledger can commit.
			groupPolicy := retailprice.KeyPolicy{ProductID: policy.ProductID, GroupCurrent: true}
			require.NoError(t, PutRetailKeyPolicy(user.Id, token.Id, 3, groupPolicy))
			groupQuote, err := RetailQuoteWithInput(user.Id, token.Id, "gpt-4o", 20, 10, []int{101})
			require.NoError(t, err)
			held, err := ReservePricedRetailCharge("group-current", user.Id, token.Id, groupQuote)
			require.NoError(t, err)
			require.Less(t, held, quota)
			// 两个请求共享仅够一次补扣的余额。失败者保留原预扣，胜者重复回调不能再扣。
			_, err = ReservePricedRetailCharge("group-peer", user.Id, token.Id, groupQuote)
			require.NoError(t, err)
			require.NoError(t, db.Model(&user).Update("quota", quota-held).Error)
			type result struct {
				id  string
				err error
			}
			outcomes := make(chan result, 2)
			for _, id := range []string{"group-peer", "group-current"} {
				go func() { outcomes <- result{id, ChangeRetailCharge(id, user.Id, token.Id, quota, "settled")} }()
			}
			one, two := <-outcomes, <-outcomes
			if one.err != nil {
				one, two = two, one
			}
			require.NoError(t, one.err)
			require.Error(t, two.err)
			require.NoError(t, ChangeRetailCharge(one.id, user.Id, token.Id, quota, "settled"))
			var failed RetailCharge
			require.NoError(t, db.First(&failed, "id = ?", two.id).Error)
			require.Equal(t, "reserved", failed.Status)
			require.Zero(t, failed.Actual)
			var balance int
			require.NoError(t, db.Model(&User{}).Select("quota").Where("id = ?", user.Id).Scan(&balance).Error)
			require.Zero(t, balance)
			var groupCharge RetailCharge
			require.NoError(t, db.First(&groupCharge, "id = ?", one.id).Error)
			require.Equal(t, "0.00036", groupCharge.ActualCNY)
			require.NoError(t, db.Model(&user).Update("quota", 0).Error)
			_, err = ReservePricedRetailCharge("group-empty-wallet", user.Id, token.Id, groupQuote)
			require.Error(t, err)
			var failedCount int64
			require.NoError(t, db.Model(&RetailCharge{}).Where("id = ?", "group-empty-wallet").Count(&failedCount).Error)
			require.Zero(t, failedCount)

			verifyTrustedRetailAdmission(t, db, user.Id, token.Id, quota)
		})
	}
}

// verifyTrustedRetailAdmission 验证原版信任额度边界，以及零预扣凭据可以按实结算和安全退款。
func verifyTrustedRetailAdmission(t *testing.T, db *gorm.DB, userID, tokenID, actual int) {
	t.Helper()
	settings := operation_setting.GetQuotaSetting()
	oldTrust := settings.TrustQuotaUSD
	t.Cleanup(func() { settings.TrustQuotaUSD = oldTrust })
	const threshold = 250
	settings.TrustQuotaUSD = float64(threshold) / common.QuotaPerUnit
	// 预计费用 15，实扣 180。信任门槛与估价是两个检查，支付工具仍保留其独立预留。
	for _, tc := range []struct {
		id                       string
		wallet, key, input, hold int
		allowTrust, unlimited    bool
		search                   bool
	}{
		{id: "trusted", wallet: 251, key: 251, input: 10, allowTrust: true},
		{id: "equal-key", wallet: 251, key: 250, input: 10, allowTrust: true, hold: 15},
		{id: "equal-wallet", wallet: 250, key: 251, input: 10, allowTrust: true, hold: 15},
		{id: "force-preconsume", wallet: 251, key: 251, input: 10, hold: 15},
		{id: "search", wallet: 251, key: 251, input: 10, allowTrust: true, search: true, hold: 20},
		{id: "unlimited-key", wallet: 251, key: -1, input: 10, allowTrust: true, unlimited: true},
		{id: "estimate-exceeds-wallet", wallet: 251, key: 251, input: 200, allowTrust: true, hold: -1},
		{id: "empty-key", wallet: 251, key: 0, input: 10, allowTrust: true, hold: -1},
		{id: "negative-key", wallet: 251, key: -1, input: 10, allowTrust: true, hold: -1},
	} {
		require.NoError(t, db.Model(&User{}).Where("id = ?", userID).Update("quota", tc.wallet).Error, tc.id)
		require.NoError(t, db.Model(&Token{}).Where("id = ?", tokenID).Updates(map[string]any{
			"remain_quota": tc.key, "unlimited_quota": tc.unlimited,
		}).Error, tc.id)
		quote, err := RetailQuoteWithInput(userID, tokenID, "gpt-4o", 20, tc.input, []int{101})
		require.NoError(t, err, tc.id)
		if tc.search {
			quote.SearchLimit, quote.SearchUnitCNY, quote.ReservedCNY = 1, "0.00001", "0.00004"
		}
		hold, err := ReservePricedRetailChargeWithTrust(tc.id, userID, tokenID, quote, tc.allowTrust)
		if tc.hold < 0 {
			require.ErrorIs(t, err, ErrRetailQuota, tc.id)
			var count int64
			require.NoError(t, db.Model(&RetailCharge{}).Where("id = ?", tc.id).Count(&count).Error)
			require.Zero(t, count, tc.id)
			continue
		}
		require.NoError(t, err, tc.id)
		require.Equal(t, tc.hold, hold, tc.id)
		if tc.id == "trusted" {
			var charge RetailCharge
			require.NoError(t, db.First(&charge, "id = ?", tc.id).Error)
			require.Equal(t, "0", charge.ReservedCNY)
			require.Positive(t, charge.PricingVersion)
			require.Equal(t, "reserved", charge.Status)
			for range 2 {
				require.NoError(t, ChangeRetailCharge(tc.id, userID, tokenID, actual, "settled"))
			}
			var owner User
			require.NoError(t, db.First(&owner, userID).Error)
			assert.Equal(t, tc.wallet-actual, owner.Quota)
			require.NoError(t, db.First(&charge, "id = ?", tc.id).Error)
			assert.Equal(t, "0.00036", charge.ActualCNY)
		} else {
			for range 2 {
				require.NoError(t, ChangeRetailCharge(tc.id, userID, tokenID, 0, "refunded"), tc.id)
			}
		}
	}
}

// TestRetailGroupBindingsDatabases protects saved assignments, exact costs, price caps and update races on real engines.
func TestRetailGroupBindingsDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, migrateDB())
			cfg := filepath.Join(t.TempDir(), "retail.json")
			require.NoError(t, os.WriteFile(cfg, []byte(`{"enabled":true,"group":"retail","supplies":[{"channel_id":101,"kind":"reseller"}]}`), 0600))
			t.Setenv("RETAIL_RELAY_CONFIG", cfg)
			endpoint := "https://aixingxing.pro"
			require.NoError(t, db.Create(&Channel{Id: 101, Name: "Test credential", BaseURL: &endpoint, Group: "retail", Status: 1, Type: 1, Key: "synthetic-only"}).Error)
			now := time.Now().Unix()
			binding := retailprice.GroupBinding{LocalGroup: "default", ChannelID: 101, UpstreamGroup: "ChatGPT-pro稳定"}
			feed := &retailprice.PublicRateSnapshot{Source: "https://aixingxing.pro/api/public/rates", UpdatedAt: now, FetchedAt: now, Groups: []retailprice.PublicRate{{Group: binding.UpstreamGroup, Name: "Pro", Multiplier: "0.24"}}}
			ctx := context.Background()
			policy := retailprice.SalePolicy{ReceiptRatio: "1", MarginBPS: 2000}
			version, err := SaveRetailGroupBindings(ctx, 0, nil, false, nil, 1, policy)
			require.NoError(t, err)
			require.EqualValues(t, 1, version)
			// Saving profit policy before any binding or model must survive first publication.
			version, err = PublishRetailPriceBook(version, retailprice.Book{}, nil, 1)
			require.NoError(t, err)
			version, err = SaveRetailGroupBindings(ctx, version, []retailprice.GroupBinding{binding}, true, feed, 1)
			require.NoError(t, err)
			draft, version, err := GetRetailPriceBook()
			require.NoError(t, err)
			assert.False(t, draft.Enabled, "saving a binding cannot open sales")
			assert.Empty(t, draft.Models, "following economics need no catalog or file")
			assert.Equal(t, 2000, draft.MarginBPS)
			assert.True(t, draft.SalePolicyManaged)
			for _, invalid := range []retailprice.SalePolicy{
				{ReceiptRatio: "0"}, {ReceiptRatio: "1.1"},
				{ReceiptRatio: "1", MarginBPS: -1}, {ReceiptRatio: "1", MarginBPS: 9501},
				{ReceiptRatio: "1", FeeBPS: 5001}, {ReceiptRatio: "1", BufferBPS: 10001},
			} {
				_, err := SaveRetailGroupBindings(ctx, version, []retailprice.GroupBinding{binding}, true, feed, 1, invalid)
				require.ErrorIs(t, err, retailprice.ErrConfig)
			}
			assert.Equal(t, []retailprice.GroupBinding{binding}, draft.GroupBindings)
			require.NoError(t, migrateDB())
			require.NoError(t, migrateDB())
			bad := binding
			bad.ChannelID = 102
			_, err = SaveRetailGroupBindings(ctx, version, []retailprice.GroupBinding{bad}, true, feed, 1)
			require.Error(t, err)
			bad = binding
			bad.LocalGroup = "unknown"
			_, err = SaveRetailGroupBindings(ctx, version, []retailprice.GroupBinding{bad}, true, feed, 1)
			require.Error(t, err)
			bad = binding
			bad.LocalGroup = "existing"
			bad.UpstreamGroup = "other"
			_, err = SaveRetailGroupBindings(ctx, version, []retailprice.GroupBinding{binding, bad}, true, feed, 1)
			require.Error(t, err)
			raw, err := os.ReadFile("../pkg/retailprice/testdata/book.json")
			require.NoError(t, err)
			var book retailprice.Book
			require.NoError(t, common.Unmarshal(raw, &book))
			book.Models[0].VerifiedAt, book.Models[0].ValidUntil = now, now+86400
			book.Rates[0].VerifiedAt, book.Rates[0].ValidUntil = now, now+3600
			// The ordinary price editor must not be able to drop protected bindings or forge a public snapshot.
			book.MarginBPS = 0
			version, err = PublishRetailPriceBook(version, book, nil, 1)
			require.NoError(t, err)
			book, version, err = GetRetailPriceBook()
			require.NoError(t, err)
			require.Len(t, book.GroupBindings, 1)
			assert.Equal(t, 2000, book.MarginBPS, "catalog publication preserves following margin")
			key := retailprice.KeyPolicy{ProductID: "standard", AcceptFloating: true, Caps: map[string]retailprice.Prices{"gpt-4o": {Input: "5", Output: "10", CacheRead: "5", CacheWrite: "10", CacheWrite1h: "10"}}, MaxRequestCNY: "10", DailyBudgetCNY: "10"}
			quote, err := book.MakeQuote(version, "default", key, "gpt-4o", 100, []int{101}, now)
			require.NoError(t, err)
			assert.Equal(t, "3", quote.Sale[0].Prices.Input)
			// A margin-only save changes future quotes, while accepted quotes stay frozen.
			policy.MarginBPS = 2500
			version, err = SaveRetailGroupBindings(ctx, version, []retailprice.GroupBinding{binding}, true, feed, 1, policy)
			require.NoError(t, err)
			book, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			repriced, err := book.MakeQuote(version, "default", key, "gpt-4o", 100, []int{101}, now)
			require.NoError(t, err)
			assert.Equal(t, "3.2", repriced.Sale[0].Prices.Input)
			assert.Equal(t, "3", quote.Sale[0].Prices.Input)
			// Same rates renew freshness without bumping price versions or breaking requests already admitted.
			renewal := *feed
			renewal.FetchedAt = now + 1
			same, err := SyncRetailGroupRates(ctx, version, &renewal, false)
			require.NoError(t, err)
			assert.Equal(t, version, same)
			renewed, _, err := GetRetailPriceBook()
			require.NoError(t, err)
			assert.Equal(t, 2500, renewed.MarginBPS, "feed refresh retains margin")
			// A source increase wins over the old manual rate and hits the user's accepted ceiling.
			raised := *feed
			raised.FetchedAt = now + 2
			raised.Groups = []retailprice.PublicRate{{Group: binding.UpstreamGroup, Name: "Pro", Multiplier: "0.8"}}
			version, err = SyncRetailGroupRates(ctx, version, &raised, false)
			require.NoError(t, err)
			book, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			_, err = book.MakeQuote(version, "default", key, "gpt-4o", 100, []int{101}, now)
			require.ErrorIs(t, err, retailprice.ErrCap)
			assert.Equal(t, "3", quote.Sale[0].Prices.Input, "earlier customer quote stays frozen")
			// A failure is durable and cannot silently reuse either cached public data or manual costs.
			version, err = SyncRetailGroupRates(ctx, version, nil, true)
			require.NoError(t, err)
			book, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			_, err = book.MakeQuote(version, "default", key, "gpt-4o", 100, []int{101}, now)
			require.ErrorIs(t, err, retailprice.ErrExpired)
			recovered := *feed
			recovered.FetchedAt = now + 3
			version, err = SyncRetailGroupRates(ctx, version, &recovered, false)
			require.NoError(t, err)
			book, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			_, err = book.MakeQuote(version, "default", key, "gpt-4o", 100, []int{101}, now+301)
			require.NoError(t, err, "unchanged public multiplier remains usable")
			missing := recovered
			missing.FetchedAt = now + 4
			missing.Groups = []retailprice.PublicRate{{Group: "another", Name: "Another", Multiplier: "0.01"}}
			version, err = SyncRetailGroupRates(ctx, version, &missing, false)
			require.NoError(t, err)
			book, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			_, err = book.MakeQuote(version, "default", key, "gpt-4o", 100, []int{101}, now)
			require.ErrorIs(t, err, retailprice.ErrExpired)
			_, err = SaveRetailGroupBindings(ctx, version, nil, false, nil, 1)
			require.Error(t, err, "in-use binding cannot be removed to restore manual prices")
			// Two editors see the same version: exactly one complete configuration may be committed.
			var wg sync.WaitGroup
			results := make(chan error, 2)
			for range 2 {
				wg.Go(func() {
					_, err := SaveRetailGroupBindings(ctx, version, []retailprice.GroupBinding{binding}, false, feed, 1)
					results <- err
				})
			}
			wg.Wait()
			close(results)
			success := 0
			for err := range results {
				if err == nil {
					success++
				} else {
					require.ErrorIs(t, err, ErrRetailPriceConflict)
				}
			}
			assert.Equal(t, 1, success)
			book, _, err = GetRetailPriceBook()
			require.NoError(t, err)
			assert.False(t, book.PublicRateSync.Enabled)
			assert.Equal(t, 2500, book.MarginBPS, "older clients omitting policy preserve saved economics")
			_, err = book.MakeQuote(version, "default", key, "gpt-4o", 100, []int{101}, now)
			require.ErrorIs(t, err, retailprice.ErrExpired)
		})
	}
}

// TestRetailKeyLifetimeCap verifies that saving a stale form counts newer reservations,
// rejects a cap below committed usage, and keeps the cap intact on status-only edits.
func TestRetailKeyLifetimeCap(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useVM2APIEnrollmentDatabase(t, dialect)
			require.NoError(t, db.AutoMigrate(&Token{}, &User{}))
			user := User{Username: "cap-owner", AffCode: "cap", Quota: 1000}
			require.NoError(t, db.Create(&user).Error)
			key := Token{UserId: user.Id, Key: "cap-test-only", ServiceMode: TokenServiceRetail, UnlimitedQuota: true, ExpiredTime: -1}
			require.NoError(t, key.Insert())
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return applyRetailDelta(tx, user.Id, key.Id, 30, false) }))
			key.UnlimitedQuota = false
			cap := 100
			require.NoError(t, key.UpdateRetailSettings(&cap, false, nil))
			require.Equal(t, 70, key.RemainQuota)
			require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error { return applyRetailDelta(tx, user.Id, key.Id, 71, false) }), ErrRetailQuota)
			cap = 29
			require.Error(t, key.UpdateRetailSettings(&cap, false, nil))
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, 970, user.Quota)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return applyRetailDelta(tx, user.Id, key.Id, 70, false) }))
			_, err := ValidateUserToken(key.Key)
			require.Error(t, err)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return applyRetailDelta(tx, user.Id, key.Id, -10, false) }))
			_, err = ValidateUserToken(key.Key)
			require.NoError(t, err)
			key.Status = common.TokenStatusDisabled
			require.NoError(t, key.UpdateRetailSettings(nil, true, nil))
			require.Equal(t, 10, key.RemainQuota)
			require.Equal(t, 90, key.UsedQuota)
			key.UserId++
			require.Error(t, key.UpdateRetailSettings(nil, true, nil))
		})
	}
}
