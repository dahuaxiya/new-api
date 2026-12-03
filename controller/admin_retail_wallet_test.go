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
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestAdminRetailWalletIsolation checks the actual wallet figures, old orders and role boundaries for two distinct owners.
func TestAdminRetailWalletIsolation(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	actor, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.RetailCharge{}, &model.WalletPayment{}, &model.TopUp{}, &model.SubscriptionOrder{}, &model.Redemption{}, &model.RetailWalletMovement{}))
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
	require.NoError(t, model.DB.Model(actor).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.DB.Model(target).Update("role", common.RoleRootUser).Error)
	require.Equal(t, 403, adminUserRequest("GET", "/?view=orders", "", "", identity, 100, params, GetAdminRetailWalletDetails).Code)
	require.Equal(t, 403, adminUserRequest("GET", "/?view=pending", "", "", identity, 1, params, GetAdminRetailWalletDetails).Code)
	t.Setenv("SITE_MODE", "hosting")
	require.Equal(t, 404, adminUserRequest("GET", "/", "", "", identity, 100, params, GetAdminRetailWalletDetails).Code)
}

// TestAdminRechargeOverview reconciles counted orders and receipts, without mixing subscription purchases or peer administrators into the report.
func TestAdminRechargeOverview(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	actor, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.RetailWalletMovement{}, &model.TopUp{}, &model.WalletPayment{}, &model.SubscriptionOrder{}))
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
		require.Equal(t, model.RechargeFigures{Paid: 3, Pending: 1, Credit: 9000000, Cents: 1200, Missing: 1}, v.Data.RechargeFigures)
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
	require.NoError(t, model.DB.Model(actor).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, adminUserRequest("GET", "/", "", "", identity, 100, nil, GetAdminRechargeOverview).Code)
}

// TestAdminRechargeStream checks stable cross-account pagination and literal, intersecting filters without exposing peer or subscription orders.
func TestAdminRechargeStream(t *testing.T) {
	t.Setenv("SITE_MODE", "retail")
	actor, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TopUp{}, &model.SubscriptionOrder{}))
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
	for _, c := range []struct {
		url         string
		total, size int
		first       string
	}{{"/?user=%25_", 21, 20, "legacy20"}, {"/", 22, 20, "legacy20"}, {"/?page=2", 22, 2, "legacy0"}, {"/?user=" + strconv.Itoa(actor.Id) + "&trade=%25_&status=success", 1, 1, "cash%_"}, {"/?user=" + strconv.Itoa(target.Id) + "&status=success", 0, 0, ""}, {"/?trade=%25&status=pending", 0, 0, ""}} {
		resp := adminUserRequest("GET", c.url, "", "", identity, 100, nil, GetAdminRechargeStream)
		require.Equal(t, 200, resp.Code, resp.Body.String())
		var v struct{ Data model.RechargeStream }
		require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &v))
		require.EqualValues(t, c.total, v.Data.Total)
		require.Len(t, v.Data.Items, c.size)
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

// TestAdminRechargeQueriesDatabaseMatrix checks nickname filtering and labels
// against each supported SQL dialect; the external DSNs must point to disposable loopback instances.
func TestAdminRechargeQueriesDatabaseMatrix(t *testing.T) {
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
			require.NoError(t, db.AutoMigrate(
				&model.User{},
				&model.TopUp{},
				&model.SubscriptionOrder{},
				&model.WalletPayment{},
				&model.RetailWalletMovement{},
			))
			actor := model.User{
				Username: "matrix-root",
				Password: "placeholder",
				Role:     common.RoleRootUser,
				Status:   common.UserStatusEnabled,
				AffCode:  fmt.Sprintf("matrix-root-%d", time.Now().UnixNano()),
			}
			target := model.User{
				Username:    "matrix-target",
				DisplayName: "目标%_昵称",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				AffCode:     fmt.Sprintf("matrix-target-%d", time.Now().UnixNano()),
			}
			lookalike := model.User{
				Username:    "matrix-lookalike",
				DisplayName: "目标ABC昵称",
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				AffCode:     fmt.Sprintf("matrix-lookalike-%d", time.Now().UnixNano()),
			}
			require.NoError(t, db.Create(&actor).Error)
			require.NoError(t, db.Create(&target).Error)
			require.NoError(t, db.Create(&lookalike).Error)
			require.NoError(t, db.Create(&model.TopUp{
				UserId: target.Id, TradeNo: "nickname-filter-order", Status: "pending", CreateTime: 100,
			}).Error)

			stream, err := model.ReadAdminRechargeStream(
				context.Background(), actor.Id, "目标%_昵称", "", "", 1,
			)
			require.NoError(t, err)
			require.EqualValues(t, 1, stream.Total)
			require.Len(t, stream.Items, 1)
			require.Equal(t, "目标%_昵称", stream.Items[0].DisplayName)

			overview, err := model.ReadAdminRechargeOverview(
				context.Background(), actor.Id, "目标%_昵称", 1,
			)
			require.NoError(t, err)
			require.EqualValues(t, 1, overview.Users)
			require.Len(t, overview.Items, 1)
			require.Equal(t, target.Id, overview.Items[0].ID)
			require.Equal(t, "目标%_昵称", overview.Items[0].DisplayName)
		})
	}
}
