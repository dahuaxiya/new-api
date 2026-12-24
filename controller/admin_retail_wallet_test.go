package controller

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedVibeCredit 通过正式核销事务生成回执与余额流水，而非预先伪造一笔支付订单。
// 同一账户可用不同编号重复入账，返回可在充值记录中检索的兑换流水号。
func seedVibeCredit(t *testing.T, owner, sequence int) string {
	t.Helper()
	reference := fmt.Sprintf("VP%064x", sequence)
	exchange := model.VibePointExchange{
		ID: reference, UserID: owner, Merchant: "recharge-test", Status: "pending",
		Points: 50, Quota: 25_000_000, ActiveBuyer: &owner,
	}
	require.NoError(t, model.DB.Create(&exchange).Error)
	require.NoError(t, model.SaveVibePointReceipt(owner, reference, exchange.Merchant, 50, 0))
	require.NoError(t, model.FinishVibePointExchange(owner, reference, exchange.Merchant, true))
	return reference
}

// TestAdminRetailWalletIsolation 验证余额与历史订单按用户隔离，只有零售站开放指定用户查单。
func TestAdminRetailWalletIsolation(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	actor, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.RetailCharge{}, &model.WalletPayment{}, &model.TopUp{}, &model.SubscriptionOrder{}, &model.Redemption{}, &model.RetailWalletMovement{}, &model.VibePointExchange{}))
	now := time.Now().Unix()
	old := now - 90*86400
	for _, owner := range []int{actor.Id, target.Id} {
		suffix := strconv.Itoa(owner)
		require.NoError(t, model.DB.Create(&model.RetailCharge{ID: "held-" + suffix, UserID: owner, Reserved: 32, Status: "reserved", CreatedAt: old, UpdatedAt: old}).Error)
		require.NoError(t, model.DB.Create(&model.RetailCharge{ID: "settled-" + suffix, UserID: owner, Reserved: 8, Actual: 13, Status: "settled", CreatedAt: now, UpdatedAt: now}).Error)
		require.NoError(t, model.DB.Create(&model.TopUp{UserId: owner, TradeNo: "order-" + suffix, Status: "pending", CreateTime: old}).Error)
	}
	params := gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
	for _, view := range []string{"activity", "pending", "orders"} {
		r := adminUserRequest("GET", "/?days=1&view="+view, "", "", identity, 100, params, GetAdminRetailWalletDetails)
		require.Equal(t, 200, r.Code, r.Body.String())
		require.Contains(t, r.Header().Get("Cache-Control"), "no-store")
		if view == "orders" {
			require.Contains(t, r.Body.String(), "order-"+strconv.Itoa(target.Id))
			require.NotContains(t, r.Body.String(), "order-"+strconv.Itoa(actor.Id))
			require.Contains(t, r.Body.String(), `"total":1`)
			continue
		}
		var v struct{ Data model.RetailWalletHistory }
		require.NoError(t, common.Unmarshal(r.Body.Bytes(), &v))
		require.EqualValues(t, 32, v.Data.Pending)
		require.EqualValues(t, 13, v.Data.Today)
		require.Len(t, v.Data.Events, 1)
		e := v.Data.Events[0]
		if view == "activity" {
			require.Equal(t, "settled-"+strconv.Itoa(target.Id), e.Reference)
			require.EqualValues(t, 13, *e.Actual)
			require.EqualValues(t, 8, *e.Held)
		} else {
			require.Equal(t, "held-"+strconv.Itoa(target.Id), e.Reference)
			require.EqualValues(t, 32, *e.Held)
		}
	}
	pat := identity
	pat.SessionID = "pat:23"
	require.Equal(t, 403, adminUserRequest("GET", "/?view=orders", "", "", pat, 100, params, GetAdminRetailWalletDetails).Code)
	assert.Equal(t, 403, adminUserRequest("GET", "/", "", "", pat, 100, nil, GetAllTopUps).Code)
	require.NoError(t, model.DB.Model(actor).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.DB.Model(target).Update("role", common.RoleRootUser).Error)
	require.Equal(t, 403, adminUserRequest("GET", "/?view=orders", "", "", identity, 100, params, GetAdminRetailWalletDetails).Code)
	require.Equal(t, 403, adminUserRequest("GET", "/?view=pending", "", "", identity, 1, params, GetAdminRetailWalletDetails).Code)
	t.Setenv("SITE_MODE", "hosting")
	require.Equal(t, 404, adminUserRequest("GET", "/", "", "", identity, 100, params, GetAdminRetailWalletDetails).Code)
}

// TestAdminRechargeHostingOrders 确认托管站无需任何零售表，仍可按订单号查询支付记录。
func TestAdminRechargeHostingOrders(t *testing.T) {
	t.Setenv("SITE_MODE", "hosting")
	actor, identity, _ := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TopUp{}))
	require.NoError(t, model.DB.Create(&model.TopUp{
		UserId: actor.Id, TradeNo: "hosting-1", Status: "success", CreateTime: time.Now().Unix(),
	}).Error)
	for _, handler := range []gin.HandlerFunc{GetUserTopUps, GetAllTopUps} {
		response := adminUserRequest("GET", "/?keyword=hosting-1", "", "", identity, common.RoleRootUser, nil, handler)
		assert.Contains(t, response.Body.String(), `"trade_no":"hosting-1"`)
		assert.Contains(t, response.Body.String(), `"total":1`)
	}
}

// TestAdminRechargeOverview 验证各页都能按站点单位换算到账额度；积分只计一次且不增加实付，同级管理员与订阅订单不进入汇总。
func TestAdminRechargeOverview(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	actor, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.RetailWalletMovement{}, &model.TopUp{}, &model.WalletPayment{}, &model.SubscriptionOrder{}, &model.VibePointExchange{}))
	require.NoError(t, model.DB.Model(actor).Update("role", common.RoleAdminUser).Error)
	for _, r := range []struct{ ref, status string }{{"official", "success"}, {"channel", "success"}, {"legacy", "success"}, {"open", "pending"}, {"plan", "success"}, {"expired", "expired"}} {
		require.NoError(t, model.DB.Create(&model.TopUp{UserId: target.Id, TradeNo: r.ref, PaymentProvider: model.PaymentProviderAlipayOfficial, Status: r.status, Money: 99}).Error)
	}
	require.NoError(t, model.DB.Create(&model.SubscriptionOrder{TradeNo: "plan", UserId: target.Id}).Error)
	require.NoError(t, model.DB.Create(&model.WalletPayment{OrderID: "official", UserID: target.Id, Quota: 8000000, PriceCents: 1200, Status: "paid"}).Error)
	require.NoError(t, model.DB.Create(&model.RetailWalletMovement{UserID: target.Id, Reference: "channel", Kind: "other_topup", Delta: 1000000}).Error)
	peer := &model.User{Username: "peer", Role: common.RoleAdminUser, AffCode: "overview-peer"}
	require.NoError(t, model.DB.Create(peer).Error)
	require.NoError(t, model.DB.Create(&model.TopUp{UserId: peer.Id, TradeNo: "hidden", Status: "success"}).Error)
	visible := seedVibeCredit(t, target.Id, 1)
	hidden := seedVibeCredit(t, peer.Id, 2)
	for _, tc := range []struct {
		query       string
		users, rows int
	}{{"", 2, 2}, {"?keyword=managed", 1, 1}, {"?page=2", 2, 0}} {
		resp := adminUserRequest("GET", "/"+tc.query, "", "", identity, common.RoleAdminUser, nil, GetAdminRechargeOverview)
		require.Equal(t, 200, resp.Code, resp.Body.String())
		var v struct{ Data model.RechargeOverview }
		require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &v))
		require.EqualValues(t, tc.users, v.Data.Users)
		require.EqualValues(t, 1, v.Data.Payers)
		assert.Equal(t, common.QuotaPerUnit, v.Data.Unit)
		assert.Equal(t, model.RechargeFigures{Paid: 4, Pending: 1, Credit: 34_000_000, Cents: 1200, Missing: 1}, v.Data.RechargeFigures)
		require.Len(t, v.Data.Items, tc.rows)
		if tc.rows > 0 {
			require.Equal(t, target.Id, v.Data.Items[0].ID)
		}
	}
	// A drill-down must not reintroduce mirrored subscription payments excluded from the overview.
	orders := adminUserRequest("GET", "/?view=orders", "", "", identity, common.RoleAdminUser, gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}, GetAdminRetailWalletDetails)
	require.Equal(t, 200, orders.Code)
	require.NotContains(t, orders.Body.String(), `"trade_no":"plan"`)
	require.Contains(t, orders.Body.String(), `"trade_no":"legacy"`)
	assert.Contains(t, orders.Body.String(), visible)
	for _, handler := range []gin.HandlerFunc{GetAllTopUps, GetAdminRechargeStream} {
		response := adminUserRequest("GET", "/", "", "", identity, common.RoleAdminUser, nil, handler)
		assert.Contains(t, response.Body.String(), visible)
		assert.NotContains(t, response.Body.String(), hidden)
	}
	require.NoError(t, model.DB.Model(actor).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, adminUserRequest("GET", "/", "", "", identity, 100, nil, GetAdminRechargeOverview).Code)
}

// TestAdminRechargeStream 验证同秒混合流水跨页稳定，昵称、流水号和状态筛选仍遵循可见用户范围。
func TestAdminRechargeStream(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	actor, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TopUp{}, &model.SubscriptionOrder{}, &model.RetailWalletMovement{}, &model.VibePointExchange{}))
	require.NoError(t, model.DB.Model(actor).Update("role", common.RoleAdminUser).Error)
	// 重名且包含通配符也必须保持账户隔离。
	require.NoError(t, model.DB.Model(target).Update("display_name", "同名%_").Error)
	peer := model.User{DisplayName: "同名%_", Username: "peer", Role: common.RoleAdminUser, AffCode: "stream-peer"}
	require.NoError(t, model.DB.Create(&peer).Error)
	for n := range 21 {
		require.NoError(t, model.DB.Create(&model.TopUp{UserId: target.Id, TradeNo: "legacy" + strconv.Itoa(n), Status: "pending", CreateTime: 100}).Error)
	}
	for _, v := range []model.TopUp{{UserId: actor.Id, TradeNo: "cash%_", Status: "success", CreateTime: 99}, {UserId: peer.Id, TradeNo: "hidden", Status: "success", CreateTime: 200}, {UserId: target.Id, TradeNo: "plan", Status: "success", CreateTime: 200}} {
		require.NoError(t, model.DB.Create(&v).Error)
	}
	require.NoError(t, model.DB.Create(&model.SubscriptionOrder{TradeNo: "plan", UserId: target.Id}).Error)
	credit := seedVibeCredit(t, target.Id, 3)
	require.NoError(t, model.DB.Model(&model.RetailWalletMovement{}).Where("reference=?", credit).Update("created_at", 100).Error)
	for _, c := range []struct {
		url         string
		total, size int
		first       string
	}{
		{"/?user=%25_", 22, 20, "legacy20"},
		{"/", 23, 20, "legacy20"},
		{"/?page=2", 23, 3, "legacy0"},
		{"/?user=" + strconv.Itoa(actor.Id) + "&trade=%25_&status=success", 1, 1, "cash%_"},
		{"/?user=" + strconv.Itoa(target.Id) + "&status=success&trade=vp00", 1, 1, credit},
		{"/?trade=vp00&status=pending", 0, 0, ""},
		{"/?trade=%25&status=pending", 0, 0, ""},
	} {
		resp := adminUserRequest("GET", c.url, "", "", identity, 100, nil, GetAdminRechargeStream)
		require.Equal(t, 200, resp.Code, resp.Body.String())
		var v struct{ Data model.RechargeStream }
		require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &v))
		require.EqualValues(t, c.total, v.Data.Total)
		require.Len(t, v.Data.Items, c.size)
		if c.url == "/?page=2" {
			assert.Equal(t, credit, v.Data.Items[1].TradeNo)
			assert.Equal(t, "cash%_", v.Data.Items[2].TradeNo)
		}
		if c.size > 0 {
			require.Equal(t, c.first, v.Data.Items[0].TradeNo)
			require.NotEmpty(t, v.Data.Items[0].Username)
			if strings.HasPrefix(c.first, "legacy") {
				require.Equal(t, "同名%_", v.Data.Items[0].DisplayName)
				require.Equal(t, target.Id, v.Data.Items[0].UserId)
			}
		}
	}
	require.Equal(t, 400, adminUserRequest("GET", "/?status=bogus", "", "", identity, 100, nil, GetAdminRechargeStream).Code)
	pat := identity
	pat.SessionID = "pat:12"
	require.Equal(t, 403, adminUserRequest("GET", "/", "", "", pat, 100, nil, GetAdminRechargeStream).Code)
	require.NoError(t, model.DB.Model(actor).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, adminUserRequest("GET", "/", "", "", identity, 100, nil, GetAdminRechargeStream).Code)
}

// TestAdminRechargeQueriesDatabaseMatrix 在三种隔离数据库核对两笔核销的展示、金额换算、统计及个人查询期限。
func TestAdminRechargeQueriesDatabaseMatrix(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousSQLitePath, previousRedis := common.SQLitePath, common.RedisEnabled
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.SQLitePath, common.RedisEnabled = previousSQLitePath, previousRedis
	})
	common.RedisEnabled = false
	cases := []struct {
		name string
		env  string
		typ  common.DatabaseType
	}{
		{name: "sqlite", typ: common.DatabaseTypeSQLite},
		{name: "mysql", env: "AUDIT_MYSQL_DSN", typ: common.DatabaseTypeMySQL},
		{name: "postgres", env: "AUDIT_POSTGRES_DSN", typ: common.DatabaseTypePostgreSQL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dsn := ""
			if tc.env != "" {
				dsn = os.Getenv(tc.env)
				if dsn == "" {
					t.Skip(tc.env + " is not configured")
				}
			}
			db, isolatedDSN := newAuditTestDatabase(t, tc.name, dsn)
			model.DB, model.LOG_DB = db, db
			common.SetDatabaseTypes(tc.typ, tc.typ)
			if tc.typ == common.DatabaseTypeSQLite {
				common.SQLitePath = isolatedDSN
			}
			var version string
			versionQuery := "SELECT VERSION()"
			if tc.typ == common.DatabaseTypeSQLite {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database version: %s", version)
			require.NoError(t, db.AutoMigrate(
				&model.User{},
				&model.TopUp{},
				&model.SubscriptionOrder{},
				&model.WalletPayment{},
				&model.RetailWalletMovement{},
				&model.VibePointExchange{},
			))
			actor := model.User{
				Username: "matrix-root",
				Password: "placeholder",
				Role:     common.RoleRootUser,
				Status:   common.UserStatusEnabled,
				AffCode:  fmt.Sprintf("m-root-%d", time.Now().UnixNano()),
			}
			target := model.User{
				Username:    "matrix-target",
				DisplayName: "目标%_昵称",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				AffCode:     fmt.Sprintf("m-targ-%d", time.Now().UnixNano()),
			}
			lookalike := model.User{
				Username:    "matrix-lookalike",
				DisplayName: "目标ABC昵称",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				AffCode:     fmt.Sprintf("m-look-%d", time.Now().UnixNano()),
			}
			require.NoError(t, db.Create(&actor).Error)
			require.NoError(t, db.Create(&target).Error)
			require.NoError(t, db.Create(&lookalike).Error)
			require.NoError(t, db.Create(&model.TopUp{
				UserId: target.Id, TradeNo: "nickname-filter-order", Status: "pending", CreateTime: 100,
			}).Error)
			old := seedVibeCredit(t, target.Id, 1)
			recent := seedVibeCredit(t, target.Id, 2)
			require.NoError(t, db.Model(&model.RetailWalletMovement{}).Where("reference=?", old).Update("created_at", time.Now().AddDate(0, 0, -31).Unix()).Error)
			// 历史重复凭据不能重复累计；未入账、错用户和其他类型的余额变动都不算充值。
			require.NoError(t, db.Create(&[]model.VibePointExchange{
				{ID: "failed", UserID: target.Id, Status: "failed", Quota: 10},
				{ID: "pending", UserID: target.Id, Status: "pending", Quota: 10},
				{ID: "foreign", UserID: lookalike.Id, Status: "credited", Quota: 10},
			}).Error)
			require.NoError(t, db.Create(&[]model.RetailWalletMovement{
				{UserID: target.Id, Reference: old, Kind: "vibe_redeem", Delta: 25_000_000},
				{UserID: target.Id, Reference: recent, Kind: "vibe_redeem", Delta: 25_000_000},
				{UserID: target.Id, Reference: "failed", Kind: "vibe_redeem", Delta: 10},
				{UserID: target.Id, Reference: "pending", Kind: "vibe_redeem", Delta: 10},
				{UserID: target.Id, Reference: "foreign", Kind: "vibe_redeem", Delta: 10},
				{UserID: target.Id, Reference: "gift", Kind: "referral", Delta: 10},
			}).Error)

			stream, err := model.ReadAdminRechargeStream(
				context.Background(), actor.Id, "目标%_昵称", "", "", 1,
			)
			require.NoError(t, err)
			assert.EqualValues(t, 3, stream.Total)
			require.Len(t, stream.Items, 3)
			require.Equal(t, "目标%_昵称", stream.Items[0].DisplayName)
			assert.Equal(t, recent, stream.Items[0].TradeNo)
			assert.Equal(t, old, stream.Items[1].TradeNo)
			assert.Equal(t, "nickname-filter-order", stream.Items[2].TradeNo)
			assert.Equal(t, "vibe_points", stream.Items[0].PaymentMethod)
			assert.Equal(t, "success", stream.Items[0].Status)
			assert.Zero(t, stream.Items[0].Money)

			overview, err := model.ReadAdminRechargeOverview(
				context.Background(), actor.Id, "目标%_昵称", 1,
			)
			require.NoError(t, err)
			require.EqualValues(t, 1, overview.Users)
			require.Len(t, overview.Items, 1)
			require.Equal(t, target.Id, overview.Items[0].ID)
			require.Equal(t, "目标%_昵称", overview.Items[0].DisplayName)
			assert.EqualValues(t, 1, overview.Payers)
			assert.Equal(t, common.QuotaPerUnit, overview.Unit)
			assert.Equal(t, model.RechargeFigures{Paid: 2, Credit: 50_000_000, Pending: 1}, overview.RechargeFigures)
			assert.Equal(t, overview.RechargeFigures, overview.Items[0].RechargeFigures)

			// 个人入口只显示本人近 30 天；管理员按用户查单不受该窗口限制。
			self := service.AuthIdentity{UserID: target.Id}
			for _, query := range []string{"/", "/?keyword=" + recent, "/?keyword=VP%25"} {
				response := adminUserRequest("GET", query, "", "", self, common.RoleCommonUser, nil, GetUserTopUps)
				assert.Contains(t, response.Body.String(), `"total":1`)
				assert.Contains(t, response.Body.String(), recent)
				assert.Contains(t, response.Body.String(), `"credit_quota":25000000`)
				assert.NotContains(t, response.Body.String(), old)
			}
			self.UserID = lookalike.Id
			assert.Contains(t, adminUserRequest("GET", "/?keyword="+recent, "", "", self, common.RoleCommonUser, nil, GetUserTopUps).Body.String(), `"total":0`)
			admin := service.AuthIdentity{UserID: actor.Id, SessionID: "test-admin", SessionVersion: 1, UserAuthVersion: 1}
			params := gin.Params{{Key: "id", Value: strconv.Itoa(target.Id)}}
			orders := adminUserRequest("GET", "/?view=orders&keyword="+old, "", "", admin, common.RoleRootUser, params, GetAdminRetailWalletDetails)
			assert.Contains(t, orders.Body.String(), old)
			assert.Contains(t, orders.Body.String(), `"total":1`)
			var balance int
			require.NoError(t, db.Model(&target).Select("quota").Scan(&balance).Error)
			assert.Equal(t, 50_000_000, balance)
			var orderCount int64
			require.NoError(t, db.Model(&model.TopUp{}).Count(&orderCount).Error)
			assert.EqualValues(t, 1, orderCount)
		})
	}
}
